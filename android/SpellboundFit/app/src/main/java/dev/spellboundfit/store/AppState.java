package dev.spellboundfit.store;

/** How an app of the store stands to the one on the watch. Pure Java, so the self-test covers it. */
public enum AppState {
    MISSING, UPDATE, CURRENT, NEWER_ON_WATCH, OTHER_AUTHOR;

    /** installedVersion and installedAuthor are null if the watch does not have the app. */
    public static AppState of(String installedVersion, String installedAuthor, String version, String author) {
        if (installedVersion == null) return MISSING;
        if (!author.equalsIgnoreCase(installedAuthor)) return OTHER_AUTHOR;
        int order = compareVersions(version, installedVersion);
        return order > 0 ? UPDATE : order == 0 ? CURRENT : NEWER_ON_WATCH;
    }

    /** SemVer order, like the watch's: 1.10.0 is newer than 1.9.0, and 1.0.0 than 1.0.0-beta. */
    public static int compareVersions(String a, String b) {
        String[] left = a.split("-", 2);
        String[] right = b.split("-", 2);
        int core = compareParts(left[0].split("\\."), right[0].split("\\."));
        if (core != 0) return core;
        if (left.length != right.length) return left.length < right.length ? 1 : -1;
        return left.length == 1 ? 0 : compareParts(left[1].split("\\."), right[1].split("\\."));
    }

    private static int compareParts(String[] a, String[] b) {
        for (int i = 0; i < Math.min(a.length, b.length); i++) {
            boolean an = a[i].matches("\\d+");
            boolean bn = b[i].matches("\\d+");
            int order = an && bn ? new java.math.BigInteger(a[i]).compareTo(new java.math.BigInteger(b[i]))
                    : an != bn ? (an ? -1 : 1) : a[i].compareTo(b[i]);
            if (order != 0) return order < 0 ? -1 : 1;
        }
        return Integer.compare(a.length, b.length);
    }
}
