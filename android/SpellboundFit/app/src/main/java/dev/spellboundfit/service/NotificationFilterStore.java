package dev.spellboundfit.service;

import android.content.Context;
import android.content.SharedPreferences;
import java.util.Collections;
import java.util.HashSet;
import java.util.Set;

/**
 * Which apps may send notifications to the watch, kept on the phone only.
 * Every app may until the user says otherwise.
 */
public final class NotificationFilterStore {
    private static final String PREFS = "spellbound_notif_filters";
    private static final String KEY_MUTED = "muted_packages";
    private static final String KEY_ALLOWED = "allowed_packages";
    private static final String KEY_OTHERS = "allow_others";
    private static final String KEY_SEEN = "seen_packages";
    private static final int MAX_SEEN = 40;

    private NotificationFilterStore() {}

    private static SharedPreferences prefs(Context context) {
        return context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    public static AppFilter filter(Context context) {
        SharedPreferences prefs = prefs(context);
        return new AppFilter(new HashSet<>(prefs.getStringSet(KEY_MUTED, Collections.emptySet())),
                new HashSet<>(prefs.getStringSet(KEY_ALLOWED, Collections.emptySet())),
                prefs.getBoolean(KEY_OTHERS, true));
    }

    private static void save(Context context, AppFilter filter) {
        prefs(context).edit().putStringSet(KEY_MUTED, new HashSet<>(filter.muted))
                .putStringSet(KEY_ALLOWED, new HashSet<>(filter.allowed))
                .putBoolean(KEY_OTHERS, filter.others).apply();
    }

    public static boolean isAllowed(Context context, String pkg) {
        return context != null && filter(context).allows(pkg);
    }

    public static void setAllowed(Context context, String pkg, boolean allowed) {
        if (context == null || pkg == null || pkg.isEmpty()) return;
        save(context, filter(context).with(pkg, allowed));
    }

    /** Every app on, or every app off (new ones included); single choices start over. */
    public static void setAll(Context context, boolean allowed) {
        if (context == null) return;
        save(context, new AppFilter(null, null, allowed));
    }

    /** Apps that have posted a notification since the app was installed. */
    public static Set<String> seenPackages(Context context) {
        if (context == null) return Collections.emptySet();
        return new HashSet<>(prefs(context).getStringSet(KEY_SEEN, Collections.emptySet()));
    }

    public static void recordSeen(Context context, String pkg) {
        if (context == null || pkg == null || pkg.isEmpty()) return;
        SharedPreferences prefs = prefs(context);
        Set<String> cur = new HashSet<>(prefs.getStringSet(KEY_SEEN, Collections.emptySet()));
        if (cur.contains(pkg) || cur.size() >= MAX_SEEN) return;
        cur.add(pkg);
        prefs.edit().putStringSet(KEY_SEEN, cur).apply();
    }
}
