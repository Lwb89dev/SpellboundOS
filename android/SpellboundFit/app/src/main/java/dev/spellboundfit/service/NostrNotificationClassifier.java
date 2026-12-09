package dev.spellboundfit.service;

import dev.spellboundfit.nostr.NostrClientRegistry;
import dev.spellboundfit.nostr.NostrEventModel;

/**
 * Compatibility facade over the client-agnostic {@link NostrClientRegistry}.
 *
 * <p>Classifies incoming Android notifications from any registered Nostr client
 * (Mialuna, Outkast, Amethyst, Primal, Firewisp/T-BONE, Pokey, or generic Nostr apps)
 * into normalized watch categories and satoshi/millisatoshi amounts without ever marking
 * parsed notification text as cryptographically verified.
 */
public final class NostrNotificationClassifier {
    private NostrNotificationClassifier() {
    }

    /** Outcome of a successful classification. */
    public static final class Result {
        /** Client label shown on the watch (e.g. "Mialuna", "Outkast", "Amethyst", "Primal", "Nostr"). */
        public final String client;
        public final int category;
        /** Zap amount in whole satoshis; 0 when unknown or not a zap. */
        public final long amountSats;
        /** Full normalized event with millisatoshi precision and explicit verification status. */
        public final NostrEventModel.NormalizedEvent normalized;

        Result(String client, int category, long amountSats, NostrEventModel.NormalizedEvent normalized) {
            this.client = client;
            this.category = category;
            this.amountSats = amountSats;
            this.normalized = normalized;
        }
    }

    /** Which client posted this, from its package id; null if it is not a Nostr client. */
    static String clientOf(String pkg) {
        NostrClientRegistry.ClientAdapter adapter = NostrClientRegistry.defaultRegistry().adapterFor(pkg);
        return adapter == null ? null : adapter.displayName();
    }

    /** Returns null when the notification is not a recognisable like, comment or zap. */
    public static Result classify(String pkg, String title, String body) {
        return classify(pkg, title, body, 0L, "");
    }

    /** Classifies a notification with timestamp and notification key into a normalized event. */
    public static Result classify(String pkg, String title, String body, long timestampSec, String notificationId) {
        NostrEventModel.NormalizedEvent ev = NostrClientRegistry.defaultRegistry()
                .classifyNotification(pkg, title, body, timestampSec, notificationId);
        if (ev == null || !ev.interactionType.triggersWatchAnimation()) {
            return null;
        }
        return new Result(ev.sourceClient, ev.interactionType.toProtocolCategory(), ev.amountSats(), ev);
    }

    /** Whole satoshis from text such as "21,000 sats", "2.1k sats" or "1 000 sats"; 0 if absent. */
    public static long amountSats(String text) {
        return NostrClientRegistry.parseAmountSats(text);
    }
}
