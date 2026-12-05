package dev.spellboundfit.service;

import dev.spellboundfit.protocol.Protocol;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Recognises like / comment / zap notifications posted by Nostr clients so the watch can
 * play the matching animation, and pulls the zap amount out of the text.
 *
 * <p>Pure Java with no Android dependency, so the JVM self-test covers it. Matching is
 * anchored on how the clients actually word their notifications:
 * Mialuna ({@code app.mialuna.social}) localises "reacted to your moment", "commented: …",
 * "sent you N sats" in many languages; Outkast ({@code com.librenostr.android}) shows
 * "liked your note", "replied to your note", "zapped your note for a total of N sats".
 * Outkast posts no system notifications itself, so its text normally arrives through a
 * companion notifier app; classification is therefore by phrase, and the package only
 * decides whether the app is a Nostr client at all. Anything that is not clearly a
 * reaction (private messages, new followers, other apps) stays a generic notification.
 */
public final class NostrNotificationClassifier {
    private NostrNotificationClassifier() {
    }

    /** Outcome of a successful classification. */
    public static final class Result {
        /** Client label shown on the watch: "Mialuna", "Outkast" or "Nostr". */
        public final String client;
        public final int category;
        /** Zap amount in whole satoshis; 0 when unknown or not a zap. */
        public final long amountSats;

        Result(String client, int category, long amountSats) {
            this.client = client;
            this.category = category;
            this.amountSats = amountSats;
        }
    }

    // A comment's text is arbitrary user content, so replies are matched by prefix first.
    private static final String[] COMMENT = {
        "commented", "replied", "mentioned you", "mentioned your", "replied privately",
        "ha commentato", "ha risposto", "ti ha menzionato",
        "comentó", "respondió", "te mencionó",
        "a commenté", "a répondu", "t'a mentionné",
        "hat kommentiert", "hat geantwortet", "hat dich erwähnt",
        "comentou", "respondeu", "mencionou",
    };

    private static final String[] LIKE = {
        "reacted", "liked",
        "ha reagito", "ha messo mi piace",
        "reaccionó", "le gustó",
        "a réagi", "a aimé",
        "hat auf", "gefällt",
        "reagiu", "curtiu",
    };

    private static final String[] ZAP = {
        "zapped", "sent you", "ti ha inviato", "te envió", "t'a envoyé",
        "hat dir", "enviou-te", "enviou te",
    };

    // Group 2 is a millisat unit ("21000 msats"), group 3 a k / M multiplier ("2.1k sats").
    private static final Pattern AMOUNT = Pattern.compile(
            "(\\d[\\d.,'\\u00a0\\u202f]*(?: \\d{3})*)\\s*"
                    + "(?:(msats?|millisats?)|([km])?\\s*(?:sats?|satoshis?))\\b");
    private static final Pattern GROUPED = Pattern.compile("\\d{1,3}(?:[.,' \\u00a0\\u202f]\\d{3})+");
    private static final Pattern ZAP_WORD = Pattern.compile("\\bzaps?\\b");

    /** Which client posted this, from its package id; null if it is not a Nostr client. */
    static String clientOf(String pkg) {
        if (pkg == null) return null;
        String p = pkg.toLowerCase(Locale.ROOT);
        if (p.startsWith("app.mialuna.") || p.contains("mialuna")) return "Mialuna";
        if (p.contains("librenostr") || p.contains("outkast")) return "Outkast";
        if (p.contains("nostr") || p.contains("amethyst") || p.contains("pokey")
                || p.contains("damus") || p.contains("primal")) {
            return "Nostr";
        }
        return null;
    }

    /** Returns null when the notification is not a recognisable like, comment or zap. */
    public static Result classify(String pkg, String title, String body) {
        String client = clientOf(pkg);
        if (client == null) return null;
        String text = normalize(body);
        if (text.isEmpty()) text = normalize(title);
        if (text.isEmpty()) return null;

        if (startsWithAny(text, COMMENT)) {
            return new Result(client, Protocol.NOTIFY_CAT_COMMENT, 0L);
        }
        if (startsWithAny(text, ZAP)) {
            long sats = amountSats(text);
            // "sent you a private message" shares the opening words but is not a zap.
            if (sats > 0 || ZAP_WORD.matcher(text).find() || text.startsWith("zapped")) {
                return new Result(client, Protocol.NOTIFY_CAT_ZAP, sats);
            }
        }
        if (startsWithAny(text, LIKE)) {
            return new Result(client, Protocol.NOTIFY_CAT_LIKE, 0L);
        }
        // Looser wording from third-party notifier apps.
        long sats = amountSats(text);
        if (sats > 0 || ZAP_WORD.matcher(text).find()) {
            return new Result(client, Protocol.NOTIFY_CAT_ZAP, sats);
        }
        if (text.contains("reacted") || text.contains("liked your")) {
            return new Result(client, Protocol.NOTIFY_CAT_LIKE, 0L);
        }
        if (text.contains("replied") || text.contains("commented") || text.contains("mentioned you")) {
            return new Result(client, Protocol.NOTIFY_CAT_COMMENT, 0L);
        }
        return null;
    }

    /** Whole satoshis from text such as "21,000 sats", "2.1k sats" or "1 000 sats"; 0 if absent. */
    public static long amountSats(String text) {
        Matcher m = AMOUNT.matcher(normalize(text));
        if (!m.find()) return 0L;
        if (m.group(2) != null) return parseSats(m.group(1), null) / 1000L;
        return parseSats(m.group(1), m.group(3));
    }

    static long parseSats(String number, String suffix) {
        String n = number.replaceAll("[.,' \\u00a0\\u202f]+$", "");
        if (n.isEmpty()) return 0L;
        if (suffix != null && !suffix.isEmpty()) {
            // "2.1k" / "1,5M": the separator is a decimal point.
            double v;
            try {
                v = Double.parseDouble(n.replace(',', '.'));
            } catch (NumberFormatException e) {
                return 0L;
            }
            double scale = suffix.charAt(0) == 'm' ? 1_000_000d : 1_000d;
            return clamp(Math.round(v * scale));
        }
        String digits;
        if (GROUPED.matcher(n).matches()) {
            digits = n.replaceAll("[.,' \\u00a0\\u202f]", "");
        } else {
            int cut = firstSeparator(n);
            digits = cut < 0 ? n : n.substring(0, cut);
        }
        if (digits.isEmpty()) return 0L;
        if (digits.length() > 10) return 0xFFFFFFFFL;
        return clamp(Long.parseLong(digits));
    }

    private static int firstSeparator(String s) {
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '.' || c == ',' || c == '\'' || c == ' ' || c == ' ' || c == ' ') return i;
        }
        return -1;
    }

    private static long clamp(long v) {
        return Math.min(Math.max(v, 0L), 0xFFFFFFFFL);
    }

    private static boolean startsWithAny(String text, String[] prefixes) {
        for (String p : prefixes) {
            if (text.startsWith(p)) return true;
        }
        return false;
    }

    private static String normalize(String s) {
        if (s == null) return "";
        return s.toLowerCase(Locale.ROOT)
                .replace('’', '\'')
                .replaceAll("\\s+", " ")
                .trim();
    }
}
