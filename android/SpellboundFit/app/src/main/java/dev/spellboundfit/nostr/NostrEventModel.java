package dev.spellboundfit.nostr;

import dev.spellboundfit.protocol.Protocol;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;

/**
 * Normalized, client-agnostic Nostr interaction model and cross-client deduplicator.
 *
 * <p>Uses integer millisatoshis internally and tracks cryptographic verification status
 * explicitly so a parsed notification string is never misrepresented as a verified payment.
 * Pure Java with no Android dependencies so JVM self-tests cover it directly.
 */
public final class NostrEventModel {
    private NostrEventModel() {
    }

    public enum InteractionType {
        LIKE(Protocol.NOTIFY_CAT_LIKE),
        REACTION(Protocol.NOTIFY_CAT_LIKE),
        REPLY(Protocol.NOTIFY_CAT_COMMENT),
        COMMENT(Protocol.NOTIFY_CAT_COMMENT),
        MENTION(Protocol.NOTIFY_CAT_COMMENT),
        REPOST(Protocol.NOTIFY_CAT_LIKE),
        FOLLOW(Protocol.NOTIFY_CAT_GENERIC),
        ZAP(Protocol.NOTIFY_CAT_ZAP),
        DM(Protocol.NOTIFY_CAT_GENERIC),
        UNKNOWN(Protocol.NOTIFY_CAT_GENERIC);

        private final int protocolCategory;

        InteractionType(int protocolCategory) {
            this.protocolCategory = protocolCategory;
        }

        public int toProtocolCategory() {
            return protocolCategory;
        }

        public boolean triggersWatchAnimation() {
            return protocolCategory != Protocol.NOTIFY_CAT_GENERIC;
        }
    }

    public enum VerificationStatus {
        VERIFIED_PROTOCOL_EVENT("verified_protocol"),
        TRUSTED_CLIENT_REPORT("trusted_client"),
        PARSED_NOTIFICATION("parsed_notification"),
        UNKNOWN("unknown");

        public final String wireName;

        VerificationStatus(String wireName) {
            this.wireName = wireName;
        }
    }

    /** Normalized Nostr event schema shared across Level 1/2/3 adapters. */
    public static final class NormalizedEvent {
        public final String eventId;
        public final String sourceClient;
        public final String sourcePackage;
        public final String accountPubkey;
        public final String actorPubkey;
        public final String actorDisplayName;
        public final int eventKind;
        public final InteractionType interactionType;
        public final String targetEventId;
        public final long timestampSec;
        public final String message;
        public final long amountMsat;
        public final VerificationStatus verificationStatus;
        public final String notificationId;

        public NormalizedEvent(
                String eventId,
                String sourceClient,
                String sourcePackage,
                String accountPubkey,
                String actorPubkey,
                String actorDisplayName,
                int eventKind,
                InteractionType interactionType,
                String targetEventId,
                long timestampSec,
                String message,
                long amountMsat,
                VerificationStatus verificationStatus,
                String notificationId) {
            this.eventId = nonNull(eventId);
            this.sourceClient = nonNull(sourceClient);
            this.sourcePackage = nonNull(sourcePackage);
            this.accountPubkey = nonNull(accountPubkey);
            this.actorPubkey = nonNull(actorPubkey);
            this.actorDisplayName = nonNull(actorDisplayName);
            this.eventKind = eventKind;
            this.interactionType = interactionType == null ? InteractionType.UNKNOWN : interactionType;
            this.targetEventId = nonNull(targetEventId);
            this.timestampSec = Math.max(0L, timestampSec);
            this.message = nonNull(message);
            this.amountMsat = Math.max(0L, amountMsat);
            this.verificationStatus = verificationStatus == null ? VerificationStatus.UNKNOWN : verificationStatus;
            this.notificationId = nonNull(notificationId);
        }

        /** Whole satoshis (floor), clamped to u32 wire range for PROTO_NOTIFY_POST. */
        public long amountSats() {
            long sats = amountMsat / 1000L;
            return Math.min(sats, 0xFFFFFFFFL);
        }

        public boolean isCryptographicallyVerified() {
            return verificationStatus == VerificationStatus.VERIFIED_PROTOCOL_EVENT;
        }

        /** Canonical semantic key for cross-client deduplication when eventId is absent. */
        public String semanticKey() {
            String actor = normalizeActor(!actorPubkey.isEmpty() ? actorPubkey : actorDisplayName);
            int cat = interactionType.toProtocolCategory();
            if (cat == Protocol.NOTIFY_CAT_ZAP) {
                return "zap|" + actor + "|" + amountMsat;
            }
            if (cat == Protocol.NOTIFY_CAT_LIKE) {
                return "like|" + actor;
            }
            if (cat == Protocol.NOTIFY_CAT_COMMENT) {
                String snippet = normalizeText(message);
                if (snippet.length() > 40) snippet = snippet.substring(0, 40);
                return "comment|" + actor + "|" + snippet;
            }
            return interactionType.name().toLowerCase(Locale.ROOT) + "|" + actor + "|" + notificationId;
        }
    }

    /**
     * Bounded, time-windowed cross-client deduplicator.
     *
     * <p>If the same zap/like/reply is observed via multiple Nostr clients (e.g. OUTKAST,
     * Amethyst, Primal) within {@code windowSec}, only the first observation is admitted
     * for animation/forwarding. Higher-trust verification updates the stored entry without
     * re-triggering the watch animation.
     */
    public static final class Deduplicator {
        private static final int MAX_ENTRIES = 256;
        private final long windowSec;
        private final Map<String, Entry> byEventId = new LinkedHashMap<>();
        private final Map<String, Entry> bySemantic = new LinkedHashMap<>();

        private static final class Entry {
            long seenAtSec;
            VerificationStatus bestStatus;

            Entry(long seenAtSec, VerificationStatus status) {
                this.seenAtSec = seenAtSec;
                this.bestStatus = status;
            }
        }

        public Deduplicator() {
            this(120L);
        }

        public Deduplicator(long windowSec) {
            this.windowSec = Math.max(1L, windowSec);
        }

        /**
         * Returns {@code true} if this event is new and should be forwarded/animated,
         * or {@code false} if it duplicates an already-seen event within the window.
         */
        public synchronized boolean admit(NormalizedEvent event) {
            if (event == null) return false;
            long now = event.timestampSec > 0 ? event.timestampSec : System.currentTimeMillis() / 1000L;
            pruneLocked(now);

            String idKey = event.eventId.trim().toLowerCase(Locale.ROOT);
            String semKey = event.semanticKey();

            Entry existing = null;
            if (!idKey.isEmpty()) {
                existing = byEventId.get(idKey);
            }
            if (existing == null && !semKey.isEmpty()) {
                existing = bySemantic.get(semKey);
            }

            if (existing != null && Math.abs(now - existing.seenAtSec) <= windowSec) {
                if (trustRank(event.verificationStatus) > trustRank(existing.bestStatus)) {
                    existing.bestStatus = event.verificationStatus;
                }
                if (!idKey.isEmpty()) {
                    byEventId.put(idKey, existing);
                }
                return false;
            }

            Entry fresh = new Entry(now, event.verificationStatus);
            if (!idKey.isEmpty()) {
                byEventId.put(idKey, fresh);
            }
            if (!semKey.isEmpty()) {
                bySemantic.put(semKey, fresh);
            }
            enforceBoundLocked(byEventId);
            enforceBoundLocked(bySemantic);
            return true;
        }

        public synchronized void clear() {
            byEventId.clear();
            bySemantic.clear();
        }

        private void pruneLocked(long nowSec) {
            pruneMap(byEventId, nowSec);
            pruneMap(bySemantic, nowSec);
        }

        private void pruneMap(Map<String, Entry> map, long nowSec) {
            Iterator<Map.Entry<String, Entry>> it = map.entrySet().iterator();
            while (it.hasNext()) {
                if (Math.abs(nowSec - it.next().getValue().seenAtSec) > windowSec) {
                    it.remove();
                }
            }
        }

        private static void enforceBoundLocked(Map<String, Entry> map) {
            while (map.size() > MAX_ENTRIES) {
                Iterator<String> it = map.keySet().iterator();
                if (!it.hasNext()) break;
                it.next();
                it.remove();
            }
        }

        private static int trustRank(VerificationStatus st) {
            if (st == null) return 0;
            switch (st) {
                case VERIFIED_PROTOCOL_EVENT:
                    return 3;
                case TRUSTED_CLIENT_REPORT:
                    return 2;
                case PARSED_NOTIFICATION:
                    return 1;
                default:
                    return 0;
            }
        }
    }

    static String normalizeActor(String s) {
        if (s == null) return "";
        String clean = s.trim().toLowerCase(Locale.ROOT);
        if (clean.startsWith("@")) clean = clean.substring(1);
        return clean.replaceAll("\\s+", " ");
    }

    static String normalizeText(String s) {
        if (s == null) return "";
        return s.toLowerCase(Locale.ROOT)
                .replace('\u2019', '\'')
                .replaceAll("\\s+", " ")
                .trim();
    }

    private static String nonNull(String s) {
        return s == null ? "" : s;
    }
}
