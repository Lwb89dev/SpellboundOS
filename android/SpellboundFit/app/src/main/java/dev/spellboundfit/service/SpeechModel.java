package dev.spellboundfit.service;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.util.function.Consumer;

/**
 * The speech model: NVIDIA Parakeet TDT 0.6B v3 (25 European languages, CC BY 4.0),
 * 4-bit. On Italian speech it makes about half the mistakes of Whisper
 * "small", the first one used here, in less time. It is too big for
 * the APK, so the owner downloads it once, on a tap. The file is pinned by
 * revision and SHA-256, and a broken download goes on from where it stopped.
 */
public final class SpeechModel {
    public static final long BYTES = 415_611_879L;
    static final String SHA256 = "8b205b8b39c6535e153de6fb11c51db46125d45c4f16ba496fe41a0fe71b885e";
    private static final String SOURCE = "https://huggingface.co/ggml-org/parakeet-GGUF/resolve/"
            + "35156454d1a39de06863303dd209fd2bed6ee079/ggml-parakeet-tdt-0.6b-v3-q4_k.bin";

    private static final Handler main = new Handler(Looper.getMainLooper());
    private static volatile int progress = -1; // percent while downloading

    private SpeechModel() {}

    static File file(Context context) {
        return new File(context.getNoBackupFilesDir(), "parakeet-tdt-0.6b-v3-q4_k.bin");
    }

    /** Whether dictation can run on this phone once the model is there. */
    public static boolean supported() {
        return SpeechEngine.supported();
    }

    /** The file gets its name only after the checksum, so the size is enough here. */
    public static boolean installed(Context context) {
        return file(context).length() == BYTES;
    }

    /** Percent of a download in progress, or -1. */
    public static int progress() {
        return progress;
    }

    /** Downloads the model. status hears the progress and the end, on the main thread. */
    public static synchronized void download(Context context, Consumer<String> status) {
        if (progress >= 0 || installed(context)) return;
        progress = 0;
        Context app = context.getApplicationContext();
        new Thread(() -> {
            String end;
            try {
                fetch(app, status);
                end = "Modello vocale pronto: puoi dettare dall’orologio";
            } catch (IOException | GeneralSecurityException error) {
                Log.w("SpellboundFit", "Speech model not downloaded: " + error.getClass().getSimpleName());
                end = "Modello vocale non scaricato: riprova, riparte da dove era arrivato";
            }
            progress = -1;
            String message = end;
            main.post(() -> status.accept(message));
        }, "speech-model").start();
    }

    private static void fetch(Context context, Consumer<String> status) throws IOException, GeneralSecurityException {
        File part = new File(file(context).getPath() + ".part");
        if (part.length() > BYTES && !part.delete()) throw new IOException("cannot restart");
        long have = part.length();
        if (have < BYTES) {
            HttpURLConnection http = (HttpURLConnection) new URL(SOURCE).openConnection();
            try {
                http.setConnectTimeout(20_000);
                http.setReadTimeout(30_000);
                http.setRequestProperty("Accept-Encoding", "identity");
                if (have > 0) http.setRequestProperty("Range", "bytes=" + have + "-");
                int code = http.getResponseCode();
                if (code != 200 && code != 206) throw new IOException("HTTP " + code);
                if (code == 200) have = 0;
                try (InputStream in = http.getInputStream(); FileOutputStream out = new FileOutputStream(part, have > 0)) {
                    byte[] buffer = new byte[1 << 16];
                    for (int n; (n = in.read(buffer)) > 0; ) {
                        have += n;
                        if (have > BYTES) throw new IOException("longer than expected");
                        out.write(buffer, 0, n);
                        int percent = (int) (have * 100 / BYTES);
                        if (percent != progress) {
                            progress = percent;
                            if (percent % 10 == 0) main.post(() -> status.accept("Modello vocale: " + percent + "%"));
                        }
                    }
                }
            } finally {
                http.disconnect();
            }
        }
        if (have != BYTES) throw new IOException("cut short");
        if (!SHA256.equals(sha256(part))) {
            if (!part.delete()) Log.w("SpellboundFit", "Damaged speech model not removed");
            throw new GeneralSecurityException("checksum");
        }
        if (!part.renameTo(file(context))) throw new IOException("cannot install");
        File old = new File(context.getNoBackupFilesDir(), "whisper-small-q5_1.bin"); // the first model
        if (old.exists() && !old.delete()) Log.w("SpellboundFit", "Old speech model not removed");
    }

    private static String sha256(File f) throws IOException, GeneralSecurityException {
        MessageDigest digest = MessageDigest.getInstance("SHA-256");
        try (InputStream in = new FileInputStream(f)) {
            byte[] buffer = new byte[1 << 16];
            for (int n; (n = in.read(buffer)) > 0; ) digest.update(buffer, 0, n);
        }
        StringBuilder hex = new StringBuilder();
        for (byte b : digest.digest()) hex.append(String.format("%02x", b));
        return hex.toString();
    }
}
