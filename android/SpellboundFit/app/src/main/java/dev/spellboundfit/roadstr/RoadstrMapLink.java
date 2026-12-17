package dev.spellboundfit.roadstr;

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
import java.util.function.Consumer;

/**
 * Carries the Roadstr app's small map of the trip to the watch, while the watch shows it.
 *
 * Roadstr answers only during a trip and only if its owner turned the watch map on; this app never
 * reads the position itself and keeps nothing. Everything here runs on the main thread, except the
 * question to Roadstr. docs/NAV_MAP.md has the bytes.
 */
public final class RoadstrMapLink {
    private static final Uri ROADSTR = Uri.parse("content://app.roadstr.watchmap");
    /** The watch repeats its request every 10 s; if it stops, so does this. */
    private static final long LEASE_MS = 25_000;
    private static final long EVERY_MS = 1000;
    private static final long NOTHING_MS = 3000;
    /** A position that does not change is repeated, so the watch knows it is still true. */
    private static final long REPEAT_MS = 8000;
    private static final int POSITION_BYTES = 16;
    private static final int MAX_SCENE_BYTES = 8 * 1024;

    /** The encrypted link to the watch, as the foreground service owns it. */
    public interface Link {
        boolean busy();
        int nextSeq();
        boolean sendFrame(byte[] frame);
        /** Sends a scene in chunks; done hears null, or what went wrong. */
        void sendScene(byte[] scene, Consumer<String> done);
    }

    private final ContentResolver resolver;
    private final Handler main;
    private final Link link;
    private final ExecutorService asker = Executors.newSingleThreadExecutor();
    private final Runnable ask = this::ask;

    private long wantedUntil;
    private boolean running;
    private int generation; // answers and transfers from before a stop are ignored
    private int held = -1;  // the scene the watch has
    private byte[] lastPosition;
    private long lastPositionAt;
    private int positionSeq = -1;

    public RoadstrMapLink(Context context, Handler main, Link link) {
        this.resolver = context.getApplicationContext().getContentResolver();
        this.main = main;
        this.link = link;
    }

    public void onWatchWants(Protocol.NavMapWant want) {
        if (!want.on) {
            stop();
            return;
        }
        wantedUntil = SystemClock.elapsedRealtime() + LEASE_MS;
        if (running) return;
        running = true;
        held = want.scene;
        lastPosition = null;
        ask();
    }

    /** The watch refused a frame: if it was a position, it lost the scene. */
    public void onRefused(int seq) {
        if (seq == positionSeq) held = -1;
    }

    public void stop() {
        running = false;
        generation++;
        positionSeq = -1;
        main.removeCallbacks(ask);
    }

    public void close() {
        stop();
        asker.shutdown();
    }

    private void ask() {
        if (!running) return;
        if (SystemClock.elapsedRealtime() > wantedUntil) {
            stop();
            return;
        }
        int asked = generation;
        int scene = held;
        asker.execute(() -> {
            Bundle answer = query(scene);
            main.post(() -> {
                if (running && asked == generation) deliver(answer);
            });
        });
    }

    private Bundle query(int scene) {
        Bundle extras = new Bundle();
        extras.putInt("scene_id", scene);
        try {
            return resolver.call(ROADSTR, "map", null, extras);
        } catch (RuntimeException absent) {
            return null; // no Roadstr, or one without the watch map
        }
    }

    private void deliver(Bundle answer) {
        byte[] position = answer == null ? null : answer.getByteArray("position");
        if (position == null || position.length != POSITION_BYTES) {
            again(NOTHING_MS);
            return;
        }
        byte[] scene = answer.getByteArray("scene");
        int id = answer.getInt("scene_id", -1);
        if (scene == null) {
            if (id == held) sendPosition(position);
            again(EVERY_MS);
            return;
        }
        if (scene.length > MAX_SCENE_BYTES || link.busy()) {
            again(EVERY_MS);
            return;
        }
        int asked = generation;
        link.sendScene(scene, error -> {
            if (!running || asked != generation) return;
            if (error == null) {
                held = id;
                sendPosition(position);
            }
            again(error == null ? 0 : NOTHING_MS);
        });
    }

    private void sendPosition(byte[] position) {
        long now = SystemClock.elapsedRealtime();
        if (Arrays.equals(position, lastPosition) && now - lastPositionAt < REPEAT_MS) return;
        int seq = link.nextSeq();
        if (!link.sendFrame(Protocol.encodeNavMapPosition(seq, position))) return;
        positionSeq = seq;
        lastPosition = position;
        lastPositionAt = now;
    }

    private void again(long delay) {
        main.removeCallbacks(ask);
        main.postDelayed(ask, delay);
    }
}
