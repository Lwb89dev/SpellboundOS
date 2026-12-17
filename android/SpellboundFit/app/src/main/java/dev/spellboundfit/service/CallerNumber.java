package dev.spellboundfit.service;

/** Tells a phone number from a name in the title of a call notification. */
public final class CallerNumber {
    private CallerNumber() {}

    /** Digits with the usual separators and nothing else, at least three digits. */
    public static boolean looksLikeNumber(String text) {
        int digits = 0;
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            if (Character.isDigit(c)) {
                digits++;
            } else if (!isSeparator(c)) {
                return false;
            }
        }
        return digits >= 3;
    }

    /** The number alone: its digits, with a leading plus if it had one. */
    public static String clean(String text) {
        StringBuilder out = new StringBuilder();
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            if (Character.isDigit(c)) out.append(Character.digit(c, 10));
            else if ((c == '+' || c == '*' || c == '#') && (out.length() == 0 || c != '+')) out.append(c);
        }
        return out.toString();
    }

    private static boolean isSeparator(char c) {
        // Dialers wrap the number in marks that keep it left to right.
        return Character.isWhitespace(c) || Character.isSpaceChar(c) || Character.getType(c) == Character.FORMAT
                || "+-()./*#".indexOf(c) >= 0 || c == '\u2010' || c == '\u2011' || c == '\u2013';
    }
}
