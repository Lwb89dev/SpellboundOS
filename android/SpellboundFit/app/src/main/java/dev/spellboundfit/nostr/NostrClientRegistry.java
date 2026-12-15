package dev.spellboundfit.nostr;

import dev.spellboundfit.nostr.NostrEventModel.InteractionType;
import dev.spellboundfit.nostr.NostrEventModel.NormalizedEvent;
import dev.spellboundfit.nostr.NostrEventModel.VerificationStatus;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Client-agnostic Nostr adapter registry supporting Levels 1-3 interoperability:
 *
 * <ul>
 *   <li>Level 1: generic Android notification mirroring (unmatched apps stay generic).
 *   <li>Level 2: pluggable client-aware classifiers (OUTKAST, Mialuna, Amethyst, Primal,
 *       Firewisp/T-BONE, Pokey/generic Nostr clients) tagged {@code PARSED_NOTIFICATION}.
 *   <li>Level 3: structured cooperating-client reports tagged {@code TRUSTED_CLIENT_REPORT}
 *       (never promoted to {@code VERIFIED_PROTOCOL_EVENT} without cryptographic NIP-01/57 proof).
 * </ul>
 *
 * <p>Pure Java with no Android dependencies.
 */
public final class NostrClientRegistry {
    /** Pluggable Level-2 client adapter contract. */
    public interface ClientAdapter {
        String id();
        String displayName();
        boolean matchesPackage(String pkg);
        NormalizedEvent classify(String pkg, String title, String body, long timestampSec, String notificationId);
    }

    private static final String[] COMMENT_PREFIX = {
        "commented", "replied", "mentioned you", "mentioned your", "replied privately",
        "ha commentato", "ha risposto", "ti ha menzionato",
        "comentó", "respondió", "te mencionó",
        "a commenté", "a répondu", "t'a mentionné",
        "hat kommentiert", "hat geantwortet", "hat dich erwähnt",
        "comentou", "respondeu", "mencionou",
    };

    private static final String[] LIKE_PREFIX = {
        "reacted", "liked", "boosted", "reposted",
        "ha reagito", "ha messo mi piace",
        "reaccionó", "le gustó",
        "a réagi", "a aimé",
        "hat auf", "gefällt",
        "reagiu", "curtiu",
    };

    private static final String[] ZAP_PREFIX = {
        "zapped", "sent you", "ti ha inviato", "te envió", "t'a envoyé",
        "hat dir", "enviou-te", "enviou te", "new zap", "nuovo zap",
    };

    // Group 2 is a millisat unit ("21000 msats"), group 3 a k / M multiplier ("2.1k sats").
    private static final Pattern AMOUNT = Pattern.compile(
            "(\\d[\\d.,'\\u00a0\\u202f]*(?: \\d{3})*)\\s*"
                    + "(?:(msats?|millisats?)|([km])?\\s*(?:sats?|satoshis?))\\b");
    private static final Pattern GROUPED = Pattern.compile("\\d{1,3}(?:[.,' \\u00a0\\u202f]\\d{3})+");
    private static final Pattern ZAP_WORD = Pattern.compile("\\bzaps?\\b");
    private static final Pattern HEX64 = Pattern.compile("^[0-9a-f]{64}$");

    private static final NostrClientRegistry DEFAULT = createDefault();

    private final List<ClientAdapter> adapters = new ArrayList<>();

    public static NostrClientRegistry defaultRegistry() {
        return DEFAULT;
    }

    public static NostrClientRegistry createDefault() {
        NostrClientRegistry reg = new NostrClientRegistry();
        reg.register(new PackageRuleAdapter("mialuna", "Mialuna",
                p -> p.startsWith("app.mialuna.") || p.contains("mialuna")));
        reg.register(new PackageRuleAdapter("outkast", "Outkast",
                p -> p.contains("librenostr") || p.contains("outkast")));
        reg.register(new PackageRuleAdapter("amethyst", "Amethyst",
                p -> p.contains("amethyst")));
        reg.register(new PackageRuleAdapter("primal", "Primal",
                p -> p.startsWith("net.primal.") || p.contains(".primal")));
        reg.register(new PackageRuleAdapter("firewisp", "Firewisp",
                p -> p.contains("firewisp") || p.contains("tbone") || p.contains("t_bone")));
        // Kratos writes its Nostr alerts like the others; its workout cards start
        // with numbers and match nothing below, so they stay ordinary.
        reg.register(new PackageRuleAdapter("kratos", "Kratos",
                p -> p.equals("dev.spellboundfit.kratos"), true));
        reg.register(new PackageRuleAdapter("nostr", "Nostr",
                p -> p.contains("nostr") || p.contains("pokey") || p.contains("damus")
                        || p.contains("notedeck") || p.contains("nostur") || p.contains("coracle")));
        return reg;
    }

    public synchronized void register(ClientAdapter adapter) {
        if (adapter == null) return;
        // Insert custom adapters ahead of the catch-all generic "nostr" adapter.
        int insertAt = adapters.size();
        for (int i = 0; i < adapters.size(); i++) {
            if ("nostr".equals(adapters.get(i).id())) {
                insertAt = i;
                break;
            }
        }
        adapters.add(insertAt, adapter);
    }

    public synchronized List<ClientAdapter> adapters() {
        return Collections.unmodifiableList(new ArrayList<>(adapters));
    }

    /** Resolves which registered adapter owns {@code pkg}, or null if not a Nostr client. */
    public synchronized ClientAdapter adapterFor(String pkg) {
        if (pkg == null || pkg.isEmpty()) return null;
        String lower = pkg.toLowerCase(Locale.ROOT);
        for (ClientAdapter adapter : adapters) {
            if (adapter.matchesPackage(lower)) {
                return adapter;
            }
        }
        return null;
    }

    /** Level 2: classifies an Android notification into a normalized PARSED_NOTIFICATION event. */
    public NormalizedEvent classifyNotification(
            String pkg, String title, String body, long timestampSec, String notificationId) {
        ClientAdapter adapter = adapterFor(pkg);
        if (adapter == null) return null;
        return adapter.classify(pkg, title, body, timestampSec, notificationId);
    }

    /**
     * Level 3: builds a normalized TRUSTED_CLIENT_REPORT event from a cooperating Nostr app's
     * structured IPC payload. Untrusted strings are sanitized and hex IDs are validated.
     */
    public NormalizedEvent fromClientReport(
            String sourcePackage,
            String sourceClient,
            String eventId,
            String accountPubkey,
            String actorPubkey,
            String actorDisplayName,
            int eventKind,
            InteractionType type,
            String targetEventId,
            long timestampSec,
            String message,
            long amountMsat) {
        if (type == null || type == InteractionType.UNKNOWN) return null;
        ClientAdapter known = adapterFor(sourcePackage);
        String clientLabel = (sourceClient != null && !sourceClient.trim().isEmpty())
                ? sourceClient.trim()
                : (known != null ? known.displayName() : "Nostr");
        long safeMsat = Math.max(0L, amountMsat);
        return new NormalizedEvent(
                validHex64(eventId),
                clientLabel,
                sourcePackage == null ? "" : sourcePackage,
                validHex64(accountPubkey),
                validHex64(actorPubkey),
                actorDisplayName == null ? "" : actorDisplayName.trim(),
                eventKind,
                type,
                validHex64(targetEventId),
                timestampSec,
                message == null ? "" : message.trim(),
                safeMsat,
                VerificationStatus.TRUSTED_CLIENT_REPORT,
                "");
    }

    /** Parses millisatoshis from localized notification text ("21,000 sats", "2.1k sats", "21000 msats"). */
    public static long parseAmountMsat(String text) {
        Matcher m = AMOUNT.matcher(NostrEventModel.normalizeText(text));
        if (!m.find()) return 0L;
        if (m.group(2) != null) {
            // Explicit millisats unit.
            return parseUnits(m.group(1), null, Long.MAX_VALUE / 2L);
        }
        long sats = parseUnits(m.group(1), m.group(3), 0xFFFFFFFFL);
        return sats * 1000L;
    }

    /** Whole satoshis from localized notification text; 0 if absent. */
    public static long parseAmountSats(String text) {
        return Math.min(parseAmountMsat(text) / 1000L, 0xFFFFFFFFL);
    }

    private static long parseUnits(String number, String suffix, long maxCap) {
        String n = number.replaceAll("[.,' \\u00a0\\u202f]+$", "");
        if (n.isEmpty()) return 0L;
        if (suffix != null && !suffix.isEmpty()) {
            double v;
            try {
                v = Double.parseDouble(n.replace(',', '.'));
            } catch (NumberFormatException e) {
                return 0L;
            }
            if (!Double.isFinite(v) || v < 0) return 0L;
            double scale = suffix.charAt(0) == 'm' ? 1_000_000d : 1_000d;
            return clamp(Math.round(v * scale), maxCap);
        }
        String digits;
        if (GROUPED.matcher(n).matches()) {
            digits = n.replaceAll("[.,' \\u00a0\\u202f]", "");
        } else {
            int cut = firstSeparator(n);
            digits = cut < 0 ? n : n.substring(0, cut);
        }
        if (digits.isEmpty()) return 0L;
        if (digits.length() > 15) return maxCap;
        try {
            return clamp(Long.parseLong(digits), maxCap);
        } catch (NumberFormatException e) {
            return maxCap;
        }
    }

    private static int firstSeparator(String s) {
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '.' || c == ',' || c == '\'' || c == ' ' || c == '\u00a0' || c == '\u202f') return i;
        }
        return -1;
    }

    private static long clamp(long v, long maxCap) {
        return Math.min(Math.max(v, 0L), maxCap);
    }

    private static boolean startsWithAny(String text, String[] prefixes) {
        for (String p : prefixes) {
            if (text.startsWith(p)) return true;
        }
        return false;
    }

    private static String validHex64(String s) {
        if (s == null) return "";
        String lower = s.trim().toLowerCase(Locale.ROOT);
        return HEX64.matcher(lower).matches() ? lower : "";
    }

    @FunctionalInterface
    private interface PackageMatcher {
        boolean matches(String lowerPkg);
    }

    private static final class PackageRuleAdapter implements ClientAdapter {
        private final String id;
        private final String displayName;
        private final PackageMatcher matcher;
        /** Only the exact phrases count: the app also posts notifications that are not Nostr's. */
        private final boolean strict;

        PackageRuleAdapter(String id, String displayName, PackageMatcher matcher) {
            this(id, displayName, matcher, false);
        }

        PackageRuleAdapter(String id, String displayName, PackageMatcher matcher, boolean strict) {
            this.strict = strict;
            this.id = id;
            this.displayName = displayName;
            this.matcher = matcher;
        }

        @Override
        public String id() {
            return id;
        }

        @Override
        public String displayName() {
            return displayName;
        }

        @Override
        public boolean matchesPackage(String pkg) {
            return pkg != null && matcher.matches(pkg.toLowerCase(Locale.ROOT));
        }

        @Override
        public NormalizedEvent classify(
                String pkg, String title, String body, long timestampSec, String notificationId) {
            String text = NostrEventModel.normalizeText(body);
            if (text.isEmpty()) text = NostrEventModel.normalizeText(title);
            if (text.isEmpty()) return null;

            String actor = title == null ? "" : title.trim();
            String msg = body == null ? "" : body.trim();
            // Amethyst / Primal sometimes format title as "Zap from alice" or "alice zapped you".
            String titleNorm = NostrEventModel.normalizeText(title);

            if (startsWithAny(text, COMMENT_PREFIX)) {
                InteractionType type = text.contains("mention") || text.contains("menzion")
                        ? InteractionType.MENTION
                        : InteractionType.COMMENT;
                return new NormalizedEvent("", displayName, pkg, "", "", actor, 1, type, "",
                        timestampSec, msg, 0L, VerificationStatus.PARSED_NOTIFICATION, notificationId);
            }
            if (startsWithAny(text, ZAP_PREFIX)) {
                long msat = parseAmountMsat(text);
                if (msat == 0L) msat = parseAmountMsat(titleNorm);
                if (msat > 0L || ZAP_WORD.matcher(text).find() || text.startsWith("zapped")
                        || ZAP_WORD.matcher(titleNorm).find()) {
                    return new NormalizedEvent("", displayName, pkg, "", "", actor, 9735,
                            InteractionType.ZAP, "", timestampSec, msg, msat,
                            VerificationStatus.PARSED_NOTIFICATION, notificationId);
                }
            }
            if (startsWithAny(text, LIKE_PREFIX)) {
                InteractionType type = (text.startsWith("reposted") || text.startsWith("boosted"))
                        ? InteractionType.REPOST
                        : InteractionType.LIKE;
                return new NormalizedEvent("", displayName, pkg, "", "", actor, 7, type, "",
                        timestampSec, msg, 0L, VerificationStatus.PARSED_NOTIFICATION, notificationId);
            }

            if (strict) return null;

            // Looser phrasing from third-party notifier apps / Primal / Amethyst.
            long msat = parseAmountMsat(text);
            if (msat == 0L) msat = parseAmountMsat(titleNorm);
            if (msat > 0L || ZAP_WORD.matcher(text).find() || ZAP_WORD.matcher(titleNorm).find()) {
                return new NormalizedEvent("", displayName, pkg, "", "", actor, 9735,
                        InteractionType.ZAP, "", timestampSec, msg, msat,
                        VerificationStatus.PARSED_NOTIFICATION, notificationId);
            }
            if (text.contains("reacted") || text.contains("liked your") || text.contains("liked a")
                    || titleNorm.contains("reaction") || titleNorm.contains("liked")) {
                return new NormalizedEvent("", displayName, pkg, "", "", actor, 7,
                        InteractionType.LIKE, "", timestampSec, msg, 0L,
                        VerificationStatus.PARSED_NOTIFICATION, notificationId);
            }
            if (text.contains("replied") || text.contains("commented") || text.contains("mentioned you")
                    || titleNorm.contains("reply") || titleNorm.contains("mention")) {
                InteractionType type = (text.contains("mention") || titleNorm.contains("mention"))
                        ? InteractionType.MENTION
                        : InteractionType.REPLY;
                return new NormalizedEvent("", displayName, pkg, "", "", actor, 1, type, "",
                        timestampSec, msg, 0L, VerificationStatus.PARSED_NOTIFICATION, notificationId);
            }
            return null;
        }
    }
}
