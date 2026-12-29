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
 * Speech to text inside the app, with the model the owner downloaded (SpeechModel): NVIDIA's
 * Parakeet, run by whisper.cpp, or a light one, run by tinyasr. Nothing leaves the phone. Parakeet
 * takes about 500 MB of memory while loaded, a light model 100, so they go two minutes after the last use.
 */
final class SpeechEngine {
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
    private static final Runnable release = () -> worker.execute(SpeechEngine::free);
    private static long handle; // worker thread only, as the model it belongs to
    private static SpeechModel loaded;

    private SpeechEngine() {}

    private static boolean load() {
        try {
            System.loadLibrary("spellbound_speech");
            return nativeSupported();
        } catch (UnsatisfiedLinkError error) {
            return false; // built for arm64 only
        }
    }

    static boolean supported() {
        return SUPPORTED;
    }

    static boolean ready(Context context, String language) {
        return SUPPORTED && SpeechModel.installedFor(context, language) != null;
    }

    /** Loads the model while the wearer is still speaking. */
    static void warm(Context context, String language) {
        main.removeCallbacks(release);
        worker.execute(() -> open(context, language));
    }

    /** Hands done the text ("" when nothing was said, null on failure), on the main thread. */
    static void transcribe(Context context, String language, short[] pcm, Consumer<String> done) {
        main.removeCallbacks(release);
        worker.execute(() -> {
            String text = null;
            if (open(context, language)) {
                long start = System.nanoTime();
                byte[] utf8 = loaded == SpeechModel.ACCURATE ? nativeTranscribe(handle, pcm, THREADS)
                        : nativeTranscribeLight(handle, pcm, SpeechModel.base(language));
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

    private static boolean open(Context context, String language) {
        SpeechModel wanted = SpeechModel.installedFor(context, language);
        if (wanted != loaded) free();
        if (handle == 0 && wanted != null) {
            String path = wanted.file(context).getPath();
            handle = wanted == SpeechModel.ACCURATE ? nativeLoad(path)
                    : nativeLoadLight(path, SpeechModel.voiceDetector(context).getPath());
            if (handle != 0) loaded = wanted;
            else Log.w(TAG, "The speech model does not load");
        }
        return handle != 0;
    }

    private static void free() {
        if (handle != 0 && loaded == SpeechModel.ACCURATE) nativeFree(handle);
        else if (handle != 0) nativeFreeLight(handle);
        handle = 0;
        loaded = null;
    }

    private static native boolean nativeSupported();
    private static native long nativeLoad(String path);
    private static native void nativeFree(long handle);
    private static native byte[] nativeTranscribe(long handle, short[] pcm, int threads);
    private static native long nativeLoadLight(String model, String voiceDetector);
    private static native void nativeFreeLight(long handle);
    private static native byte[] nativeTranscribeLight(long handle, short[] pcm, String language);
}
