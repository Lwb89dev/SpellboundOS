package dev.spellboundfit;

import android.content.Context;
import android.content.SharedPreferences;
import android.content.res.Configuration;

/** The app's look, chosen in Settings: light, dark or the system's, and one of ten accents. */
final class AppTheme {
    static final int MODE_SYSTEM = 0;
    static final int MODE_LIGHT = 1;
    static final int MODE_DARK = 2;

    static final int[] NAMES = {
            R.string.color_0, R.string.color_1, R.string.color_2, R.string.color_3, R.string.color_4,
            R.string.color_5, R.string.color_6, R.string.color_7, R.string.color_8, R.string.color_9};
    /** Bright tones: the accent on dark surfaces, and the fill of primary buttons. */
    static final int[] BRIGHT = {
            0xFFFF6238, 0xFFFFB224, 0xFF9BD94A, 0xFF3DD68C, 0xFF2CCBC1,
            0xFF4DB2FF, 0xFF8C8CFF, 0xFFC084FC, 0xFFFF6FA5, 0xFFA9B4C2};
    /** Deep tones: the accent as text and lines on light surfaces (4.5:1 or more on white). */
    static final int[] DEEP = {
            0xFFAA3217, 0xFF8A5A00, 0xFF4A7A12, 0xFF157A4A, 0xFF0D7069,
            0xFF155F9E, 0xFF4B48C8, 0xFF7E3AB8, 0xFFB0245A, 0xFF4D5867};

    private static final String PREFS = "spellboundfit_prefs";
    private static final String KEY_MODE = "theme_mode";
    private static final String KEY_ACCENT = "theme_accent";

    private AppTheme() {}

    private static SharedPreferences prefs(Context context) {
        return context.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    static int mode(Context context) {
        int mode = prefs(context).getInt(KEY_MODE, MODE_SYSTEM);
        return mode >= MODE_SYSTEM && mode <= MODE_DARK ? mode : MODE_SYSTEM;
    }

    static int accent(Context context) {
        int index = prefs(context).getInt(KEY_ACCENT, 0);
        return index >= 0 && index < BRIGHT.length ? index : 0;
    }

    static void setMode(Context context, int mode) {
        prefs(context).edit().putInt(KEY_MODE, mode).apply();
    }

    static void setAccent(Context context, int index) {
        prefs(context).edit().putInt(KEY_ACCENT, index).apply();
    }

    /** The configuration to apply on top of the system's, or null to follow it. */
    static Configuration override(Context base) {
        int mode = mode(base);
        if (mode == MODE_SYSTEM) return null;
        Configuration config = new Configuration();
        config.uiMode = (base.getResources().getConfiguration().uiMode & ~Configuration.UI_MODE_NIGHT_MASK)
                | (mode == MODE_DARK ? Configuration.UI_MODE_NIGHT_YES : Configuration.UI_MODE_NIGHT_NO);
        return config;
    }

    /** a over b, t of the way. */
    static int mix(int a, int b, float t) {
        int r = Math.round(((a >> 16) & 0xFF) * t + ((b >> 16) & 0xFF) * (1 - t));
        int g = Math.round(((a >> 8) & 0xFF) * t + ((b >> 8) & 0xFF) * (1 - t));
        int bl = Math.round((a & 0xFF) * t + (b & 0xFF) * (1 - t));
        return 0xFF000000 | (r << 16) | (g << 8) | bl;
    }
}
