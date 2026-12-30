package dev.spellboundfit.service;

import dev.spellboundfit.R;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.Manifest;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothManager;
import android.bluetooth.le.BluetoothLeScanner;
import android.bluetooth.le.ScanCallback;
import android.bluetooth.le.ScanFilter;
import android.bluetooth.le.ScanResult;
import android.bluetooth.le.ScanSettings;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.content.res.Configuration;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.ParcelUuid;
import dev.spellboundfit.MainActivity;
import dev.spellboundfit.PairingStore;
import dev.spellboundfit.ble.BleWatchClient;
import dev.spellboundfit.ble.WatchLocator;
import dev.spellboundfit.health.HealthStore;
import dev.spellboundfit.media.MediaSessionBridge;
import dev.spellboundfit.media.MediaSessionSelector;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.roadstr.RoadstrMapLink;
import dev.spellboundfit.pay.CardRequest;
import dev.spellboundfit.update.UpdateCheck;
import dev.spellboundfit.update.UpdateLink;
import dev.spellboundfit.workout.WorkoutTelemetryLink;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.Set;
import java.util.TimeZone;
import java.util.List;
import java.util.function.Consumer;
import java.util.function.IntConsumer;

/**
 * Resilient Foreground Service that owns the encrypted BLE link to SpellboundOS
 * so notifications, time sync, and watch actions keep working when MainActivity
 * is backgrounded or closed. All transport in this service is local BLE.
 */
public final class CompanionForegroundService extends Service implements BleWatchClient.Listener {
    public static final String ACTION_CONNECT = "dev.spellboundfit.ACTION_CONNECT";
    public static final String ACTION_DISCONNECT = "dev.spellboundfit.ACTION_DISCONNECT";

    private static final String CHANNEL_ID = "spellbound_watch_link";
    private static final int NOTIFICATION_ID = 101;
    private static final long[] BACKOFF_MS = {2000L, 4000L, 8000L, 15000L, 30000L};
    private static final long LINK_REFRESH_INTERVAL_MS = 3000L;
    // With the app closed nobody reads the status: only the media state is
    // refreshed, and less often, so the phone is not woken every 3 s all day.
    private static final long LINK_REFRESH_BACKGROUND_MS = 15000L;

    public interface Observer {
        void onServiceStateChanged(BleWatchClient.State state, int protocolVersion);
        void onServiceTelemetry(Protocol.Telemetry telemetry);
        void onServiceDeviceStatus(int seq, Protocol.DeviceStatus status);
        void onServiceReply(int seq, boolean accepted);
    }

    private static volatile CompanionForegroundService instance;
    private static volatile Observer observer;
    private static volatile BleWatchClient.State latestState = BleWatchClient.State.IDLE;
    private static volatile int latestProtoVersion;
    private static volatile Protocol.Telemetry latestTelemetry;
    private static volatile Protocol.DeviceStatus latestCapabilities;

    private final Handler handler = new Handler(Looper.getMainLooper());
    private PairingStore pairing;
    private BleWatchClient client;
    private VoiceDictation voice;
    private RoadstrMapLink navMap;
    private WorkoutTelemetryLink workoutLink;
    /** Pair for calls: the watch's answer to MSG_CALLS_PAIR, then the Classic bonding. */
    private int callsPairSeq = -1;
    private Consumer<String> callsStatus;
    private CallsBonding callsBonding;
    private boolean wantConnected;
    private int reconnectAttempt;
    // The saved address stopped answering: look for the watch by its service.
    private int directFailures;
    private String adoptAddress;                 // a different address being tried, saved once it authenticates
    private final Set<String> triedAddresses = new HashSet<>();
    private final Set<String> heardAddresses = new LinkedHashSet<>();
    private ScanCallback searchCallback;
    private final Runnable searchTimeout = this::finishSearch;
    private FaceTransfer face;
    private int faceId;
    private byte[] lastMediaState;
    private final Runnable faceTimeout = () -> finishFace(R.string.tx_unconfirmed);

    private static final class FaceTransfer {
        final int id;
        final List<byte[]> chunks;
        final IntConsumer result;
        final int refused;      // what to say if the watch does not accept it
        final IntConsumer progress; // percent
        int index;
        int seq;

        FaceTransfer(int id, int kind, byte[] data, int refused, IntConsumer progress, IntConsumer result) {
            this.id = id;
            this.chunks = Protocol.chunkPayloads(id, kind, data);
            this.refused = refused;
            this.progress = progress;
            this.result = result;
        }
    }

    public static boolean canInstallFace() {
        return latestState == BleWatchClient.State.READY && latestProtoVersion >= 2 &&
                latestCapabilities != null && (latestCapabilities.supported & Protocol.CAPABILITY_WATCH_FACE) != 0;
    }

    /** onResult hears 0, or the text (a string resource) of what went wrong. */
    public static void installFace(byte[] data, IntConsumer onResult) {
        CompanionForegroundService svc = instance;
        if (svc == null || !canInstallFace() || svc.client == null) {
            onResult.accept(R.string.tx_face_connect);
            return;
        }
        svc.startTransfer(Protocol.CHUNK_KIND_WATCH_FACE, data, R.string.tx_face_refused,
                percent -> {}, onResult);
    }

    private void startTransfer(int kind, byte[] data, int refused, IntConsumer progress, IntConsumer onResult) {
        if (face != null) {
            onResult.accept(R.string.tx_busy);
            return;
        }
        face = new FaceTransfer(++faceId & 0xFFFF, kind, data, refused, progress, onResult);
        sendFaceChunk();
    }

    // ---- watch apps: the store screen talks to the watch through these, on the main thread ----

    public static boolean canInstallApps() {
        CompanionForegroundService svc = instance;
        return svc != null && svc.client != null && latestState == BleWatchClient.State.READY && latestProtoVersion >= 2;
    }

    /** Sends a signed app. The watch checks it again before it says yes. onResult is as in installFace. */
    public static void installApp(byte[] bundle, IntConsumer progress, IntConsumer onResult) {
        if (!canInstallApps()) {
            onResult.accept(R.string.tx_app_connect);
            return;
        }
        instance.startTransfer(Protocol.CHUNK_KIND_APP, bundle, R.string.tx_app_refused, progress, onResult);
    }

    private static final long APPS_TIMEOUT_MS = 8000;
    private int appsSeq = -1;
    private List<Protocol.AppEntry> appsFound;
    private Consumer<List<Protocol.AppEntry>> appsResult;
    private int removeSeq = -1;
    private Consumer<Boolean> removeResult;
    private final Runnable appsTimeout = () -> finishApps(false);
    private final Runnable removeTimeout = () -> finishRemove(false);

    /** Asks the watch which apps it has. onResult hears null if it cannot say (not connected, or an older system). */
    public static void listApps(Consumer<List<Protocol.AppEntry>> onResult) {
        if (!canInstallApps() || instance.appsResult != null) {
            onResult.accept(null);
            return;
        }
        instance.appsFound = new java.util.ArrayList<>();
        instance.appsResult = onResult;
        instance.queryApp(0);
    }

    private void queryApp(int index) {
        appsSeq = client.nextSeq();
        if (client.sendFrame(Protocol.encodeAppsQuery(appsSeq, index))) handler.postDelayed(appsTimeout, APPS_TIMEOUT_MS);
        else finishApps(false);
    }

    private void finishApps(boolean complete) {
        Consumer<List<Protocol.AppEntry>> result = appsResult;
        List<Protocol.AppEntry> found = appsFound;
        appsSeq = -1;
        appsResult = null;
        appsFound = null;
        handler.removeCallbacks(appsTimeout);
        if (result != null) result.accept(complete ? found : null);
    }

    @Override
    public void onAppEntry(int seq, Protocol.AppEntry entry) {
        handler.post(() -> {
            if (seq != appsSeq || client == null) return;
            handler.removeCallbacks(appsTimeout);
            if (entry.id != null) appsFound.add(entry);
            int next = entry.index + 1;
            if (entry.id == null || next >= entry.count) finishApps(true);
            else queryApp(next);
        });
    }

    /** Removes an app and what it saved. onResult hears whether the watch did it. */
    public static void removeApp(String id, Consumer<Boolean> onResult) {
        CompanionForegroundService svc = instance;
        if (!canInstallApps() || svc.removeResult != null) {
            onResult.accept(false);
            return;
        }
        svc.removeResult = onResult;
        svc.removeSeq = svc.client.nextSeq();
        if (svc.client.sendFrame(Protocol.encodeAppRemove(svc.removeSeq, id))) {
            svc.handler.postDelayed(svc.removeTimeout, APPS_TIMEOUT_MS);
        } else {
            svc.finishRemove(false);
        }
    }

    private void finishRemove(boolean done) {
        Consumer<Boolean> result = removeResult;
        removeSeq = -1;
        removeResult = null;
        handler.removeCallbacks(removeTimeout);
        if (result != null) result.accept(done);
    }

    private void sendFaceChunk() {
        face.seq = client.nextSeq();
        byte[] frame = Protocol.encodeFrame(Protocol.MSG_CHUNK, face.seq, face.chunks.get(face.index));
        // The last answer comes after the watch has checked and stored everything.
        long wait = face.index == face.chunks.size() - 1 ? 25_000 : 8000;
        if (client.sendFrame(frame)) handler.postDelayed(faceTimeout, wait);
        else finishFace(R.string.tx_broken);
    }

    private void finishFace(int error) {
        FaceTransfer transfer = face;
        face = null;
        handler.removeCallbacks(faceTimeout);
        if (transfer != null) transfer.result.accept(error);
    }

    @Override
    public void onChunkAck(int seq, Protocol.ChunkAck ack) {
        handler.post(() -> {
            if (face == null || face.seq != seq || ack.transferId != face.id) return;
            int next = face.index + 1;
            boolean last = next == face.chunks.size();
            if (ack.nextExpected != next || ack.complete != last) {
                finishFace(R.string.tx_bad_ack);
                return;
            }
            handler.removeCallbacks(faceTimeout);
            if (last) finishFace(0);
            else {
                int before = face.index * 100 / face.chunks.size();
                face.index = next;
                int percent = next * 100 / face.chunks.size();
                if (percent != before) face.progress.accept(percent);
                sendFaceChunk();
            }
        });
    }

    // ---- updates of the watch: the settings page talks to it through these, on the main thread ----

    private UpdateLink update;

    /** The one that carries updates to the watch, or null while the service does not run. */
    public static UpdateLink updates() {
        CompanionForegroundService svc = instance;
        return svc == null ? null : svc.update;
    }

    @Override
    public void onUpdateInfo(int seq, Protocol.UpdateInfo info) {
        handler.post(() -> update.onInfo(seq, info));
    }

    @Override
    public void onUpdateAck(int seq, long next) {
        handler.post(() -> update.onAck(seq, next));
    }

    // ---- the payment card of the watch ----

    private int cardSeq = -1, cardAskSeq = -1;
    private Consumer<Boolean> cardResult;
    private Consumer<Protocol.CardInfo> cardInfo;
    private final Runnable cardTimeout = () -> finishCard(false);

    /** Gives the watch a card, or takes it away (null). onResult hears whether the watch did it. */
    public static void setCard(CardRequest.Card card, Consumer<Boolean> onResult) {
        CompanionForegroundService svc = instance;
        if (!canInstallApps() || svc.cardResult != null) {
            onResult.accept(false);
            return;
        }
        svc.cardResult = onResult;
        svc.cardSeq = svc.client.nextSeq();
        byte[] frame = card == null ? Protocol.encodeFrame(Protocol.MSG_CARD_SET, svc.cardSeq, null)
                : Protocol.encodeCardSet(svc.cardSeq, card.uid, card.k1, card.k2, card.name, card.link);
        if (svc.client.sendFrame(frame)) svc.handler.postDelayed(svc.cardTimeout, APPS_TIMEOUT_MS);
        else svc.finishCard(false);
        Arrays.fill(frame, (byte) 0);
    }

    private void finishCard(boolean done) {
        Consumer<Boolean> result = cardResult;
        cardSeq = -1;
        cardResult = null;
        handler.removeCallbacks(cardTimeout);
        if (result != null) result.accept(done);
    }

    /** Asks which card the watch has. onResult hears null if there is none; nothing at all from an older watch. */
    public static void askCard(Consumer<Protocol.CardInfo> onResult) {
        if (!canInstallApps()) return;
        instance.cardInfo = onResult;
        instance.cardAskSeq = instance.client.nextSeq();
        instance.client.sendFrame(Protocol.encodeFrame(Protocol.MSG_CARD_QUERY, instance.cardAskSeq, null));
    }

    @Override
    public void onCardInfo(int seq, Protocol.CardInfo info) {
        handler.post(() -> {
            if (seq != cardAskSeq || cardInfo == null) return;
            cardAskSeq = -1;
            cardInfo.accept(info);
        });
    }

    // Health history: fetched on connect and every quarter hour, in batches.
    private static final long HEALTH_SYNC_EVERY_MS = 15 * 60 * 1000L;
    private static volatile Runnable healthObserver;
    private static final java.util.concurrent.ExecutorService healthWriter =
            java.util.concurrent.Executors.newSingleThreadExecutor();
    private int healthSeq = -1;
    private boolean healthUnsupported;
    private long lastHealthSync;
    private final Runnable healthTimeout = () -> healthSeq = -1;

    /** Called on the main thread after new health records were stored. */
    public static void setHealthObserver(Runnable observer) {
        healthObserver = observer;
    }

    /** Asks the watch for new health records now (the Biostats screen opened). */
    public static void requestHealthSync() {
        CompanionForegroundService svc = instance;
        if (svc != null) svc.handler.post(() -> svc.syncHealth(true));
    }

    private void syncHealth(boolean now) {
        if (client == null || latestState != BleWatchClient.State.READY || healthUnsupported
                || healthSeq >= 0 || face != null) return;
        long elapsed = android.os.SystemClock.elapsedRealtime() - lastHealthSync;
        // Asked from the screen: at most once a minute; otherwise every quarter hour.
        long every = now ? 60_000L : HEALTH_SYNC_EVERY_MS;
        if (lastHealthSync != 0 && elapsed < every) return;
        lastHealthSync = android.os.SystemClock.elapsedRealtime();
        queryHealth(HealthStore.get(this).cursor());
    }

    private void queryHealth(long next) {
        int seq = client.nextSeq();
        if (client.sendFrame(Protocol.encodeHealthQuery(seq, next))) {
            healthSeq = seq;
            handler.postDelayed(healthTimeout, 8000);
        }
    }

    private void healthDone() {
        healthSeq = -1;
        HealthStore store = HealthStore.get(this);
        healthWriter.execute(() -> {
            store.save();
            handler.post(() -> {
                Runnable obs = healthObserver;
                if (obs != null) obs.run();
            });
        });
    }

    @Override
    public void onHealthRecords(int seq, Protocol.HealthBatch batch) {
        handler.post(() -> {
            if (seq != healthSeq || client == null) return;
            handler.removeCallbacks(healthTimeout);
            long next = HealthStore.get(this).add(batch);
            if (next < 0) queryHealth(0);
            else if (batch.more && batch.count() > 0) queryHealth(next);
            else healthDone();
        });
    }

    private final Runnable reconnectTask = this::openLink;
    private final Runnable linkRefreshTask = this::refreshLink;

    private void refreshLink() {
        if (client == null || latestState != BleWatchClient.State.READY) return;
        UpdateCheck.ifDue(this, () -> {
            if (observer != null) observer.onServiceStateChanged(latestState, latestProtoVersion); // it opens the pop-up
            else UpdateCheck.tell(this);
        });
        if (face == null && !update.busy()) { // a new system fills the link: nothing else that can wait
            if (observer != null) client.sendFrame(Protocol.encodeDeviceQuery(client.nextSeq()));
            publishMediaState();
            syncHealth(false);
        }
        handler.postDelayed(linkRefreshTask,
                observer != null ? LINK_REFRESH_INTERVAL_MS : LINK_REFRESH_BACKGROUND_MS);
    }

    private void publishMediaState() {
        MediaSessionSelector.SessionSnapshot session =
                MediaSessionBridge.queryActiveSnapshot(this, MediaSessionSelector.PKG_AUXIO);
        byte[] state = MediaSessionSelector.encodeSnapshot(0, session, true);
        if (!Arrays.equals(lastMediaState, state)
                && client.sendFrame(MediaSessionSelector.encodeSnapshot(client.nextSeq(), session, true))) {
            lastMediaState = state;
        }
    }

    public static void setObserver(Observer obs) {
        observer = obs;
        CompanionForegroundService svc = instance;
        if (obs != null && svc != null && latestState == BleWatchClient.State.READY) {
            // Back from the background: refresh now rather than up to 15 s later.
            svc.handler.removeCallbacks(svc.linkRefreshTask);
            svc.handler.post(svc.linkRefreshTask);
        }
        if (obs != null) {
            obs.onServiceStateChanged(latestState, latestProtoVersion);
            if (latestCapabilities != null) {
                obs.onServiceDeviceStatus(-1, latestCapabilities);
            } else if (latestTelemetry != null) {
                obs.onServiceTelemetry(latestTelemetry);
            }
        }
    }

    public static BleWatchClient.State currentState() { return latestState; }
    public static int protocolVersion() { return latestProtoVersion; }
    public static Protocol.Telemetry currentTelemetry() { return latestTelemetry; }
    public static Protocol.DeviceStatus currentCapabilities() { return latestCapabilities; }

    public static int nextSeq() {
        CompanionForegroundService svc = instance;
        return (svc != null && svc.client != null) ? svc.client.nextSeq() : -1;
    }

    public static boolean sendFrame(byte[] frame) {
        CompanionForegroundService svc = instance;
        return svc != null && svc.client != null && svc.client.sendFrame(frame);
    }

    public static void pushExternalWorkoutStats(Protocol.WorkoutStats stats) {
        CompanionForegroundService svc = instance;
        if (svc != null && svc.workoutLink != null) {
            svc.workoutLink.onPushedStats(stats);
        }
    }

    public static void clearExternalWorkoutStats() {
        CompanionForegroundService svc = instance;
        if (svc != null && svc.workoutLink != null) {
            svc.workoutLink.onClearPushedStats();
        }
    }

    public static void notifyRunstrWorkoutStats(Protocol.WorkoutStats stats) {
        CompanionForegroundService svc = instance;
        if (svc != null && svc.workoutLink != null) {
            svc.workoutLink.onRunstrNotification(stats);
        }
    }

    public static boolean isWorkoutWatchAppActive() {
        CompanionForegroundService svc = instance;
        return svc != null && svc.workoutLink != null && svc.workoutLink.isWatchAppActive();
    }

    public static void startConnection(Context context) {
        Intent intent = new Intent(context.getApplicationContext(), CompanionForegroundService.class);
        intent.setAction(ACTION_CONNECT);
        if (Build.VERSION.SDK_INT >= 26) {
            context.getApplicationContext().startForegroundService(intent);
        } else {
            context.getApplicationContext().startService(intent);
        }
    }

    public static void stopConnection(Context context) {
        Intent intent = new Intent(context.getApplicationContext(), CompanionForegroundService.class);
        intent.setAction(ACTION_DISCONNECT);
        context.getApplicationContext().startService(intent);
    }

    @Override
    public void onCreate() {
        super.onCreate();
        instance = this;
        pairing = new PairingStore(this);
        voice = new VoiceDictation(this, handler,
                frame -> { if (client != null) client.sendFrame(frame); },
                () -> client != null ? client.nextSeq() : 0);
        navMap = new RoadstrMapLink(this, handler, new RoadstrMapLink.Link() {
            @Override public boolean busy() { return face != null; }
            @Override public int nextSeq() { return client != null ? client.nextSeq() : 0; }
            @Override public boolean sendFrame(byte[] frame) { return client != null && client.sendFrame(frame); }
            @Override public void sendScene(byte[] scene, Consumer<Boolean> done) {
                if (client == null) done.accept(false);
                else startTransfer(Protocol.CHUNK_KIND_NAV_MAP, scene, R.string.tx_broken, percent -> {}, error -> done.accept(error == 0));
            }
        });
        workoutLink = new WorkoutTelemetryLink(this, handler, new WorkoutTelemetryLink.Link() {
            @Override public int nextSeq() { return client != null ? client.nextSeq() : -1; }
            @Override public boolean sendFrame(byte[] frame) { return client != null && client.sendFrame(frame); }
        }, cmd -> WatchNotificationListener.executeWorkoutFallbackCommand(this, cmd));
        update = new UpdateLink(this, handler, new UpdateLink.Link() {
            @Override public boolean ready() { return canInstallApps(); }
            @Override public int nextSeq() { return client != null ? client.nextSeq() : -1; }
            @Override public boolean sendFrame(byte[] frame) { return client != null && client.sendFrame(frame); }
            @Override public boolean sendQuick(byte[] frame) { return client != null && client.sendQuick(frame); }
            @Override public int room() { return client != null ? client.room() : 0; }
            @Override public void fast(boolean on) { if (client != null) client.setFast(on); }
        });
        ensureNotificationChannel();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent == null ? ACTION_CONNECT : intent.getAction();
        if (ACTION_DISCONNECT.equals(action)) {
            wantConnected = false;
            handler.removeCallbacks(reconnectTask);
            closeLink();
            latestState = BleWatchClient.State.IDLE;
            latestProtoVersion = 0;
            latestTelemetry = null;
            latestCapabilities = null;
            notifyObserverState();
            stopForeground(STOP_FOREGROUND_REMOVE);
            stopSelf();
            return START_NOT_STICKY;
        }
        wantConnected = true;
        reconnectAttempt = 0;
        directFailures = 0;
        triedAddresses.clear();
        promoteForeground(getString(R.string.sv_connecting));
        openLink();
        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        wantConnected = false;
        handler.removeCallbacks(reconnectTask);
        stopSearch();
        if (callsBonding != null) callsBonding.cancel();
        closeLink();
        navMap.close();
        if (workoutLink != null) workoutLink.close();
        if (instance == this) instance = null;
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    private void openLink() {
        if (!wantConnected || callsBonding != null) return;
        handler.removeCallbacks(reconnectTask);
        stopSearch();
        closeLink();
        try {
            if (!pairing.hasPairing()) {
                wantConnected = false;
                stopSelf();
                return;
            }
            BluetoothManager mgr = getSystemService(BluetoothManager.class);
            BluetoothAdapter adapter = mgr == null ? null : mgr.getAdapter();
            if (adapter == null || !adapter.isEnabled()) {
                scheduleReconnect();
                return;
            }
            if (WatchLocator.shouldSearch(directFailures) && canScan() && startSearch(adapter)) {
                updateNotification(getString(R.string.sv_searching));
                return;
            }
            connectTo(adapter, pairing.address(), null);
        } catch (IllegalArgumentException error) {
            scheduleReconnect();
        }
    }

    /** Opens the encrypted link to address; adopt is the address to remember once it authenticates. */
    private void connectTo(BluetoothAdapter adapter, String address, String adopt) {
        byte[] key = null;
        try {
            key = pairing.load();
            if (key == null) {
                scheduleReconnect();
                return;
            }
            adoptAddress = adopt;
            client = new BleWatchClient(key);
            client.setListener(this);
            client.connect(this, adapter.getRemoteDevice(address));
        } catch (GeneralSecurityException | IOException | IllegalArgumentException error) {
            scheduleReconnect();
        } finally {
            if (key != null) Arrays.fill(key, (byte) 0);
        }
    }

    private boolean canScan() {
        if (Build.VERSION.SDK_INT >= 31) {
            return checkSelfPermission(Manifest.permission.BLUETOOTH_SCAN) == PackageManager.PERMISSION_GRANTED;
        }
        return checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED;
    }

    /** Listens for watches advertising the Spellbound service; false when scanning is not possible. */
    private boolean startSearch(BluetoothAdapter adapter) {
        BluetoothLeScanner scanner = adapter.getBluetoothLeScanner();
        if (scanner == null) return false;
        stopSearch();
        heardAddresses.clear();
        searchCallback = new ScanCallback() {
            @Override
            public void onScanResult(int callbackType, ScanResult result) {
                BluetoothDevice device = result.getDevice();
                if (device == null) return;
                handler.post(() -> {
                    if (searchCallback == null) return; // the search already ended
                    heardAddresses.add(device.getAddress());
                    String next = WatchLocator.nextCandidate(pairing.address(), heardAddresses, triedAddresses);
                    if (next != null) {
                        stopSearch();
                        tryCandidate(next);
                    }
                });
            }

            @Override
            public void onScanFailed(int errorCode) {
                handler.post(() -> {
                    if (searchCallback == null) return;
                    stopSearch();
                    directFailures = 0; // fall back to the saved address
                    scheduleReconnect();
                });
            }
        };
        try {
            ScanFilter filter = new ScanFilter.Builder().setServiceUuid(new ParcelUuid(BleWatchClient.SERVICE_UUID)).build();
            ScanSettings settings = new ScanSettings.Builder().setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY).build();
            scanner.startScan(Collections.singletonList(filter), settings, searchCallback);
        } catch (SecurityException | IllegalStateException error) {
            searchCallback = null;
            return false;
        }
        handler.postDelayed(searchTimeout, WatchLocator.SEARCH_MS);
        return true;
    }

    private void stopSearch() {
        handler.removeCallbacks(searchTimeout);
        ScanCallback callback = searchCallback;
        searchCallback = null;
        if (callback == null) return;
        try {
            BluetoothManager mgr = getSystemService(BluetoothManager.class);
            BluetoothAdapter adapter = mgr == null ? null : mgr.getAdapter();
            BluetoothLeScanner scanner = adapter == null ? null : adapter.getBluetoothLeScanner();
            if (scanner != null) scanner.stopScan(callback);
        } catch (SecurityException | IllegalStateException ignored) {
            // Bluetooth was switched off or the permission revoked: nothing left to stop.
        }
    }

    /** The search heard nothing worth a connection: try the saved address again before searching again. */
    private void finishSearch() {
        if (searchCallback == null) return;
        stopSearch();
        directFailures = 0;
        triedAddresses.clear();
        scheduleReconnect();
    }

    private void tryCandidate(String address) {
        triedAddresses.add(address);
        BluetoothManager mgr = getSystemService(BluetoothManager.class);
        BluetoothAdapter adapter = mgr == null ? null : mgr.getAdapter();
        if (adapter == null || !adapter.isEnabled()) {
            scheduleReconnect();
            return;
        }
        boolean saved = address.equals(WatchLocator.normalize(pairing.address()));
        updateNotification(saved ? getString(R.string.sv_connecting) : getString(R.string.sv_checking));
        connectTo(adapter, address, saved ? null : address);
    }

    /** The link authenticated: remember where the watch is now. */
    private void adoptIfMoved() {
        String address = adoptAddress;
        adoptAddress = null;
        directFailures = 0;
        triedAddresses.clear();
        if (address == null || address.equals(WatchLocator.normalize(pairing.address()))) return;
        try {
            pairing.rebind(address);
        } catch (GeneralSecurityException | IOException | IllegalArgumentException error) {
            updateNotification(getString(R.string.sv_not_saved));
        }
    }

    private void closeLink() {
        handler.removeCallbacks(linkRefreshTask);
        if (voice != null) voice.cancel();
        navMap.stop();
        if (workoutLink != null) workoutLink.stop();
        lastMediaState = null;
        finishFace(R.string.tx_broken);
        finishApps(false);
        finishRemove(false);
        finishCard(false);
        update.onLost();
        WatchNotificationListener.attachClient(null);
        if (client != null) {
            client.setListener(null);
            client.disconnect();
            client = null;
        }
    }

    private void scheduleReconnect() {
        if (!wantConnected) return;
        long delay = BACKOFF_MS[Math.min(reconnectAttempt, BACKOFF_MS.length - 1)];
        reconnectAttempt++;
        updateNotification(getString(R.string.sv_waiting, delay / 1000L));
        handler.removeCallbacks(reconnectTask);
        handler.postDelayed(reconnectTask, delay);
    }

    @Override
    public void onConnectionChanged(BleWatchClient.State state) {
        handler.post(() -> {
            latestState = state;
            latestProtoVersion = client == null ? 0 : client.getProtocolVersion();
            handler.removeCallbacks(linkRefreshTask);
            handler.removeCallbacks(healthTimeout);
            healthSeq = -1;
            lastMediaState = null;
            if (state == BleWatchClient.State.READY && client != null) {
                healthUnsupported = false;
                lastHealthSync = 0;
                reconnectAttempt = 0;
                adoptIfMoved();
                WatchNotificationListener.attachClient(client);
                String protoTag = latestProtoVersion >= 3 ? "v3 FIPS 140-3"
                        : latestProtoVersion == 2 ? "v2 X25519" : "v1";
                updateNotification(getString(R.string.sv_connected, protoTag));
                // Automatically sync time (with local timezone) and query watch capabilities.
                long nowMs = System.currentTimeMillis();
                int tzMin = TimeZone.getDefault().getOffset(nowMs) / 60000;
                client.sendFrame(Protocol.encodeTimeSync(client.nextSeq(), nowMs / 1000L, tzMin));
                sendLanguage();
                client.sendFrame(Protocol.encodeDeviceQuery(client.nextSeq()));
                publishMediaState();
                update.onReady();
                handler.postDelayed(linkRefreshTask, LINK_REFRESH_INTERVAL_MS);
            } else {
                HealthStore store = HealthStore.get(this);
                healthWriter.execute(store::save); // keep what a cut-short sync brought
                navMap.stop();
                if (workoutLink != null) workoutLink.stop();
                finishFace(R.string.tx_broken);
                finishApps(false);
                finishRemove(false);
                finishCard(false);
                update.onLost();
                WatchNotificationListener.attachClient(null);
                latestTelemetry = null;
                latestCapabilities = null;
                if (state == BleWatchClient.State.FAILED && wantConnected) {
                    if (adoptAddress == null) {
                        directFailures++;
                        scheduleReconnect();
                    } else {
                        // Not our watch (or not reachable): hear the next one out, else wait.
                        adoptAddress = null;
                        String next = WatchLocator.nextCandidate(pairing.address(), heardAddresses, triedAddresses);
                        if (next != null) tryCandidate(next);
                        else {
                            directFailures = 0;
                            triedAddresses.clear();
                            scheduleReconnect();
                        }
                    }
                } else if (state == BleWatchClient.State.CONNECTING || state == BleWatchClient.State.AUTHENTICATING) {
                    updateNotification(getString(R.string.sv_encrypting));
                }
            }
            notifyObserverState();
        });
    }

    @Override
    public void onTelemetry(Protocol.Telemetry telemetry) {
        handler.post(() -> {
            latestTelemetry = telemetry;
            Observer obs = observer;
            if (obs != null) obs.onServiceTelemetry(telemetry);
        });
    }

    @Override
    public void onDeviceStatus(int seq, Protocol.DeviceStatus status) {
        handler.post(() -> {
            latestCapabilities = status;
            latestTelemetry = status.telemetry;
            Observer obs = observer;
            if (obs != null) obs.onServiceDeviceStatus(seq, status);
        });
    }

    /** The watch follows the language the app is shown in. */
    private void sendLanguage() {
        if (client == null || latestState != BleWatchClient.State.READY) return;
        client.sendFrame(Protocol.encodeLanguage(client.nextSeq(), getString(R.string.language)));
    }

    @Override
    public void onConfigurationChanged(Configuration config) {
        super.onConfigurationChanged(config);
        sendLanguage();
    }

    @Override
    public void onReply(int seq, boolean accepted) {
        handler.post(() -> {
            if (!accepted) navMap.onRefused(seq);
            if (!accepted && update.onRefused(seq)) return;
            if (seq == cardSeq) {
                finishCard(accepted);
                return;
            }
            if (seq == cardAskSeq) {
                cardAskSeq = -1; // a watch from before the payment card
                return;
            }
            if (!accepted && face != null && face.seq == seq) {
                finishFace(face.refused);
                return;
            }
            if (seq == appsSeq && !accepted) {
                finishApps(false);
                return;
            }
            if (seq == removeSeq) {
                finishRemove(accepted);
                return;
            }
            if (seq == callsPairSeq) {
                callsPairSeq = -1;
                if (accepted) {
                    beginCallsBonding();
                } else {
                    callsStatusMessage(getString(R.string.bond_turn_on));
                }
                return;
            }
            if (!accepted && seq == healthSeq) {
                // A watch image older than the health history (before v65).
                handler.removeCallbacks(healthTimeout);
                healthSeq = -1;
                healthUnsupported = true;
                return;
            }
            Observer obs = observer;
            if (obs != null) obs.onServiceReply(seq, accepted);
        });
    }

    @Override
    public void onNavMapWant(Protocol.NavMapWant want) {
        handler.post(() -> {
            if (client != null && latestState == BleWatchClient.State.READY) navMap.onWatchWants(want);
        });
    }

    @Override
    public void onWorkoutStatsWant(boolean on) {
        handler.post(() -> {
            if (client != null && latestState == BleWatchClient.State.READY && workoutLink != null) {
                workoutLink.onWatchWants(on);
            }
        });
    }

    @Override
    public void onWorkoutCmd(int cmd) {
        handler.post(() -> {
            if (workoutLink != null) workoutLink.onWatchCommand(cmd);
        });
    }

    @Override
    public void onVoiceStart(Protocol.VoiceStart start) {
        handler.post(() -> voice.onStart(start));
    }

    @Override
    public void onVoiceData(Protocol.VoiceData data) {
        handler.post(() -> voice.onData(data));
    }

    @Override
    public void onVoiceEnd(long session, int reason) {
        handler.post(() -> voice.onEnd(session, reason));
    }

    /**
     * Pairs the phone with the watch over Bluetooth Classic, for calls on the
     * watch. status hears each step, on the main thread. False when the watch
     * is not connected.
     */
    public static boolean pairForCalls(Consumer<String> status) {
        CompanionForegroundService svc = instance;
        if (svc == null || svc.client == null || svc.callsBonding != null || latestState != BleWatchClient.State.READY) {
            return false;
        }
        int seq = svc.client.nextSeq();
        svc.callsStatus = status;
        svc.callsPairSeq = seq;
        if (!svc.client.sendFrame(Protocol.encodeCallsPair(seq))) {
            svc.callsPairSeq = -1;
            return false;
        }
        return true;
    }

    private void callsStatusMessage(String text) {
        Consumer<String> status = callsStatus;
        if (status != null) status.accept(text);
    }

    /** The watch opened its pairing window: drop the LE link, bond over Classic, reconnect. */
    private void beginCallsBonding() {
        BluetoothManager mgr = getSystemService(BluetoothManager.class);
        BluetoothAdapter adapter = mgr == null ? null : mgr.getAdapter();
        if (adapter == null || !pairing.hasPairing() || !canScan()) {
            callsStatusMessage(getString(R.string.bond_nearby));
            return;
        }
        handler.removeCallbacks(reconnectTask);
        closeLink();
        latestState = BleWatchClient.State.IDLE;
        updateNotification(getString(R.string.bond_pairing));
        Observer obs = observer;
        if (obs != null) obs.onServiceStateChanged(latestState, 0);
        callsBonding = new CallsBonding(this, handler, adapter, pairing.address(), this::callsStatusMessage, () -> {
            callsBonding = null;
            callsStatus = null;
            // Give the stack a moment before the LE link comes back.
            handler.postDelayed(this::openLink, 1500);
        });
        callsBonding.start();
    }

    @Override
    public void onNotifyAction(Protocol.NotifyActionEvent event) {
        handler.post(() -> {
            boolean done = WatchNotificationListener.executeWatchAction(this, event);
            if (client != null) {
                client.sendFrame(Protocol.encodeNotifyResult(client.nextSeq(), event.notifId, event.actionIndex, done));
            }
        });
    }

    @Override
    public void onMediaCommand(Protocol.MediaCommandEvent event) {
        handler.post(() -> {
            if (client != null && MediaSessionBridge.dispatchCommand(this, event, MediaSessionSelector.PKG_AUXIO)) {
                publishMediaState();
            }
        });
    }

    private void notifyObserverState() {
        Observer obs = observer;
        if (obs != null) obs.onServiceStateChanged(latestState, latestProtoVersion);
    }

    private void ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT >= 26) {
            NotificationChannel ch = new NotificationChannel(
                    CHANNEL_ID, getString(R.string.sv_channel), NotificationManager.IMPORTANCE_LOW);
            ch.setDescription(getString(R.string.sv_channel_text));
            NotificationManager nm = getSystemService(NotificationManager.class);
            if (nm != null) nm.createNotificationChannel(ch);
        }
    }

    private Notification buildNotification(String text) {
        Intent open = new Intent(this, MainActivity.class);
        PendingIntent pi = PendingIntent.getActivity(this, 0, open,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder b = Build.VERSION.SDK_INT >= 26
                ? new Notification.Builder(this, CHANNEL_ID)
                : new Notification.Builder(this);
        return b.setContentTitle("SpellboundFit")
                .setContentText(text)
                .setSmallIcon(android.R.drawable.stat_sys_data_bluetooth)
                .setOngoing(true)
                .setContentIntent(pi)
                .build();
    }

    private void promoteForeground(String text) {
        Notification notif = buildNotification(text);
        if (Build.VERSION.SDK_INT >= 30 && checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
            // The microphone type lets the recognizer hear watch dictation while the
            // app is in the background. Android refuses it when the service starts
            // from the background (boot, a reconnect): then calls go on without it.
            try {
                startForeground(NOTIFICATION_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE
                        | ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE);
                return;
            } catch (RuntimeException refused) {
                // fall through to the connected-device type alone
            }
        }
        if (Build.VERSION.SDK_INT >= 29) {
            startForeground(NOTIFICATION_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE);
        } else {
            startForeground(NOTIFICATION_ID, notif);
        }
    }

    private void updateNotification(String text) {
        NotificationManager nm = getSystemService(NotificationManager.class);
        if (nm != null) nm.notify(NOTIFICATION_ID, buildNotification(text));
    }
}
