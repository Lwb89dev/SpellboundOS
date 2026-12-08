package dev.spellboundfit.service;

import android.content.Context;
import android.content.SharedPreferences;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

/**
 * Local per-app notification forwarding filter store (default: allow all user apps,
 * let the user mute noisy apps individually with one tap). Zero cloud/network usage.
 */
public final class NotificationFilterStore {
    private static final String PREFS = "spellbound_notif_filters";
    private static final String KEY_MUTED = "muted_packages";
    private static final String KEY_SEEN = "seen_packages";
    private static final int MAX_SEEN = 40;

    private NotificationFilterStore() {}

    public static boolean isAllowed(Context context, String pkg) {
        if (context == null || pkg == null || pkg.isEmpty()) return false;
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        Set<String> muted = prefs.getStringSet(KEY_MUTED, Collections.emptySet());
        return muted == null || !muted.contains(pkg);
    }

    public static void setMuted(Context context, String pkg, boolean muted) {
        if (context == null || pkg == null || pkg.isEmpty()) return;
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        Set<String> cur = new HashSet<>(prefs.getStringSet(KEY_MUTED, Collections.emptySet()));
        if (muted) cur.add(pkg);
        else cur.remove(pkg);
        prefs.edit().putStringSet(KEY_MUTED, cur).apply();
    }

    public static void recordSeen(Context context, String pkg) {
        if (context == null || pkg == null || pkg.isEmpty()) return;
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        Set<String> cur = new HashSet<>(prefs.getStringSet(KEY_SEEN, Collections.emptySet()));
        if (cur.contains(pkg) || cur.size() >= MAX_SEEN) return;
        cur.add(pkg);
        prefs.edit().putStringSet(KEY_SEEN, cur).apply();
    }

    public static List<String> recentPackages(Context context) {
        if (context == null) return Collections.emptyList();
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        Set<String> seen = new HashSet<>(prefs.getStringSet(KEY_SEEN, Collections.emptySet()));
        seen.addAll(prefs.getStringSet(KEY_MUTED, Collections.emptySet()));
        List<String> out = new ArrayList<>(seen);
        Collections.sort(out);
        return out;
    }

    public static Set<String> mutedPackages(Context context) {
        if (context == null) return Collections.emptySet();
        SharedPreferences prefs = context.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        return new HashSet<>(prefs.getStringSet(KEY_MUTED, Collections.emptySet()));
    }
}
