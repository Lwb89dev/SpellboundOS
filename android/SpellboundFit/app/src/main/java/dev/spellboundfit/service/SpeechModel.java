package dev.spellboundfit.service;

import dev.spellboundfit.R;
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
import java.util.zip.GZIPInputStream;

/**
 * The speech models. The owner downloads one, on a tap: they are too big for the APK.
 * <ul>
 * <li>ACCURATE: NVIDIA Parakeet TDT 0.6B v3 (25 European languages, CC BY 4.0), 4-bit, 416 MB.
 * On Italian speech it makes about half the mistakes of Whisper "small", in less time.
 * <li>The light ones: TinyASR (Apache 2.0), a tenth of the size, each for a few languages. They make
 * about half as many mistakes again as Parakeet, and are the only ones for Chinese and Japanese.
 * </ul>
 * Every file is pinned by revision and SHA-256, and a broken download goes on from where it stopped.
 */
public final class SpeechModel {
    /** One file of a model: what is downloaded, and its size once unpacked. */
    private record Part(String name, String url, long bytes, String sha256, long unpacked) {
        File in(Context context) {
            return new File(context.getNoBackupFilesDir(), name);
        }

        boolean zipped() {
            return url.endsWith(".gz");
        }

        /** The file gets its name only after the checksum, so the size is enough here. */
        boolean installed(Context context) {
            return in(context).length() == unpacked;
        }
    }

    public static final SpeechModel ACCURATE = new SpeechModel("bg cs da de el en es et fi fr hr hu it lt lv mt nl pl pt ro ru sk sl sv uk",
            new Part("parakeet-tdt-0.6b-v3-q4_k.bin", "https://huggingface.co/ggml-org/parakeet-GGUF/resolve/35156454d1a39de06863303dd209fd2bed6ee079/ggml-parakeet-tdt-0.6b-v3-q4_k.bin",
                    415_611_879L, "8b205b8b39c6535e153de6fb11c51db46125d45c4f16ba496fe41a0fe71b885e", 415_611_879L));

    private static final String TINY = "https://huggingface.co/TelegramMessenger/TinyASR/resolve/0b8ad96c026b90e3d47e20fa2b3d7b0c87a68239/models/";
    /** Tells speech from silence, for every light model. */
    private static final Part VAD = new Part("silero_vad.onnx", TINY + "silero_vad.onnx.gz",
            1_936_861L, "4f4fd094f7d05a852d037c5c190c91fd2c0b87047f4f788da63ad7322e7fbc13", 2_204_103L);

    private static final SpeechModel[] LIGHT = {
            light("en es it pt", "en-es-it-pt", 32_201_841L, "7f2dcfcf16abd076769291aff538afa48ae08697c1ec69b90c7b9896f28b2e20", 36_923_569L),
            light("fr de", "fr-de", 32_274_593L, "bad824503ae2250abab9004e36e863746e540209e01200a2294314e185a6b226", 37_013_290L),
            light("nl sv no da", "nl-sv-no-da-is-af", 38_278_216L, "f3953e13b986071c11fc333ae6d9ca973fc0a67e9364fb5203e4ac7082e8d234", 42_774_575L),
            light("pl cs sk", "pl-cs-sk", 31_813_763L, "66ecf9a7b787e9dc77e8b1eb56357e38f309101ea8c531825b34961f8da891fd", 39_697_123L),
            light("hu fi et", "hu-fi-et", 37_774_766L, "1a9748a89206e1dd0d34111d36e9c26e6ce81118da9258287601adcaaebca353", 42_240_304L),
            light("lt lv", "lt-lv", 36_807_639L, "908d833e27a77289c20ff114b9567e45836d33eb7b79af037df649906b7d6991", 41_175_992L),
            light("ro", "ro-sq", 36_809_390L, "3ded1e7a2330cf38ebabbf1521d90f91ab6f3c32fbf01be009910fc190546d91", 41_175_750L),
            light("bg hr sl", "bg-sr-hr-bs-sl-mk", 36_792_910L, "5a0818f88129b4ca15a6e5684901329a056661d9b8b8025d69ac8bb242d9d189", 41_178_617L),
            light("el", "el", 35_845_004L, "d3f8672c1908d2bcc34c92ee33b32ea89deea0c0e94559b923d5b4a7f3cc2361", 40_113_843L),
            light("ru uk", "en-ru-uk", 33_400_935L, "5215d4e6c90b9c119f1267862d83833ba5b6ea9c28c5df4ebefe4265e26f2f53", 38_257_705L),
            light("ja", "ja", 38_764_152L, "a45ae9ceefd835f445129186d305162ee40a2c7603b2c8bd762e4a51cbb303d7", 43_302_166L),
            light("zh", "zh", 37_248_428L, "533cd1ccf30fc6f4e0308dfa81f80f0323bacc51a927c1850a24e7a8e176bb59", 49_852_403L),
    };

    private static final Handler main = new Handler(Looper.getMainLooper());

    private final String languages;
    private final Part[] parts; // the model, then what it needs besides
    private volatile int progress = -1; // percent while downloading

    private SpeechModel(String languages, Part... parts) {
        this.languages = languages;
        this.parts = parts;
    }

    private static SpeechModel light(String languages, String pack, long bytes, String sha256, long unpacked) {
        return new SpeechModel(languages, new Part("tinyasr-" + pack + ".tzf", TINY + pack + ".tzf.gz", bytes, sha256, unpacked), VAD);
    }

    /** "it" for "it-IT", and the code the models use for Norwegian. */
    static String base(String tag) {
        String language = tag.split("[-_]", 2)[0].toLowerCase(java.util.Locale.ROOT);
        return language.equals("nb") || language.equals("nn") ? "no" : language;
    }

    /** Whether the model writes this language; one that is not told ("") is left to the model to find. */
    public boolean understands(String tag) {
        String language = base(tag);
        return language.isEmpty() ? this == ACCURATE : (" " + languages + " ").contains(" " + language + " ");
    }

    /** The light model for a language, or null. */
    public static SpeechModel light(String tag) {
        for (SpeechModel model : LIGHT) if (model.understands(tag)) return model;
        return null;
    }

    /** The best model on this phone for a language, or null. */
    public static SpeechModel installedFor(Context context, String tag) {
        if (ACCURATE.understands(tag) && ACCURATE.installed(context)) return ACCURATE;
        SpeechModel light = light(tag);
        return light != null && light.installed(context) ? light : null;
    }

    /** Whether dictation can run on this phone once a model is there. */
    public static boolean supported() {
        return SpeechEngine.supported();
    }

    File file(Context context) {
        return parts[0].in(context);
    }

    static File voiceDetector(Context context) {
        return VAD.in(context);
    }

    public boolean installed(Context context) {
        for (Part part : parts) if (!part.installed(context)) return false;
        return true;
    }

    /** Megabytes to download. */
    public int megabytes() {
        return (int) (bytes() / 1_000_000);
    }

    private long bytes() {
        long bytes = 0;
        for (Part part : parts) bytes += part.bytes;
        return bytes;
    }

    /** Percent of a download in progress, or -1. */
    public int progress() {
        return progress;
    }

    /** Downloads the model. status hears the progress and the end, on the main thread. */
    public synchronized void download(Context context, Consumer<String> status) {
        if (progress >= 0 || installed(context)) return;
        progress = 0;
        Context app = context.getApplicationContext();
        new Thread(() -> {
            String end;
            try {
                long before = 0;
                for (Part part : parts) {
                    synchronized (part) { // two light models share one
                        if (!part.installed(app)) fetch(app, part, before, status);
                    }
                    before += part.bytes;
                }
                if (this == ACCURATE) forgetWhisper(app);
                end = app.getString(R.string.model_done);
            } catch (IOException | GeneralSecurityException error) {
                Log.w("SpellboundFit", "Speech model not downloaded: " + error.getClass().getSimpleName());
                end = app.getString(R.string.model_failed);
            }
            progress = -1;
            String message = end;
            main.post(() -> status.accept(message));
        }, "speech-model").start();
    }

    private void fetch(Context context, Part file, long before, Consumer<String> status) throws IOException, GeneralSecurityException {
        File part = new File(file.in(context).getPath() + ".part");
        if (part.length() > file.bytes && !part.delete()) throw new IOException("cannot restart");
        long have = part.length();
        if (have < file.bytes) {
            HttpURLConnection http = (HttpURLConnection) new URL(file.url).openConnection();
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
                        if (have > file.bytes) throw new IOException("longer than expected");
                        out.write(buffer, 0, n);
                        int percent = (int) ((before + have) * 100 / bytes());
                        if (percent != progress) {
                            progress = percent;
                            if (percent % 10 == 0) main.post(() -> status.accept(context.getString(R.string.model_loading, percent)));
                        }
                    }
                }
            } finally {
                http.disconnect();
            }
        }
        if (have != file.bytes) throw new IOException("cut short");
        if (!file.sha256.equals(sha256(part))) {
            if (!part.delete()) Log.w("SpellboundFit", "Damaged speech model not removed");
            throw new GeneralSecurityException("checksum");
        }
        File ready = file.zipped() ? unpack(part, file.unpacked) : part;
        if (!ready.renameTo(file.in(context))) throw new IOException("cannot install");
        if (file.zipped() && !part.delete()) Log.w("SpellboundFit", "Speech model archive not removed");
    }

    private static File unpack(File zipped, long size) throws IOException {
        File out = new File(zipped.getPath() + ".unpacked");
        try (InputStream in = new GZIPInputStream(new FileInputStream(zipped), 1 << 16); FileOutputStream to = new FileOutputStream(out)) {
            byte[] buffer = new byte[1 << 16];
            long written = 0;
            for (int n; (n = in.read(buffer)) > 0; to.write(buffer, 0, n)) {
                written += n;
                if (written > size) throw new IOException("bigger than expected");
            }
            if (written != size) throw new IOException("smaller than expected");
            to.getFD().sync();
        }
        return out;
    }

    /** The first model this app had. */
    private static void forgetWhisper(Context context) {
        File old = new File(context.getNoBackupFilesDir(), "whisper-small-q5_1.bin");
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
