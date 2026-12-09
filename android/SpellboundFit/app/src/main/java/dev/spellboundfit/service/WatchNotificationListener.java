package dev.spellboundfit.service;

import android.app.Notification;
import android.app.PendingIntent;
import android.os.Bundle;
import android.service.notification.NotificationListenerService;
import android.service.notification.StatusBarNotification;
import android.util.Log;
import dev.spellboundfit.ble.BleWatchClient;
import dev.spellboundfit.nostr.NostrEventModel;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.roadstr.RoadstrParser;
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
    private static final Map<Long, PendingIntent[]> actionIntents = new ConcurrentHashMap<>();
    private static final Map<String, Long> notificationIds = new ConcurrentHashMap<>();
    /** Keys of notifications currently shown on the watch as turn-by-turn guidance. */
    private static final Set<String> navigationKeys = ConcurrentHashMap.newKeySet();
    private static final NostrEventModel.Deduplicator nostrDedup = new NostrEventModel.Deduplicator(120L);
    private static final AtomicInteger nextId = new AtomicInteger(1);

    public static synchronized void attachClient(BleWatchClient client) {
        if (client == activeClient) return;
        actionIntents.clear();
        notificationIds.clear();
        navigationKeys.clear();
        nostrDedup.clear();
        activeClient = client;
    }

    public static boolean executeWatchAction(Protocol.NotifyActionEvent event) {
        PendingIntent[] intents = actionIntents.get(event.notifId);
        if (intents == null || event.actionIndex < 0 || event.actionIndex >= intents.length
                || intents[event.actionIndex] == null) {
            return false;
        }
        try {
            intents[event.actionIndex].send();
            return true;
        } catch (PendingIntent.CanceledException e) {
            return false;
        }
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
        CharSequence textCs = extras.getCharSequence(Notification.EXTRA_TEXT);
        String title = titleCs == null ? "" : titleCs.toString();
        String body = textCs == null ? "" : textCs.toString();
        String pkg = sbn.getPackageName() == null ? "app" : sbn.getPackageName();
        if (pkg.equals(getPackageName())) return;
        // A group summary repeats its children, which are forwarded on their own.
        if ((n.flags & Notification.FLAG_GROUP_SUMMARY) != 0) return;

        NotificationFilterStore.recordSeen(this, pkg);
        if (!NotificationFilterStore.isAllowed(this, pkg)) return;

        // Check Roadstr / navigation turn-by-turn guidance first (these are ongoing).
        if (pkg.contains("roadstr") || pkg.contains("maps")) {
            RoadstrParser.NavInstruction nav = RoadstrParser.parse(title, body);
            if (nav != null) {
                if (client.sendFrame(nav.toFrame(client.nextSeq()))) navigationKeys.add(sbn.getKey());
                return;
            }
        }
        // Media players, downloads and foreground services re-post on every update and
        // would flood the watch. Incoming calls stay: their Answer/Decline work from the watch.
        if (sbn.isOngoing() && !Notification.CATEGORY_CALL.equals(n.category)) return;

        long id = notificationIds.computeIfAbsent(sbn.getKey(),
                ignored -> Integer.toUnsignedLong(nextId.getAndIncrement()));
        List<String> labels = new ArrayList<>();
        PendingIntent[] intents = null;
        if (n.actions != null && n.actions.length > 0) {
            List<PendingIntent> usable = new ArrayList<>();
            for (Notification.Action action : n.actions) {
                if (usable.size() == 4) break;
                // "Reply" needs typed text, which the watch cannot provide: firing it
                // without RemoteInput results would send an empty or broken reply.
                if (action == null || action.actionIntent == null
                        || (action.getRemoteInputs() != null && action.getRemoteInputs().length > 0)) {
                    continue;
                }
                labels.add(action.title == null ? "Action" : action.title.toString());
                usable.add(action.actionIntent);
            }
            if (!usable.isEmpty()) intents = usable.toArray(new PendingIntent[0]);
        }

        String appName = pkg.contains(".") ? pkg.substring(pkg.lastIndexOf('.') + 1) : pkg;
        long tsSec = sbn.getPostTime() / 1000L;
        // Likes, comments and zaps from registered Nostr clients get their own
        // animation on the watch, deduplicated across multiple installed clients.
        NostrNotificationClassifier.Result nostr =
                NostrNotificationClassifier.classify(pkg, title, body, tsSec, sbn.getKey());
        if (nostr != null && !nostrDedup.admit(nostr.normalized)) {
            return;
        }
        byte[] frame = nostr == null
                ? Protocol.encodeNotifyPost(client.nextSeq(), id, tsSec, appName, title, body, labels)
                : Protocol.encodeNotifyPost(client.nextSeq(), id, tsSec, nostr.client, title, body,
                        labels, nostr.category, nostr.amountSats);
        if (client.sendFrame(frame) && client == activeClient && intents != null) {
            actionIntents.put(id, intents);
        } else {
            actionIntents.remove(id);
        }
    }

    @Override
    public void onNotificationRemoved(StatusBarNotification sbn) {
        BleWatchClient client = activeClient;
        if (client == null || sbn == null) return;
        // Clear guidance only for a notification that actually drove it (Roadstr or Maps).
        // The same key may also have been shown as a plain card while its text was not
        // parseable, so the dismissal below still runs.
        if (navigationKeys.remove(sbn.getKey())) {
            client.sendFrame(Protocol.encodeNavClear(client.nextSeq()));
        }
        Long id = notificationIds.remove(sbn.getKey());
        if (id == null) return;
        actionIntents.remove(id);
        client.sendFrame(Protocol.encodeNotifyDismiss(client.nextSeq(), id));
    }
}
