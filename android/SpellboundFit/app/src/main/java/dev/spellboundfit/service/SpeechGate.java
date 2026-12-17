package dev.spellboundfit.service;

import java.util.Arrays;

/**
 * Tells speech from a silent or steady recording. A recognizer may
 * write something anyway: for a quiet room it makes up a word, or a whole sentence.
 */
public final class SpeechGate {
    private static final int BLOCK = 1600; // 100 ms at 16 kHz
    /** How far the loudest tenth of the blocks must stand out from the quietest fifth. */
    private static final double RATIO = 2.5;
    private static final double MIN_RMS = 60;

    private SpeechGate() {}

    public static boolean hasSpeech(short[] pcm) {
        int n = pcm.length / BLOCK;
        if (n < 3) return false;
        double[] rms = new double[n];
        for (int b = 0; b < n; b++) {
            double mean = 0;
            for (int i = 0; i < BLOCK; i++) mean += pcm[b * BLOCK + i];
            mean /= BLOCK; // the microphone has an offset that settles in a second or two
            double sum = 0;
            for (int i = 0; i < BLOCK; i++) {
                double v = pcm[b * BLOCK + i] - mean;
                sum += v * v;
            }
            rms[b] = Math.sqrt(sum / BLOCK);
        }
        Arrays.sort(rms);
        double loud = rms[n - 1 - n / 10];
        return loud >= MIN_RMS && loud >= RATIO * rms[n / 5];
    }
}
