package dev.spellboundfit.protocol;

import java.math.BigInteger;
import java.security.SecureRandom;
import java.util.Arrays;

/**
 * Pure-Java RFC 7748 X25519 scalar multiplication on Curve25519.
 * Works identically on every Android API level (26..35+) and desktop JVM
 * with zero external dependencies and matches Go crypto/ecdh.X25519() byte-for-byte.
 */
public final class X25519 {
    private static final BigInteger P = BigInteger.ONE.shiftLeft(255).subtract(BigInteger.valueOf(19));
    private static final BigInteger A24 = BigInteger.valueOf(121665);
    private static final BigInteger P_MINUS_2 = P.subtract(BigInteger.TWO);
    private static final byte[] BASE_POINT = new byte[32];

    static {
        BASE_POINT[0] = 9;
    }

    private X25519() {}

    public static byte[] generatePrivateKey() {
        byte[] priv = new byte[32];
        new SecureRandom().nextBytes(priv);
        clamp(priv);
        return priv;
    }

    public static byte[] publicFromPrivate(byte[] privateKey) {
        return scalarMult(privateKey, BASE_POINT);
    }

    public static byte[] scalarMult(byte[] scalarIn, byte[] uIn) {
        if (scalarIn == null || scalarIn.length != 32 || uIn == null || uIn.length != 32) {
            throw new IllegalArgumentException("X25519 inputs must be 32 bytes");
        }
        byte[] k = Arrays.copyOf(scalarIn, 32);
        clamp(k);

        byte[] uBytes = Arrays.copyOf(uIn, 32);
        uBytes[31] &= 0x7F; // RFC 7748 Section 5: mask most significant bit
        BigInteger u = decodeLittleEndian(uBytes).mod(P);

        BigInteger x1 = u;
        BigInteger x2 = BigInteger.ONE;
        BigInteger z2 = BigInteger.ZERO;
        BigInteger x3 = u;
        BigInteger z3 = BigInteger.ONE;
        int swap = 0;

        for (int t = 254; t >= 0; t--) {
            int kt = (k[t >>> 3] >>> (t & 7)) & 1;
            swap ^= kt;
            if (swap != 0) {
                BigInteger tmp = x2; x2 = x3; x3 = tmp;
                tmp = z2; z2 = z3; z3 = tmp;
            }
            swap = kt;

            BigInteger a = x2.add(z2).mod(P);
            BigInteger aa = a.multiply(a).mod(P);
            BigInteger b = x2.subtract(z2).mod(P);
            BigInteger bb = b.multiply(b).mod(P);
            BigInteger e = aa.subtract(bb).mod(P);
            BigInteger c = x3.add(z3).mod(P);
            BigInteger d = x3.subtract(z3).mod(P);
            BigInteger da = d.multiply(a).mod(P);
            BigInteger cb = c.multiply(b).mod(P);

            BigInteger x3Sum = da.add(cb).mod(P);
            x3 = x3Sum.multiply(x3Sum).mod(P);
            BigInteger z3Diff = da.subtract(cb).mod(P);
            z3 = x1.multiply(z3Diff.multiply(z3Diff).mod(P)).mod(P);
            x2 = aa.multiply(bb).mod(P);
            z2 = e.multiply(aa.add(A24.multiply(e)).mod(P)).mod(P);
        }
        if (swap != 0) {
            BigInteger tmp = x2; x2 = x3; x3 = tmp;
            tmp = z2; z2 = z3; z3 = tmp;
        }
        BigInteger result = x2.multiply(z2.modPow(P_MINUS_2, P)).mod(P);
        return encodeLittleEndian(result);
    }

    public static boolean isAllZero(byte[] bytes) {
        int acc = 0;
        for (byte b : bytes) {
            acc |= b & 0xFF;
        }
        return acc == 0;
    }

    private static void clamp(byte[] k) {
        k[0] &= (byte) 248;
        k[31] &= 127;
        k[31] |= 64;
    }

    private static BigInteger decodeLittleEndian(byte[] b) {
        byte[] be = new byte[b.length + 1];
        for (int i = 0; i < b.length; i++) {
            be[b.length - i] = b[i];
        }
        return new BigInteger(be);
    }

    private static byte[] encodeLittleEndian(BigInteger v) {
        byte[] be = v.toByteArray();
        byte[] out = new byte[32];
        for (int i = 0; i < 32; i++) {
            int idx = be.length - 1 - i;
            out[i] = idx >= 0 ? be[idx] : 0;
        }
        return out;
    }
}
