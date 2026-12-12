package dev.spellboundfit.ble;

import java.util.Collection;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Decides when to stop trusting the saved Bluetooth address and look for the
 * watch by the service it advertises. A watch draws its own address once and
 * keeps it, but a new image, a wiped userdata or a rotation changes it, and
 * the saved address then points at nothing.
 *
 * Nothing found this way is trusted: the watch has to complete the encrypted
 * handshake with the pairing key before the new address is saved.
 */
public final class WatchLocator {
    /** Failed connections to the saved address before the phone looks around. */
    public static final int DIRECT_TRIES = 2;
    /** Other advertising watches tried in one search before giving up. */
    public static final int MAX_CANDIDATES = 3;
    /** How long one search listens, in milliseconds. */
    public static final long SEARCH_MS = 12000L;

    private static final Pattern ADDRESS = Pattern.compile("[0-9A-F]{2}(:[0-9A-F]{2}){5}");

    private WatchLocator() {}

    public static boolean shouldSearch(int consecutiveFailures) {
        return consecutiveFailures >= DIRECT_TRIES;
    }

    /** Upper-case colon form, or null when text is not a Bluetooth address. */
    public static String normalize(String text) {
        if (text == null) return null;
        String upper = text.trim().toUpperCase(Locale.ROOT);
        return ADDRESS.matcher(upper).matches() ? upper : null;
    }

    /**
     * The next advertising address worth a connection attempt: one not tried in
     * this search, in the order they were heard. The saved address wins when it
     * is among them (the watch is simply back in range).
     */
    public static String nextCandidate(String saved, Collection<String> advertised, Set<String> tried) {
        String savedNorm = normalize(saved);
        String first = null;
        for (String raw : advertised) {
            String address = normalize(raw);
            if (address == null || tried.contains(address)) continue;
            if (address.equals(savedNorm)) return address;
            if (first == null && tried.size() < MAX_CANDIDATES) first = address;
        }
        return first;
    }
}
