package dev.spellboundfit.workout;

import android.content.ContentResolver;
import android.content.Context;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.SystemClock;
import dev.spellboundfit.protocol.Protocol;
import java.util.Arrays;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Carries live workout telemetry (average speed, distance, calories, elapsed time)
 * from Kratos or RUNSTR to SpellboundOS while the Kratos/RUNSTR watch app is visible.
 *
 * Follows the same battery-safe lease architecture as RoadstrMapLink:
 * - Zero disk persistence, zero network calls, zero body-profile fields.
 * - Stops polling automatically when the watch app closes or after a 25 s lease.
 * - Accepts instant pushes from WatchLinkProvider as well as ContentProvider polls
 *   and RUNSTR live notification fallbacks.
 */
public final class WorkoutTelemetryLink {
    private static final Uri[] PROVIDERS = {
        Uri.parse("content://dev.spellboundfit.kratos.watchstats"),
        Uri.parse("content://com.runstr.watchstats"),
        Uri.parse("content://app.runstr.watchstats"),
    };

    private static final long LEASE_MS = 25_000L;
    private static final long POLL_ACTIVE_MS = 1_500L;
    private static final long POLL_IDLE_MS = 3_000L;
    private static final long REPEAT_MS = 8_000L;
    private static final long PUSH_TTL_MS = 12_000L;

    public interface Link {
        int nextSeq();
        boolean sendFrame(byte[] frame);
    }

    public interface CommandFallback {
        boolean dispatchNotificationCommand(int cmd);
    }

    private final ContentResolver resolver;
    private final Handler main;
    private final Link link;
    private final CommandFallback commandFallback;
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private final Runnable pollTask = this::poll;

    private long wantedUntil;
    private boolean running;
    private int generation;
    private byte[] lastSentPayload;
    private long lastSentAt;
    private Uri activeProvider;

    private volatile Protocol.WorkoutStats pushedStats;
    private volatile long pushedAtMs;
    private volatile Protocol.WorkoutStats runstrNotifStats;
    private volatile long runstrNotifAtMs;

    public WorkoutTelemetryLink(Context context, Handler main, Link link, CommandFallback commandFallback) {
        this.resolver = context.getApplicationContext().getContentResolver();
        this.main = main;
        this.link = link;
        this.commandFallback = commandFallback;
    }

    public boolean isWatchAppActive() {
        return running && SystemClock.elapsedRealtime() <= wantedUntil;
    }

    public void onWatchWants(boolean on) {
        if (!on) {
            stop();
            return;
        }
        wantedUntil = SystemClock.elapsedRealtime() + LEASE_MS;
        if (running) return;
        running = true;
        lastSentPayload = null;
        poll();
    }

    /** Called when Kratos or RUNSTR pushes fresh live telemetry through WatchLinkProvider. */
    public void onPushedStats(Protocol.WorkoutStats stats) {
        pushedStats = stats;
        pushedAtMs = SystemClock.elapsedRealtime();
        main.post(() -> {
            if (stats != null) sendIfChanged(stats, true);
        });
    }

    public void onClearPushedStats() {
        pushedStats = null;
        pushedAtMs = 0L;
        main.post(() -> {
            if (isWatchAppActive()) {
                sendIfChanged(idleStats(), true);
            }
        });
    }

    /** Passive fallback from WatchNotificationListener for unmodified RUNSTR builds. */
    public void onRunstrNotification(Protocol.WorkoutStats stats) {
        runstrNotifStats = stats;
        runstrNotifAtMs = stats == null ? 0L : SystemClock.elapsedRealtime();
        if (stats != null) {
            main.post(() -> {
                if (isWatchAppActive() && !hasFreshPush()) {
                    sendIfChanged(stats, false);
                }
            });
        }
    }

    /** Routes a watch Pause/Resume/Lap/Stop command back to Kratos or RUNSTR. */
    public void onWatchCommand(int cmd) {
        if (cmd < Protocol.WK_CMD_PAUSE || cmd > Protocol.WK_CMD_STOP) return;
        final Uri target = activeProvider;
        worker.execute(() -> {
            Bundle extras = new Bundle();
            extras.putInt("cmd", cmd);
            boolean handled = false;
            if (target != null) {
                handled = callCommand(target, extras);
            }
            if (!handled) {
                for (Uri uri : PROVIDERS) {
                    if (uri.equals(target)) continue;
                    if (callCommand(uri, extras)) {
                        handled = true;
                        break;
                    }
                }
            }
            if (!handled && commandFallback != null) {
                commandFallback.dispatchNotificationCommand(cmd);
            }
        });
    }

    public void stop() {
        running = false;
        generation++;
        lastSentPayload = null;
        main.removeCallbacks(pollTask);
    }

    public void close() {
        stop();
        worker.shutdown();
    }

    private boolean hasFreshPush() {
        return pushedStats != null && (SystemClock.elapsedRealtime() - pushedAtMs) <= PUSH_TTL_MS;
    }

    private void poll() {
        if (!running) return;
        if (SystemClock.elapsedRealtime() > wantedUntil) {
            stop();
            return;
        }
        if (hasFreshPush()) {
            sendIfChanged(pushedStats, false);
            schedule(POLL_ACTIVE_MS);
            return;
        }
        final int gen = generation;
        worker.execute(() -> {
            Protocol.WorkoutStats stats = queryProviders();
            if (stats == null && runstrNotifStats != null
                    && (SystemClock.elapsedRealtime() - runstrNotifAtMs) <= PUSH_TTL_MS) {
                stats = runstrNotifStats;
            }
            final Protocol.WorkoutStats result = stats;
            main.post(() -> {
                if (!running || gen != generation) return;
                if (result != null) {
                    sendIfChanged(result, false);
                    schedule((result.flags & Protocol.WK_FLAG_ACTIVE) != 0 ? POLL_ACTIVE_MS : POLL_IDLE_MS);
                } else {
                    sendIfChanged(idleStats(), false);
                    schedule(POLL_IDLE_MS);
                }
            });
        });
    }

    private Protocol.WorkoutStats queryProviders() {
        for (Uri uri : PROVIDERS) {
            try {
                Bundle answer = resolver.call(uri, "stats", null, null);
                Protocol.WorkoutStats parsed = parseBundle(answer, uri.getAuthority());
                if (parsed != null && (parsed.flags & Protocol.WK_FLAG_ACTIVE) != 0) {
                    activeProvider = uri;
                    return parsed;
                }
            } catch (RuntimeException ignored) {
                // Provider absent or watch link disabled in that app
            }
        }
        return null;
    }

    private boolean callCommand(Uri uri, Bundle extras) {
        try {
            Bundle reply = resolver.call(uri, "cmd", null, extras);
            return reply != null && reply.getBoolean("ok", false);
        } catch (RuntimeException ignored) {
            return false;
        }
    }

    public static Protocol.WorkoutStats parseBundle(Bundle b, String fallbackSource) {
        if (b == null) return null;
        boolean active = b.getBoolean("active", false);
        boolean paused = b.getBoolean("paused", false);
        boolean imperial = b.getBoolean("imperial", false);
        String source = b.getString("source");
        if (source == null || source.isEmpty()) {
            source = (fallbackSource != null && fallbackSource.contains("runstr")) ? "RUNSTR" : "Kratos";
        }
        boolean isRunstr = b.getBoolean("is_runstr", source.toLowerCase(java.util.Locale.ROOT).contains("runstr"));
        int hr = Math.max(0, b.getInt("hr_bpm", 0));

        int flags = 0;
        if (active) flags |= Protocol.WK_FLAG_ACTIVE;
        if (paused) flags |= Protocol.WK_FLAG_PAUSED;
        if (imperial) flags |= Protocol.WK_FLAG_IMPERIAL;
        if (isRunstr) flags |= Protocol.WK_FLAG_RUNSTR;
        if (hr > 0) flags |= Protocol.WK_FLAG_HAS_HR;

        int sport = b.getInt("sport", 0);
        if (sport == 0) {
            sport = RunstrWorkoutParser.sportCode(b.getString("sport_name"));
        }
        long durationSec = Math.max(0L, b.getLong("duration_sec", b.getInt("duration_sec", 0)));
        long distanceM = Math.max(0L, b.getLong("distance_m", b.getInt("distance_m", 0)));
        int avgSpeedX100 = Math.max(0, b.getInt("avg_speed_x100", 0));
        int curSpeedX100 = Math.max(0, b.getInt("cur_speed_x100", 0));
        int calories = Math.max(0, b.getInt("calories_kcal", 0));
        int elevGain = Math.max(0, b.getInt("elev_gain_m", 0));
        int paceSecKm = Math.max(0, b.getInt("pace_sec_km", 0));

        return new Protocol.WorkoutStats(
                flags, sport, durationSec, distanceM,
                avgSpeedX100, curSpeedX100, calories, elevGain, paceSecKm, hr, source);
    }

    private static Protocol.WorkoutStats idleStats() {
        return new Protocol.WorkoutStats(0, 0, 0, 0, 0, 0, 0, 0, 0, 0, "Kratos");
    }

    private void sendIfChanged(Protocol.WorkoutStats stats, boolean force) {
        byte[] frameZero = Protocol.encodeWorkoutStats(0, stats);
        long now = SystemClock.elapsedRealtime();
        if (!force && Arrays.equals(frameZero, lastSentPayload) && (now - lastSentAt) < REPEAT_MS) {
            return;
        }
        int seq = link.nextSeq();
        if (seq < 0) return;
        if (link.sendFrame(Protocol.encodeWorkoutStats(seq, stats))) {
            lastSentPayload = frameZero;
            lastSentAt = now;
        }
    }

    private void schedule(long delayMs) {
        main.removeCallbacks(pollTask);
        main.postDelayed(pollTask, delayMs);
    }
}
