package dev.spellboundfit.service;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

/**
 * The phone calls ringing on the watch, by notification key. Dialers re-post a
 * ringing call many times, and once it is answered they reuse the same
 * notification for the call in progress, often without calling it a call.
 */
public final class RingingCalls {
    public enum Change {
        /** Not a call that rings or rang: handle it as any notification. */
        NONE,
        /** A new incoming call: ring the watch. */
        RING,
        /** Still ringing: the watch already knows. */
        RINGING,
        /** It was ringing and no longer is: take it off the watch. */
        STOP
    }

    private final Set<String> keys = new HashSet<>();

    public synchronized Change posted(String key, boolean ringing) {
        if (ringing) return keys.add(key) ? Change.RING : Change.RINGING;
        return keys.remove(key) ? Change.STOP : Change.NONE;
    }

    public synchronized void removed(String key) {
        keys.remove(key);
    }

    /** Keys ringing now. They are kept, so a late re-post of the same call does not ring again. */
    public synchronized List<String> ringing() {
        return new ArrayList<>(keys);
    }

    public synchronized void clear() {
        keys.clear();
    }
}
