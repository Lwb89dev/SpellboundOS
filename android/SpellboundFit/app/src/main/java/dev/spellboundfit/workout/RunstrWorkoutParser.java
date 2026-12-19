package dev.spellboundfit.workout;

import dev.spellboundfit.protocol.Protocol;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Fallback parser for unmodified RUNSTR live workout notifications so the
 * Kratos / RUNSTR watch app can display distance, average speed, and calories
 * even when RUNSTR does not yet expose the structured watchstats provider.
 */
public final class RunstrWorkoutParser {
    private static final Pattern DIST_RE = Pattern.compile("(\\d+(?:[.,]\\d+)?)\\s*(km|mi|m)\\b", Pattern.CASE_INSENSITIVE);
    private static final Pattern SPEED_RE = Pattern.compile("(\\d+(?:[.,]\\d+)?)\\s*(km/h|kph|mph)\\b", Pattern.CASE_INSENSITIVE);
    private static final Pattern CAL_RE = Pattern.compile("(\\d+)\\s*(?:k?cal|calories)\\b", Pattern.CASE_INSENSITIVE);
    private static final Pattern PACE_RE = Pattern.compile("(\\d{1,2}):(\\d{2})\\s*/\\s*(km|mi)\\b", Pattern.CASE_INSENSITIVE);
    private static final Pattern DUR_HMS_RE = Pattern.compile("\\b(\\d{1,2}):(\\d{2}):(\\d{2})\\b");
    private static final Pattern DUR_MS_RE = Pattern.compile("\\b(\\d{1,2}):(\\d{2})\\b");

    private RunstrWorkoutParser() {}

    public static boolean isRunstrPackage(String pkg) {
        if (pkg == null) return false;
        String p = pkg.toLowerCase(Locale.ROOT);
        return p.equals("com.runstr") || p.equals("app.runstr")
                || p.equals("com.runstr.app") || p.equals("com.anonymous.runstr")
                || p.contains("runstr");
    }

    public static int sportCode(String text) {
        if (text == null) return 0;
        String s = text.toLowerCase(Locale.ROOT);
        if (s.contains("trail")) return 3;
        if (s.contains("marathon") || s.contains("fondo")) return 2;
        if (s.contains("gravel")) return 5;
        if (s.contains("mtb") || s.contains("mountain bike")) return 6;
        if (s.contains("cycl") || s.contains("bike") || s.contains("ride") || s.contains("bici")) return 4;
        if (s.contains("hik") || s.contains("trek")) return 7;
        if (s.contains("walk") || s.contains("cammin")) return 8;
        if (s.contains("skialp") || s.contains("ski tour")) return 10;
        if (s.contains("ski") || s.contains("sci")) return 9;
        if (s.contains("run") || s.contains("corsa")) return 1;
        return 0;
    }

    /**
     * Parses a RUNSTR live workout notification into a WorkoutStats frame.
     * Returns null if the notification does not look like an active workout.
     */
    public static Protocol.WorkoutStats parseNotification(String title, String body) {
        String t = title == null ? "" : title;
        String b = body == null ? "" : body;
        String combined = t + " " + b;
        String lower = combined.toLowerCase(Locale.ROOT);
        if (lower.contains("complete") || lower.contains("saved") || lower.contains("zapped")
                || lower.contains("liked") || lower.contains("replied")) {
            return null;
        }

        long distM = -1;
        boolean imperial = false;
        Matcher dm = DIST_RE.matcher(combined);
        if (dm.find()) {
            double val = parseNum(dm.group(1));
            String unit = dm.group(2).toLowerCase(Locale.ROOT);
            if ("km".equals(unit)) {
                distM = Math.round(val * 1000.0);
            } else if ("mi".equals(unit)) {
                distM = Math.round(val * 1609.344);
                imperial = true;
            } else if ("m".equals(unit)) {
                distM = Math.round(val);
            }
        }

        long durSec = parseDuration(combined);
        int paceSecKm = 0;
        Matcher pm = PACE_RE.matcher(combined);
        if (pm.find()) {
            int mins = Integer.parseInt(pm.group(1));
            int secs = Integer.parseInt(pm.group(2));
            int total = mins * 60 + secs;
            if ("mi".equalsIgnoreCase(pm.group(3))) {
                imperial = true;
                paceSecKm = (int) Math.round(total / 1.609344);
            } else {
                paceSecKm = total;
            }
        }

        int avgSpeedX100 = 0;
        Matcher sm = SPEED_RE.matcher(combined);
        if (sm.find()) {
            double v = parseNum(sm.group(1));
            if ("mph".equalsIgnoreCase(sm.group(2))) {
                imperial = true;
                avgSpeedX100 = (int) Math.round(v * 1.609344 * 100.0);
            } else {
                avgSpeedX100 = (int) Math.round(v * 100.0);
            }
        } else if (distM > 0 && durSec > 0) {
            avgSpeedX100 = (int) Math.round((distM * 3.6 / durSec) * 100.0);
        } else if (paceSecKm > 0) {
            avgSpeedX100 = (int) Math.round((3600.0 / paceSecKm) * 100.0);
        }

        int calories = 0;
        Matcher cm = CAL_RE.matcher(combined);
        if (cm.find()) {
            calories = Integer.parseInt(cm.group(1));
        }

        if (distM < 0 && durSec <= 0 && avgSpeedX100 <= 0 && calories <= 0) {
            return null;
        }
        if (distM < 0) distM = 0;
        if (paceSecKm == 0 && distM > 0 && durSec > 0) {
            paceSecKm = (int) Math.round(durSec / (distM / 1000.0));
        }

        int flags = Protocol.WK_FLAG_ACTIVE | Protocol.WK_FLAG_RUNSTR;
        if (lower.contains("paused") || lower.contains("pausa")) {
            flags |= Protocol.WK_FLAG_PAUSED;
        }
        if (imperial) {
            flags |= Protocol.WK_FLAG_IMPERIAL;
        }
        int sport = sportCode(combined);
        return new Protocol.WorkoutStats(
                flags, sport, durSec, distM, avgSpeedX100, avgSpeedX100,
                calories, 0, paceSecKm, 0, "RUNSTR");
    }

    private static double parseNum(String raw) {
        try {
            return Double.parseDouble(raw.replace(',', '.'));
        } catch (NumberFormatException e) {
            return 0.0;
        }
    }

    private static long parseDuration(String text) {
        // Strip pace tokens like "5:12/km" before scanning for elapsed duration
        String cleaned = PACE_RE.matcher(text).replaceAll("");
        Matcher hms = DUR_HMS_RE.matcher(cleaned);
        if (hms.find()) {
            return Integer.parseInt(hms.group(1)) * 3600L
                    + Integer.parseInt(hms.group(2)) * 60L
                    + Integer.parseInt(hms.group(3));
        }
        Matcher ms = DUR_MS_RE.matcher(cleaned);
        if (ms.find()) {
            return Integer.parseInt(ms.group(1)) * 60L + Integer.parseInt(ms.group(2));
        }
        return 0L;
    }
}
