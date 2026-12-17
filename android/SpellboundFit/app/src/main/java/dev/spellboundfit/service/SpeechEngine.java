package dev.spellboundfit.service;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;

/**
 * Speech to text inside the app: whisper.cpp with the model the owner
 * downloaded (SpeechModel). Nothing leaves the phone. The model takes about
 * 400 MB of memory while loaded, so it goes two minutes after the last use.
 */
final class WhisperEngine {
    private static final String TAG = "SpellboundFit";
    private static final long KEEP_MS = 120_000;
    /** More threads land on the slow cores, and the fast ones wait for them. */
    private static final int THREADS = Math.max(1, Math.min(5, Runtime.getRuntime().availableProcessors() - 3));
    private static final boolean SUPPORTED = load();

    private static final ExecutorService worker = Executors.newSingleThreadExecutor(r -> {
        Thread t = new Thread(r, "speech");
        t.setDaemon(true);
        return t;
    });
    private static final Handler main = new Handler(Looper.getMainLooper());
    private static final Runnable release = () -> worker.execute(WhisperEngine::free);
    private static long handle; // worker thread only

    private WhisperEngine() {}

    private static boolean load() {
        try {
            System.loadLibrary("spellbound_whisper");
            return nativeSupported();
        } catch (UnsatisfiedLinkError error) {
            return false; // built for arm64 only
        }
    }

    static boolean supported() {
        return SUPPORTED;
    }

    static boolean ready(Context context) {
        return SUPPORTED && SpeechModel.installed(context);
    }

    /** Loads the model while the wearer is still speaking. */
    static void warm(Context context) {
        main.removeCallbacks(release);
        worker.execute(() -> open(context));
    }

    /** Hands done the text ("" when nothing was said, null on failure), on the main thread. */
    static void transcribe(Context context, short[] pcm, String language, Consumer<String> done) {
        main.removeCallbacks(release);
        worker.execute(() -> {
            String text = null;
            if (open(context)) {
                long start = System.nanoTime();
                byte[] utf8 = nativeTranscribe(handle, pcm, language, THREADS);
                if (utf8 != null) text = tidy(new String(utf8, StandardCharsets.UTF_8));
                Log.i(TAG, "Speech: " + pcm.length / 16 + " ms of audio in "
                        + (System.nanoTime() - start) / 1_000_000 + " ms");
            }
            String result = text;
            main.post(() -> {
                done.accept(result);
                main.removeCallbacks(release);
                main.postDelayed(release, KEEP_MS);
            });
        });
    }

    static String tidy(String text) {
        return text.replaceAll("\\s+", " ").trim();
    }

    private static boolean open(Context context) {
        if (handle == 0 && SpeechModel.installed(context)) {
            handle = nativeLoad(SpeechModel.file(context).getPath());
            if (handle == 0) Log.w(TAG, "The speech model does not load");
        }
        return handle != 0;
    }

    private static void free() {
        if (handle != 0) nativeFree(handle);
        handle = 0;
    }

    private static native boolean nativeSupported();
    private static native long nativeLoad(String path);
    private static native void nativeFree(long handle);
    private static native byte[] nativeTranscribe(long handle, short[] pcm, String language, int threads);
}
