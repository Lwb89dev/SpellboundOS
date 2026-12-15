package dev.spellboundfit.service;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.media.AudioFormat;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.speech.RecognitionListener;
import android.speech.RecognizerIntent;
import android.speech.SpeechRecognizer;

import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.function.Consumer;

import dev.spellboundfit.protocol.Protocol;

/**
 * Speech to text for the watch. The watch has a microphone but no recognizer:
 * it streams 16 kHz ADPCM to the phone.
 *
 * With the app's own model installed (SpeechModel), whisper.cpp writes the
 * text when the wearer stops speaking, on the phone, on any Android.
 *
 * Without it, the phone's recognizer listens through a pipe (Android 13+) and
 * the words go back to the watch as they come: the on-device recognizer
 * first, then the default one, which may use the network. Some phones
 * (GrapheneOS) have none.
 *
 * Runs on the service's main thread; only the pipe writer has its own.
 */
final class VoiceDictation {
    private static final short[] EOF = new short[0];
    private static final long PARTIAL_EVERY_MS = 250;
    /** At most 30 s of speech is kept for a second try with another recognizer. */
    private static final int MAX_KEPT_SAMPLES = 16000 * 30;

    private final Context context;
    private final Handler main;
    /** Sends one encoded frame to the watch. */
    private final Consumer<byte[]> send;
    private final java.util.function.IntSupplier seq;

    private Dictation current;

    VoiceDictation(Context context, Handler main, Consumer<byte[]> send, java.util.function.IntSupplier seq) {
        this.context = context;
        this.main = main;
        this.send = send;
        this.seq = seq;
    }

    void onStart(Protocol.VoiceStart start) {
        cancel();
        if (start.codec == Protocol.VOICE_CODEC_IMA && start.sampleRate == 16000 && WhisperEngine.ready(context)) {
            current = new LocalSession(start);
            return;
        }
        String error = null;
        if (Build.VERSION.SDK_INT < 33) {
            error = missing(); // no way to give the recognizer an audio stream
        } else if (context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            error = "permission";
        } else if (start.codec != Protocol.VOICE_CODEC_IMA || start.sampleRate != 16000) {
            error = "unavailable";
        } else if (!SpeechRecognizer.isRecognitionAvailable(context)
                && !(Build.VERSION.SDK_INT >= 31 && SpeechRecognizer.isOnDeviceRecognitionAvailable(context))) {
            error = missing();
        }
        if (error != null) {
            reply(start.session, Protocol.VOICE_TEXT_ERROR, error);
            return;
        }
        Session session = new Session(start);
        current = session;
        if (!session.listen(Build.VERSION.SDK_INT >= 31 && SpeechRecognizer.isOnDeviceRecognitionAvailable(context))) {
            session.finish();
            current = null;
            reply(start.session, Protocol.VOICE_TEXT_ERROR, "unavailable");
        }
    }

    /** No recognizer on this phone: the app's own model would do, where it can run. */
    private static String missing() {
        return WhisperEngine.supported() ? "no-model" : "unavailable";
    }

    void onData(Protocol.VoiceData data) {
        Dictation s = current;
        if (s != null && s.start.session == data.session) s.feed(data.pcm);
    }

    void onEnd(long session, int reason) {
        Dictation s = current;
        if (s == null || s.start.session != session) return;
        if (reason == 0) {
            s.endOfSpeech();
        } else {
            s.finish();
            current = null;
        }
    }

    /** Stops whatever is running, without telling the watch (the link is gone). */
    void cancel() {
        if (current != null) {
            current.finish();
            current = null;
        }
    }

    private void reply(long session, int flags, String text) {
        send.accept(Protocol.encodeVoiceText(seq.getAsInt(), session, flags, text));
    }

    /** One dictation, whoever writes it down. */
    private abstract static class Dictation {
        final Protocol.VoiceStart start;
        final List<short[]> kept = new ArrayList<>();
        int keptSamples;
        boolean ended;

        Dictation(Protocol.VoiceStart start) {
            this.start = start;
        }

        void feed(short[] pcm) {
            if (keptSamples + pcm.length > MAX_KEPT_SAMPLES) return;
            kept.add(pcm);
            keptSamples += pcm.length;
        }

        abstract void endOfSpeech();

        abstract void finish();
    }

    /** whisper.cpp in the app: the text comes once the wearer has finished. */
    private final class LocalSession extends Dictation {
        LocalSession(Protocol.VoiceStart start) {
            super(start);
            WhisperEngine.warm(context);
        }

        @Override
        void endOfSpeech() {
            if (ended) return;
            ended = true;
            short[] all = new short[keptSamples];
            int at = 0;
            for (short[] block : kept) {
                System.arraycopy(block, 0, all, at, block.length);
                at += block.length;
            }
            kept.clear();
            if (!SpeechGate.hasSpeech(all)) {
                current = null;
                reply(start.session, Protocol.VOICE_TEXT_FINAL, ""); // "Nothing was heard"
                return;
            }
            String language = start.language.split("-", 2)[0];
            WhisperEngine.transcribe(context, all, language, text -> {
                if (current != this) return; // cancelled meanwhile
                current = null;
                if (text == null) {
                    reply(start.session, Protocol.VOICE_TEXT_ERROR, "unavailable");
                } else {
                    reply(start.session, Protocol.VOICE_TEXT_FINAL, text);
                }
            });
        }

        @Override
        void finish() {
            kept.clear();
        }
    }

    private final class Session extends Dictation implements RecognitionListener {
        boolean onDevice;
        boolean retried;
        SpeechRecognizer recognizer;
        Writer writer;
        long lastPartial;

        Session(Protocol.VoiceStart start) {
            super(start);
        }

        boolean listen(boolean preferOnDevice) {
            onDevice = preferOnDevice;
            try {
                ParcelFileDescriptor[] pipe = ParcelFileDescriptor.createPipe();
                writer = new Writer(pipe[1]);
                recognizer = onDevice && Build.VERSION.SDK_INT >= 31
                        ? SpeechRecognizer.createOnDeviceSpeechRecognizer(context)
                        : SpeechRecognizer.createSpeechRecognizer(context);
                recognizer.setRecognitionListener(this);
                Intent intent = new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH);
                intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM);
                if (!start.language.isEmpty()) intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, start.language);
                intent.putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true);
                intent.putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, true);
                intent.putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, 1);
                intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE, pipe[0]);
                intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_ENCODING, AudioFormat.ENCODING_PCM_16BIT);
                intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_CHANNEL_COUNT, 1);
                intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_SAMPLING_RATE, 16000);
                recognizer.startListening(intent);
                pipe[0].close(); // the recognizer holds its own copy now
                writer.start();
                for (short[] block : kept) writer.offer(block);
                if (ended) writer.offer(EOF);
                return true;
            } catch (IOException | RuntimeException error) {
                return false;
            }
        }

        @Override
        void feed(short[] pcm) {
            super.feed(pcm);
            if (writer != null) writer.offer(pcm);
        }

        @Override
        void endOfSpeech() {
            ended = true;
            if (writer != null) writer.offer(EOF);
        }

        @Override
        void finish() {
            if (writer != null) {
                writer.offer(EOF);
                writer = null;
            }
            if (recognizer != null) {
                try {
                    recognizer.cancel();
                    recognizer.destroy();
                } catch (RuntimeException ignored) {
                    // already gone
                }
                recognizer = null;
            }
        }

        private boolean mine() {
            return current == this;
        }

        @Override public void onReadyForSpeech(Bundle params) {}
        @Override public void onBeginningOfSpeech() {}
        @Override public void onRmsChanged(float rmsdB) {}
        @Override public void onBufferReceived(byte[] buffer) {}
        @Override public void onEndOfSpeech() {}
        @Override public void onEvent(int eventType, Bundle params) {}

        @Override
        public void onPartialResults(Bundle partial) {
            if (!mine()) return;
            long now = SystemClock.elapsedRealtime();
            String text = best(partial);
            if (text == null || now - lastPartial < PARTIAL_EVERY_MS) return;
            lastPartial = now;
            reply(start.session, 0, text);
        }

        @Override
        public void onResults(Bundle results) {
            if (!mine()) return;
            String text = best(results);
            reply(start.session, Protocol.VOICE_TEXT_FINAL, text == null ? "" : text);
            finish();
            current = null;
        }

        @Override
        public void onError(int error) {
            if (!mine()) return;
            String code = errorCode(error);
            // The on-device recognizer may lack the language or a model: the
            // phone's default recognizer hears the same words again.
            if (onDevice && !retried && ("language".equals(code) || "unavailable".equals(code))) {
                retried = true;
                if (writer != null) writer.offer(EOF);
                writer = null;
                SpeechRecognizer old = recognizer;
                recognizer = null;
                if (old != null) old.destroy();
                if (SpeechRecognizer.isRecognitionAvailable(context) && listen(false)) return;
            }
            reply(start.session, Protocol.VOICE_TEXT_ERROR, code);
            finish();
            current = null;
        }
    }

    static String best(Bundle b) {
        if (b == null) return null;
        ArrayList<String> list = b.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
        return list == null || list.isEmpty() ? null : list.get(0);
    }

    static String errorCode(int error) {
        switch (error) {
            case SpeechRecognizer.ERROR_NO_MATCH:
                return "no-match";
            case SpeechRecognizer.ERROR_SPEECH_TIMEOUT:
                return "speech-timeout";
            case SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS:
                return "permission";
            case SpeechRecognizer.ERROR_RECOGNIZER_BUSY:
                return "busy";
            case 12: // ERROR_LANGUAGE_NOT_SUPPORTED (API 31)
            case 13: // ERROR_LANGUAGE_UNAVAILABLE (API 31)
                return "language";
            default:
                return "unavailable";
        }
    }

    /** Writes PCM into the recognizer's pipe on its own thread, so a slow reader never blocks the link. */
    private static final class Writer extends Thread {
        private final LinkedBlockingQueue<short[]> queue = new LinkedBlockingQueue<>();
        private final ParcelFileDescriptor fd;

        Writer(ParcelFileDescriptor fd) {
            super("voice-pipe");
            this.fd = fd;
            setDaemon(true);
        }

        void offer(short[] block) {
            queue.offer(block);
        }

        @Override
        public void run() {
            try (FileOutputStream out = new ParcelFileDescriptor.AutoCloseOutputStream(fd)) {
                while (true) {
                    short[] block = queue.take();
                    if (block == EOF) return;
                    ByteBuffer b = ByteBuffer.allocate(block.length * 2).order(ByteOrder.LITTLE_ENDIAN);
                    b.asShortBuffer().put(block);
                    out.write(b.array());
                }
            } catch (IOException | InterruptedException ignored) {
                // the recognizer went away; the session reports it
            }
        }
    }
}
