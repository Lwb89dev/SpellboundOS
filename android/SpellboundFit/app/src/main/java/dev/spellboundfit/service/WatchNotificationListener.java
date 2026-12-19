package dev.spellboundfit.service;

import android.app.Notification;
import android.app.PendingIntent;
import android.app.RemoteInput;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;
import android.media.AudioManager;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.Parcelable;
import android.os.SystemClock;
import android.service.notification.NotificationListenerService;
import android.service.notification.StatusBarNotification;
import android.util.Log;
import dev.spellboundfit.ble.BleWatchClient;
import dev.spellboundfit.nostr.NostrEventModel;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.roadstr.RoadstrParser;
import dev.spellboundfit.workout.RunstrWorkoutParser;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Bridges Android notifications and Roadstr turn-by-turn navigation updates to
 * SpellboundOS, and executes watch-triggered notification actions on the phone.
 */
public final class WatchNotificationListener extends NotificationListenerService {
    private static volatile BleWatchClient activeClient;
    private static final Map<Long, Notification.Action[]> actionIntents = new ConcurrentHashMap<>();
    /** Notifications dismissed on the phone while the watch was away: it drops them when it is back. */
    private static final Set<Long> removedWhileAway = ConcurrentHashMap.newKeySet();
    /** Keys of incoming calls already ringing on the watch (a re-post must not ring again). */
    private static final RingingCalls ringingCalls = new RingingCalls();
    private static final Map<String, Long> notificationIds = new ConcurrentHashMap<>();
    /** Keys of notifications currently shown on the watch as turn-by-turn guidance. */
    private static final Set<String> navigationKeys = ConcurrentHashMap.newKeySet();
    /** Most recent active Kratos / RUNSTR workout notification id, for watch-app command fallback. */
    private static volatile long lastWorkoutNotifId = -1L;
    private static volatile String lastRunstrNotifKey;
    /** What the watch last got for each notification, to tell an update from a new one. */
    private static final Map<String, Sent> sentToWatch = new ConcurrentHashMap<>();
    /** The least time between two silent updates of one notification. */
    private static final long QUIET_INTERVAL_MS = 5000L;

    private static final class Sent {
        final long at;
        final List<String> actions;
        final long newestMessage;
        final String title;

        Sent(long at, List<String> actions, long newestMessage, String title) {
            this.at = at;
            this.title = title;
            this.actions = actions;
            this.newestMessage = newestMessage;
        }
    }

    private final Handler refresher = new Handler(Looper.getMainLooper());
    private final Set<String> refreshing = ConcurrentHashMap.newKeySet();

    private static final NostrEventModel.Deduplicator nostrDedup = new NostrEventModel.Deduplicator(120L);
    // Ids start from the clock, not from 1: after the app restarts, a new
    // notification must not take the id of an older one still on the watch
    // (the watch replaces a notification posted again under the same id).
    private static final AtomicInteger nextId =
            new AtomicInteger((int) ((System.currentTimeMillis() / 1000L) & 0x3FFFFFFFL) | 1);

    public static synchronized void attachClient(BleWatchClient client) {
        if (client == activeClient) return;
        // The ids and the actions stay: the watch still shows the notifications
        // it got before the link dropped, and they must still be answerable.
        navigationKeys.clear();
        ringingCalls.clear();
        sentToWatch.clear();
        nostrDedup.clear();
        activeClient = client;
        if (client == null) return;
        for (Long id : removedWhileAway) {
            if (client.sendFrame(Protocol.encodeNotifyDismiss(client.nextSeq(), id))) removedWhileAway.remove(id);
        }
    }

    /**
     * Runs an action the wearer picked on the watch. A reply carries its text,
     * handed to the app through the action's RemoteInput, as a reply typed on
     * the phone would be.
     */
    public static boolean executeWatchAction(Context context, Protocol.NotifyActionEvent event) {
        Notification.Action[] actions = actionIntents.get(event.notifId);
        if (actions == null || event.actionIndex < 0 || event.actionIndex >= actions.length
                || actions[event.actionIndex] == null) {
            return false;
        }
        Notification.Action action = actions[event.actionIndex];
        try {
            RemoteInput[] inputs = action.getRemoteInputs();
            if (event.replyText != null) {
                if (inputs == null || inputs.length == 0) return false;
                Intent fill = new Intent();
                Bundle results = new Bundle();
                for (RemoteInput input : inputs) {
                    results.putCharSequence(input.getResultKey(), event.replyText);
                }
                RemoteInput.addResultsToIntent(inputs, fill, results);
                if (Build.VERSION.SDK_INT >= 28) RemoteInput.setResultsSource(fill, RemoteInput.SOURCE_FREE_FORM_INPUT);
                action.actionIntent.send(context, 0, fill);
                return true;
            }
            if (inputs != null && inputs.length > 0) return false; // needs text
            action.actionIntent.send();
            return true;
        } catch (PendingIntent.CanceledException | RuntimeException e) {
            Log.w("SpellboundFit", "Watch action not run: " + e.getClass().getSimpleName());
            return false;
        }
    }

    /**
     * Fallback command router when the watch app taps Pause/Resume/Lap/Stop and
     * no ContentProvider (e.g. an unmodified RUNSTR build) handled the command.
     */
    public static boolean executeWorkoutFallbackCommand(Context context, int cmd) {
        long id = lastWorkoutNotifId;
        if (id <= 0) return false;
        Notification.Action[] actions = actionIntents.get(id);
        if (actions == null) return false;
        String[] needles;
        switch (cmd) {
            case Protocol.WK_CMD_PAUSE:
                needles = new String[]{"pause", "pausa"};
                break;
            case Protocol.WK_CMD_RESUME:
                needles = new String[]{"resume", "ripren", "continue"};
                break;
            case Protocol.WK_CMD_LAP:
                needles = new String[]{"lap", "giro"};
                break;
            case Protocol.WK_CMD_STOP:
                needles = new String[]{"stop", "end", "finish", "termina"};
                break;
            default:
                return false;
        }
        for (int i = 0; i < actions.length; i++) {
            Notification.Action a = actions[i];
            if (a == null || a.title == null) continue;
            String label = a.title.toString().toLowerCase(java.util.Locale.ROOT);
            for (String needle : needles) {
                if (label.contains(needle)) {
                    return executeWatchAction(context, new Protocol.NotifyActionEvent(id, i));
                }
            }
        }
        return false;
    }

    /** The app's name as the launcher shows it ("WhatsApp", not "whatsapp"). */
    private String appLabel(String pkg) {
        try {
            PackageManager pm = getPackageManager();
            ApplicationInfo info = pm.getApplicationInfo(pkg, 0);
            CharSequence label = pm.getApplicationLabel(info);
            if (label != null && label.length() > 0) return label.toString();
        } catch (PackageManager.NameNotFoundException | RuntimeException ignored) {
            // not visible to this app: fall back to the package name
        }
        String last = pkg.contains(".") ? pkg.substring(pkg.lastIndexOf('.') + 1) : pkg;
        return last.isEmpty() ? pkg : Character.toUpperCase(last.charAt(0)) + last.substring(1);
    }

    /**
     * The whole text of a notification: the expanded text when there is one, the
     * last messages of a conversation, or the lines of an inbox summary.
     */
    static String fullText(Bundle extras) {
        CharSequence big = extras.getCharSequence(Notification.EXTRA_BIG_TEXT);
        CharSequence text = extras.getCharSequence(Notification.EXTRA_TEXT);
        Parcelable[] messages = extras.getParcelableArray(Notification.EXTRA_MESSAGES);
        if (messages != null && messages.length > 0) {
            boolean group = extras.getBoolean(Notification.EXTRA_IS_GROUP_CONVERSATION, false);
            StringBuilder sb = new StringBuilder();
            for (int i = Math.max(0, messages.length - 6); i < messages.length; i++) {
                if (!(messages[i] instanceof Bundle)) continue;
                Bundle m = (Bundle) messages[i];
                CharSequence body = m.getCharSequence("text");
                if (body == null) continue;
                if (sb.length() > 0) sb.append('\n');
                CharSequence sender = m.getCharSequence("sender");
                if (group && sender != null) sb.append(sender).append(": ");
                sb.append(body);
            }
            if (sb.length() > 0) return sb.toString();
        }
        CharSequence[] lines = extras.getCharSequenceArray(Notification.EXTRA_TEXT_LINES);
        if (lines != null && lines.length > 0 && (big == null || big.length() == 0)) {
            StringBuilder sb = new StringBuilder();
            for (CharSequence l : lines) {
                if (l == null) continue;
                if (sb.length() > 0) sb.append('\n');
                sb.append(l);
            }
            return sb.toString();
        }
        if (big != null && (text == null || big.length() >= text.length())) return big.toString();
        return text == null ? "" : text.toString();
    }

    private static final String[] ANSWER_WORDS = {"answer", "rispondi", "accept", "accetta"};

    /** Whether a call notification is ringing (not a call already in progress). */
    private static boolean isRinging(Notification n) {
        Bundle extras = n.extras;
        if (android.os.Build.VERSION.SDK_INT >= 31 && extras.containsKey(Notification.EXTRA_CALL_TYPE)) {
            int type = extras.getInt(Notification.EXTRA_CALL_TYPE);
            return type == Notification.CallStyle.CALL_TYPE_INCOMING
                    || type == Notification.CallStyle.CALL_TYPE_SCREENING;
        }
        if (n.actions == null) return false;
        for (Notification.Action a : n.actions) {
            if (a == null || a.title == null) continue;
            String t = a.title.toString().toLowerCase(java.util.Locale.ROOT);
            for (String w : ANSWER_WORDS) {
                if (t.contains(w)) return true;
            }
        }
        return false;
    }

    /** An AudioManager.OnModeChangedListener (Android 12 and later). */
    private Object callModeListener;

    @Override
    public void onListenerConnected() {
        forgetGone();
        if (Build.VERSION.SDK_INT < 31 || callModeListener != null) return;
        AudioManager audio = getSystemService(AudioManager.class);
        if (audio == null) return;
        // The audio mode changes the moment a call is answered, whatever the
        // dialer does with its notification.
        AudioManager.OnModeChangedListener listener = mode -> {
            if (mode == AudioManager.MODE_IN_CALL || mode == AudioManager.MODE_IN_COMMUNICATION) callAnswered();
        };
        audio.addOnModeChangedListener(getMainExecutor(), listener);
        callModeListener = listener;
    }

    /** Drops what was dismissed while Android had this listener unbound. */
    private void forgetGone() {
        StatusBarNotification[] active;
        try {
            active = getActiveNotifications();
        } catch (RuntimeException disconnected) {
            return;
        }
        if (active == null) return;
        Set<String> keys = new java.util.HashSet<>();
        for (StatusBarNotification sbn : active) keys.add(sbn.getKey());
        for (Map.Entry<String, Long> e : notificationIds.entrySet()) {
            if (keys.contains(e.getKey()) || !notificationIds.remove(e.getKey(), e.getValue())) continue;
            actionIntents.remove(e.getValue());
            removedWhileAway.add(e.getValue());
        }
    }

    @Override
    public void onListenerDisconnected() {
        stopWatchingCalls();
    }

    @Override
    public void onDestroy() {
        stopWatchingCalls();
        super.onDestroy();
    }

    private void stopWatchingCalls() {
        refresher.removeCallbacksAndMessages(null);
        refreshing.clear();
        if (Build.VERSION.SDK_INT < 31 || callModeListener == null) return;
        AudioManager audio = getSystemService(AudioManager.class);
        if (audio != null) {
            audio.removeOnModeChangedListener((AudioManager.OnModeChangedListener) callModeListener);
        }
        callModeListener = null;
    }

    /** Sends the then current state of a notification, once, after {@code wait} ms. */
    private void refreshLater(String key, long wait) {
        if (!refreshing.add(key)) return;
        refresher.postDelayed(() -> {
            refreshing.remove(key);
            StatusBarNotification[] current;
            try {
                current = getActiveNotifications(new String[]{key});
            } catch (RuntimeException disconnected) {
                return;
            }
            if (current == null) return;
            for (StatusBarNotification sbn : current) onNotificationPosted(sbn);
        }, wait);
    }

    /** When the last message of a conversation was written, or 0 for anything else. */
    private static long newestMessage(Bundle extras) {
        Parcelable[] messages = extras.getParcelableArray(Notification.EXTRA_MESSAGES);
        long newest = 0L;
        if (messages != null) {
            for (Parcelable m : messages) {
                if (m instanceof Bundle) newest = Math.max(newest, ((Bundle) m).getLong("time", 0L));
            }
        }
        return newest;
    }

    private static void callAnswered() {
        BleWatchClient client = activeClient;
        if (client == null) return;
        for (String key : ringingCalls.ringing()) dismissOnWatch(client, key);
    }

    private static void dismissOnWatch(BleWatchClient client, String key) {
        sentToWatch.remove(key); // a late re-post of this call must not bring it back
        Long id = notificationIds.get(key);
        if (id != null) client.sendFrame(Protocol.encodeNotifyDismiss(client.nextSeq(), id));
    }

    @Override
    public void onNotificationPosted(StatusBarNotification sbn) {
        BleWatchClient client = activeClient;
        if (client == null || sbn == null) return;
        // Notification text is untrusted input: a parsing bug must never take the app down.
        try {
            forward(client, sbn);
        } catch (RuntimeException error) {
            Log.w("SpellboundFit", "Notification not forwarded", error);
        }
    }

    private void forward(BleWatchClient client, StatusBarNotification sbn) {
        Notification n = sbn.getNotification();
        if (n == null || n.extras == null) return;
        Bundle extras = n.extras;
        CharSequence titleCs = extras.getCharSequence(Notification.EXTRA_TITLE);
        String title = titleCs == null ? "" : titleCs.toString();
        String body = fullText(extras);
        String pkg = sbn.getPackageName() == null ? "app" : sbn.getPackageName();
        if (pkg.equals(getPackageName())) return;

        // First of all, whatever the filters below say: a call that rang on the
        // watch and no longer rings (answered on the phone) leaves it. The
        // dialer's notification for the call in progress may carry no call
        // category at all.
        boolean call = Notification.CATEGORY_CALL.equals(n.category);
        boolean ringing = call && isRinging(n);
        if (!ringing && ringingCalls.posted(sbn.getKey(), false) == RingingCalls.Change.STOP) {
            dismissOnWatch(client, sbn.getKey());
            return;
        }
        // A group summary repeats its children, which are forwarded on their own.
        if ((n.flags & Notification.FLAG_GROUP_SUMMARY) != 0) return;

        NotificationFilterStore.recordSeen(this, pkg);
        if (!NotificationFilterStore.isAllowed(this, pkg)) return;

        // Check Roadstr / navigation turn-by-turn guidance first (these are ongoing).
        if (pkg.contains("roadstr") || pkg.contains("maps")) {
            RoadstrParser.NavInstruction nav = pkg.contains("roadstr") && sbn.isOngoing()
                    ? RoadstrParser.parseGuidance(title, body) : RoadstrParser.parse(title, body);
            if (nav != null) {
                if (client.sendFrame(nav.toFrame(client.nextSeq()))) navigationKeys.add(sbn.getKey());
                return;
            }
        }
        // Passive RUNSTR compatibility: mirror live workout metrics from RUNSTR's ongoing
        // or status notification into WorkoutTelemetryLink even without a RUNSTR provider.
        if (RunstrWorkoutParser.isRunstrPackage(pkg)) {
            Protocol.WorkoutStats runstrStats = RunstrWorkoutParser.parseNotification(title, body);
            if (runstrStats != null) {
                lastRunstrNotifKey = sbn.getKey();
                CompanionForegroundService.notifyRunstrWorkoutStats(runstrStats);
            }
        }
        if (call && !ringing) return; // a call in progress, or dialling out
        // A saved contact's name instead of the number, for calls and missed calls.
        if (call || Notification.CATEGORY_MISSED_CALL.equals(n.category)) {
            title = ContactNames.forCall(this, title, extras);
        }
        Sent before = sentToWatch.get(sbn.getKey());
        // The dialer re-posts a ringing call: ring the watch once. A name or a
        // button that only comes with a later post updates the call silently.
        boolean sameCall = ringing && ringingCalls.posted(sbn.getKey(), true) != RingingCalls.Change.RING;
        if (sameCall && (before == null || before.title.equals(title)
                && before.actions.size() >= Math.min(4, n.actions == null ? 0 : n.actions.length))) return;
        // Media players, downloads and foreground services re-post on every update and
        // would flood the watch. Incoming calls stay: their Answer/Decline work from the watch.
        if (sbn.isOngoing() && !ringing) return;

        boolean quiet = sameCall
                || before != null && !ringing && (n.flags & Notification.FLAG_ONLY_ALERT_ONCE) != 0
                && newestMessage(extras) <= before.newestMessage;

        long id = notificationIds.computeIfAbsent(sbn.getKey(),
                ignored -> Integer.toUnsignedLong(nextId.getAndIncrement()));
        List<String> labels = new ArrayList<>();
        Notification.Action[] kept = null;
        int replyMask = 0;
        if (n.actions != null && n.actions.length > 0) {
            List<Notification.Action> usable = new ArrayList<>();
            for (Notification.Action action : n.actions) {
                if (usable.size() == 4) break;
                if (action == null || action.actionIntent == null) continue;
                RemoteInput[] inputs = action.getRemoteInputs();
                if (inputs != null && inputs.length > 0) {
                    // "Reply": the watch answers it with a ready-made reply.
                    boolean freeForm = false;
                    for (RemoteInput in : inputs) freeForm |= in.getAllowFreeFormInput();
                    if (!freeForm || call) continue;
                    replyMask |= 1 << usable.size();
                }
                labels.add(action.title == null ? "Action" : action.title.toString());
                usable.add(action);
            }
            if (!usable.isEmpty()) kept = usable.toArray(new Notification.Action[0]);
        }

        long now = SystemClock.elapsedRealtime();
        if (quiet && !sameCall && labels.equals(before.actions)) {
            // Numbers ticking over: the watch gets the latest every few seconds.
            long wait = before.at + QUIET_INTERVAL_MS - now;
            if (wait > 0) {
                refreshLater(sbn.getKey(), wait);
                return;
            }
        }

        String appName = appLabel(pkg);
        long tsSec = sbn.getPostTime() / 1000L;
        // Likes, comments and zaps from registered Nostr clients get their own
        // animation on the watch, deduplicated across multiple installed clients.
        NostrNotificationClassifier.Result nostr =
                NostrNotificationClassifier.classify(pkg, title, body, tsSec, sbn.getKey());
        if (nostr != null && !nostrDedup.admit(nostr.normalized)) {
            return;
        }
        Protocol.NotifyPost post = nostr == null
                ? Protocol.encodeNotifyPostParts(client.nextSeq(), id, tsSec, appName, title, body, labels,
                        ringing ? Protocol.NOTIFY_CAT_CALL : Protocol.NOTIFY_CAT_GENERIC, 0L, replyMask, quiet)
                : Protocol.encodeNotifyPostParts(client.nextSeq(), id, tsSec, nostr.client, title, body,
                        labels, nostr.category, nostr.amountSats, replyMask, quiet);
        boolean sent = client.sendFrame(post.frame);
        if (sent) {
            sentToWatch.put(sbn.getKey(), new Sent(now, labels, newestMessage(extras), title));
            // The rest of a long text follows in its own frames.
            for (byte[] more : Protocol.encodeNotifyMore(client::nextSeq, id, body, post.bodyBytes)) {
                if (!client.sendFrame(more)) break;
            }
        }
        if (sent && client == activeClient && kept != null) {
            actionIntents.put(id, kept);
            if ("dev.spellboundfit.kratos".equals(pkg) || RunstrWorkoutParser.isRunstrPackage(pkg)) {
                lastWorkoutNotifId = id;
            }
        } else {
            actionIntents.remove(id);
        }
    }

    @Override
    public void onNotificationRemoved(StatusBarNotification sbn) {
        BleWatchClient client = activeClient;
        if (sbn == null) return;
        if (client == null) {
            Long gone = notificationIds.remove(sbn.getKey());
            if (gone != null) {
                actionIntents.remove(gone);
                removedWhileAway.add(gone);
            }
            return;
        }
        // Clear guidance only for a notification that actually drove it (Roadstr or Maps).
        // The same key may also have been shown as a plain card while its text was not
        // parseable, so the dismissal below still runs.
        if (navigationKeys.remove(sbn.getKey())) {
            client.sendFrame(Protocol.encodeNavClear(client.nextSeq()));
        }
        if (sbn.getKey().equals(lastRunstrNotifKey)) {
            lastRunstrNotifKey = null;
            CompanionForegroundService.notifyRunstrWorkoutStats(null);
        }
        ringingCalls.removed(sbn.getKey());
        sentToWatch.remove(sbn.getKey());
        Long id = notificationIds.remove(sbn.getKey());
        if (id == null) return;
        actionIntents.remove(id);
        client.sendFrame(Protocol.encodeNotifyDismiss(client.nextSeq(), id));
    }
}
