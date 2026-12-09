package dev.spellboundfit.service;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothManager;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import dev.spellboundfit.MainActivity;
import dev.spellboundfit.PairingStore;
import dev.spellboundfit.ble.BleWatchClient;
import dev.spellboundfit.media.MediaSessionBridge;
import dev.spellboundfit.media.MediaSessionSelector;
import dev.spellboundfit.protocol.Protocol;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.util.Arrays;
import java.util.TimeZone;
import java.util.List;
import java.util.function.Consumer;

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
    private boolean wantConnected;
    private int reconnectAttempt;
    private FaceTransfer face;
    private int faceId;
    private byte[] lastMediaState;
    private final Runnable faceTimeout = () -> finishFace("Conferma non ricevuta. Controlla la watch face prima di riprovare.");

    private static final class FaceTransfer {
        final int id;
        final List<byte[]> chunks;
        final Consumer<String> result;
        int index;
        int seq;

        FaceTransfer(int id, byte[] image, Consumer<String> result) {
            this.id = id;
            this.chunks = Protocol.chunkPayloads(id, Protocol.CHUNK_KIND_WATCH_FACE, image);
            this.result = result;
        }
    }

    public static boolean canInstallFace() {
        return latestState == BleWatchClient.State.READY && latestProtoVersion >= 2 &&
                latestCapabilities != null && (latestCapabilities.supported & Protocol.CAPABILITY_WATCH_FACE) != 0;
    }

    public static void installFace(byte[] data, Consumer<String> onResult) {
        CompanionForegroundService svc = instance;
        if (svc == null || !canInstallFace() || svc.client == null) {
            onResult.accept("Connetti un orologio compatibile con le watch face.");
            return;
        }
        if (svc.face != null) {
            onResult.accept("È già in corso un trasferimento.");
            return;
        }
        svc.face = new FaceTransfer(++svc.faceId & 0xFFFF, data, onResult);
        svc.sendFaceChunk();
    }

    private void sendFaceChunk() {
        face.seq = client.nextSeq();
        byte[] frame = Protocol.encodeFrame(Protocol.MSG_CHUNK, face.seq, face.chunks.get(face.index));
        if (client.sendFrame(frame)) handler.postDelayed(faceTimeout, 8000);
        else finishFace("Trasferimento interrotto. Riconnetti l’orologio e riprova.");
    }

    private void finishFace(String error) {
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
                finishFace("Conferma non valida dall’orologio.");
                return;
            }
            handler.removeCallbacks(faceTimeout);
            if (last) finishFace(null);
            else {
                face.index = next;
                sendFaceChunk();
            }
        });
    }

    private final Runnable reconnectTask = this::openLink;
    private final Runnable linkRefreshTask = this::refreshLink;

    private void refreshLink() {
        if (client == null || latestState != BleWatchClient.State.READY) return;
        if (face == null) {
            if (observer != null) client.sendFrame(Protocol.encodeDeviceQuery(client.nextSeq()));
            publishMediaState();
        }
        handler.postDelayed(linkRefreshTask, LINK_REFRESH_INTERVAL_MS);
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
        promoteForeground("Connessione a SpellboundOS…");
        openLink();
        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        wantConnected = false;
        handler.removeCallbacks(reconnectTask);
        closeLink();
        if (instance == this) instance = null;
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    private void openLink() {
        if (!wantConnected) return;
        handler.removeCallbacks(reconnectTask);
        closeLink();
        byte[] key = null;
        try {
            key = pairing.load();
            if (key == null || !pairing.hasPairing()) {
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
            client = new BleWatchClient(key);
            client.setListener(this);
            client.connect(this, adapter.getRemoteDevice(pairing.address()));
        } catch (GeneralSecurityException | IOException | IllegalArgumentException error) {
            scheduleReconnect();
        } finally {
            if (key != null) Arrays.fill(key, (byte) 0);
        }
    }

    private void closeLink() {
        handler.removeCallbacks(linkRefreshTask);
        lastMediaState = null;
        finishFace("Collegamento interrotto durante il trasferimento.");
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
        updateNotification("In attesa dell’orologio (riconnessione tra " + (delay / 1000L) + "s)");
        handler.removeCallbacks(reconnectTask);
        handler.postDelayed(reconnectTask, delay);
    }

    @Override
    public void onConnectionChanged(BleWatchClient.State state) {
        handler.post(() -> {
            latestState = state;
            latestProtoVersion = client == null ? 0 : client.getProtocolVersion();
            handler.removeCallbacks(linkRefreshTask);
            lastMediaState = null;
            if (state == BleWatchClient.State.READY && client != null) {
                reconnectAttempt = 0;
                WatchNotificationListener.attachClient(client);
                String protoTag = latestProtoVersion >= 3 ? "v3 FIPS 140-3"
                        : latestProtoVersion == 2 ? "v2 X25519" : "v1";
                updateNotification("SpellboundOS connesso (" + protoTag + ")");
                // Automatically sync time (with local timezone) and query watch capabilities.
                long nowMs = System.currentTimeMillis();
                int tzMin = TimeZone.getDefault().getOffset(nowMs) / 60000;
                client.sendFrame(Protocol.encodeTimeSync(client.nextSeq(), nowMs / 1000L, tzMin));
                client.sendFrame(Protocol.encodeDeviceQuery(client.nextSeq()));
                publishMediaState();
                handler.postDelayed(linkRefreshTask, LINK_REFRESH_INTERVAL_MS);
            } else {
                finishFace("Collegamento interrotto durante il trasferimento.");
                WatchNotificationListener.attachClient(null);
                latestTelemetry = null;
                latestCapabilities = null;
                if (state == BleWatchClient.State.FAILED && wantConnected) {
                    scheduleReconnect();
                } else if (state == BleWatchClient.State.CONNECTING || state == BleWatchClient.State.AUTHENTICATING) {
                    updateNotification("Connessione cifrata a SpellboundOS…");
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

    @Override
    public void onReply(int seq, boolean accepted) {
        handler.post(() -> {
            if (!accepted && face != null && face.seq == seq) {
                finishFace("L’orologio ha rifiutato la watch face.");
                return;
            }
            Observer obs = observer;
            if (obs != null) obs.onServiceReply(seq, accepted);
        });
    }

    @Override
    public void onNotifyAction(Protocol.NotifyActionEvent event) {
        handler.post(() -> WatchNotificationListener.executeWatchAction(event));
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
                    CHANNEL_ID, "Connessione SpellboundOS", NotificationManager.IMPORTANCE_LOW);
            ch.setDescription("Mantiene attivo il collegamento Bluetooth cifrato con l’orologio.");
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
