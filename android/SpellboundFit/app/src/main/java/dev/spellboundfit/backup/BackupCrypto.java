package dev.spellboundfit.backup;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.util.Arrays;
import java.util.zip.GZIPInputStream;
import java.util.zip.GZIPOutputStream;
import javax.crypto.Cipher;
import javax.crypto.SecretKeyFactory;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.PBEKeySpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * The file a backup is written to. The app's own secrets are sealed under
 * Android Keystore keys that go away with the app, so a backup carries them
 * in the clear inside this envelope instead, sealed under a passphrase:
 *
 * <pre>
 *   "SBFBACK1"  8 bytes
 *   salt        16 bytes
 *   iterations  u32, big-endian (PBKDF2-HMAC-SHA256)
 *   nonce       12 bytes
 *   AES-256-GCM of the gzip'd content, the 40 bytes above as associated data
 * </pre>
 *
 * Pure Java, so the host self-test runs it.
 */
public final class BackupCrypto {
    static final byte[] MAGIC = "SBFBACK1".getBytes(StandardCharsets.US_ASCII);
    public static final int MIN_PASSPHRASE = 8;
    static final int ITERATIONS = 600_000;
    /** Files asking for more work than this are not ours (or would hang the phone). */
    static final int MAX_ITERATIONS = 10_000_000;
    static final int SALT = 16, NONCE = 12, TAG_BITS = 128;
    static final int HEADER = 8 + SALT + 4 + NONCE;
    /** A backup is a few megabytes at most; refuse anything that inflates past this. */
    static final int MAX_PLAIN = 64 << 20;

    private BackupCrypto() {}

    /** Thrown when the passphrase is wrong or the file was changed. */
    public static final class WrongPassphrase extends GeneralSecurityException {
        private static final long serialVersionUID = 1L;

        WrongPassphrase() { super("wrong passphrase or damaged file"); }
    }

    public static byte[] seal(byte[] content, char[] passphrase) throws GeneralSecurityException, IOException {
        return seal(content, passphrase, ITERATIONS);
    }

    static byte[] seal(byte[] content, char[] passphrase, int iterations) throws GeneralSecurityException, IOException {
        if (passphrase.length < MIN_PASSPHRASE) throw new GeneralSecurityException("passphrase too short");
        SecureRandom random = new SecureRandom();
        byte[] salt = new byte[SALT], nonce = new byte[NONCE];
        random.nextBytes(salt);
        random.nextBytes(nonce);
        ByteBuffer header = ByteBuffer.allocate(HEADER);
        header.put(MAGIC).put(salt).putInt(iterations).put(nonce);
        byte[] zipped = gzip(content);
        byte[] key = derive(passphrase, salt, iterations);
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(TAG_BITS, nonce));
            cipher.updateAAD(header.array());
            byte[] sealed = cipher.doFinal(zipped);
            byte[] out = Arrays.copyOf(header.array(), HEADER + sealed.length);
            System.arraycopy(sealed, 0, out, HEADER, sealed.length);
            return out;
        } finally {
            Arrays.fill(key, (byte) 0);
            Arrays.fill(zipped, (byte) 0);
        }
    }

    /** Whether the bytes start like a backup (to tell a wrong file from a wrong passphrase). */
    public static boolean looksLikeBackup(byte[] file) {
        return file != null && file.length > HEADER + TAG_BITS / 8
                && Arrays.equals(Arrays.copyOf(file, MAGIC.length), MAGIC);
    }

    public static byte[] open(byte[] file, char[] passphrase) throws GeneralSecurityException, IOException {
        if (!looksLikeBackup(file)) throw new GeneralSecurityException("not a SpellboundFit backup");
        ByteBuffer in = ByteBuffer.wrap(file);
        in.position(MAGIC.length);
        byte[] salt = new byte[SALT], nonce = new byte[NONCE];
        in.get(salt);
        int iterations = in.getInt();
        in.get(nonce);
        if (iterations < 10_000 || iterations > MAX_ITERATIONS) throw new GeneralSecurityException("not a SpellboundFit backup");
        byte[] key = derive(passphrase, salt, iterations);
        byte[] zipped;
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(TAG_BITS, nonce));
            cipher.updateAAD(file, 0, HEADER);
            zipped = cipher.doFinal(file, HEADER, file.length - HEADER);
        } catch (javax.crypto.AEADBadTagException bad) {
            throw new WrongPassphrase();
        } finally {
            Arrays.fill(key, (byte) 0);
        }
        try {
            return gunzip(zipped);
        } finally {
            Arrays.fill(zipped, (byte) 0);
        }
    }

    private static byte[] derive(char[] passphrase, byte[] salt, int iterations) throws GeneralSecurityException {
        PBEKeySpec spec = new PBEKeySpec(passphrase, salt, iterations, 256);
        try {
            return SecretKeyFactory.getInstance("PBKDF2WithHmacSHA256").generateSecret(spec).getEncoded();
        } finally {
            spec.clearPassword();
        }
    }

    private static byte[] gzip(byte[] data) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        try (GZIPOutputStream zip = new GZIPOutputStream(out)) {
            zip.write(data);
        }
        return out.toByteArray();
    }

    private static byte[] gunzip(byte[] data) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        try (InputStream zip = new GZIPInputStream(new ByteArrayInputStream(data))) {
            byte[] buf = new byte[8192];
            for (int n; (n = zip.read(buf)) > 0; ) {
                if (out.size() + n > MAX_PLAIN) throw new IOException("backup too large");
                out.write(buf, 0, n);
            }
        }
        return out.toByteArray();
    }
}
