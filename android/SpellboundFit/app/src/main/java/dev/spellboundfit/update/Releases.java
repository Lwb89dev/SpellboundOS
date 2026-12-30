package dev.spellboundfit.update;

import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** The names of the published versions, and which is newer. No Android here: the self-test runs it. */
public final class Releases {
    static final String REPOSITORY = "https://github.com/Lwb89dev/SpellboundOS/";
    static final String FILES = REPOSITORY + "releases/download/";
    /** Watches before this version have no way to say what they run, nor to take an update over Bluetooth. */
    public static final long FIRST_OVER_BLUETOOTH = 90;
    private static final Pattern WATCH = Pattern.compile("watch-v([1-9][0-9]{0,5})");
    private static final Pattern APP = Pattern.compile("v([0-9]{1,4})\\.([0-9]{1,4})\\.([0-9]{1,4})");

    private Releases() {}

    /** The number of a watch release ("watch-v90"), or 0. */
    public static long watchCode(String tag) {
        Matcher m = WATCH.matcher(tag);
        return m.matches() ? Long.parseLong(m.group(1)) : 0;
    }

    /** A number that grows with the version of the app ("v0.2.1" or "0.2.1"), or 0. */
    public static long appCode(String tag) {
        Matcher m = APP.matcher(tag.startsWith("v") ? tag : "v" + tag);
        return m.matches() ? (Long.parseLong(m.group(1)) * 10_000 + Long.parseLong(m.group(2))) * 10_000
                + Long.parseLong(m.group(3)) + 1 : 0;
    }

    /** Files are taken from the project's own releases and from nowhere else. */
    public static boolean ours(String url) {
        return url.startsWith(FILES) && !url.contains("..") && !url.contains("?") && !url.contains("#");
    }

    /**
     * Whether to tell the owner about a watch version. running is 0 while the watch has not said, or cannot:
     * then only a version that such an old watch can not have.
     */
    public static boolean newer(long released, long running, boolean tooOld) {
        if (released == 0) return false;
        if (running > 0) return released > running;
        return tooOld && released >= FIRST_OVER_BLUETOOTH;
    }
}
