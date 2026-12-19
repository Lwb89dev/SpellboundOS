package dev.spellboundfit.health;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import dev.spellboundfit.protocol.Protocol;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.GeneralSecurityException;
import java.security.KeyStore;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Set;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/**
 * The phone's copy of the watch's health history: heart rate and steps. It is
 * personal data, so it lives only in one file sealed with AES-256-GCM under a key
 * that Android Keystore keeps and never hands out. The file is excluded from
 * backups (allowBackup=false) and is not shared with any other app.
 */
public final class HealthStore {
    private static final String ALIAS = "dev.spellboundfit.health.aes";
    private static final byte[] AAD = "dev.spellboundfit.health:1".getBytes(StandardCharsets.US_ASCII);
    private static final int MAGIC = 0x31484253; // "SBH1"
    private static final byte VERSION = 1;
    private static final int NONCE = 12;
    private static final int TAG_BITS = 128;
    private static final int RECORD = 7;

    private static HealthStore instance;

    private final File file;
    private long[] times = new long[0];
    private byte[] kinds = new byte[0];
    private int[] values = new int[0];
    private int size;
    private final Set<Long> seen = new HashSet<>();
    /** Number of the next record to ask the watch for. */
    private long cursor;
    private boolean loaded;
    private boolean dirty;
    /** What went wrong last; the screen picks the words, so this class needs no resources. */
    public static final int ERROR_NONE = 0, ERROR_SAVE = 1, ERROR_UNREADABLE = 2;

    private int error;

    private HealthStore(Context context) {
        File dir = new File(context.getApplicationContext().getFilesDir(), "health");
        file = new File(dir, "history.sealed");
    }

    public static synchronized HealthStore get(Context context) {
        if (instance == null) instance = new HealthStore(context);
        return instance;
    }

    /** A view of the records, oldest first as received. */
    public static final class Snapshot {
        public final long[] times;
        public final byte[] kinds;
        public final int[] values;
        public final int size;

        public Snapshot(long[] times, byte[] kinds, int[] values, int size) {
            this.times = times;
            this.kinds = kinds;
            this.values = values;
            this.size = size;
        }
    }

    public synchronized Snapshot snapshot() {
        load();
        return new Snapshot(Arrays.copyOf(times, size), Arrays.copyOf(kinds, size), Arrays.copyOf(values, size), size);
    }

    public synchronized long cursor() {
        load();
        return cursor;
    }

    public synchronized int error() {
        return error;
    }

    public synchronized int size() {
        load();
        return size;
    }

    /**
     * Adds one reply from the watch. Returns the next record number to ask for,
     * or -1 when the watch's numbers went backwards (it lost its file): the
     * caller then asks again from 0 and duplicates are dropped here.
     */
    public synchronized long add(Protocol.HealthBatch batch) {
        load();
        if (batch.total < cursor) {
            cursor = 0;
            dirty = true;
            return -1;
        }
        for (int i = 0; i < batch.count(); i++) {
            int kind = batch.kinds[i];
            if (kind != Protocol.HEALTH_KIND_HEART_RATE && kind != Protocol.HEALTH_KIND_STEPS) continue;
            if (kind == Protocol.HEALTH_KIND_HEART_RATE && (batch.values[i] < 25 || batch.values[i] > 240)) continue;
            put(batch.times[i], kind, batch.values[i]);
        }
        cursor = batch.first + batch.count();
        dirty = true;
        return cursor;
    }

    private void put(long time, int kind, int value) {
        long key = (time << 24) | ((long) kind << 16) | (value & 0xFFFF);
        if (!seen.add(key)) return;
        if (size == times.length) {
            int grown = Math.max(256, size * 2);
            times = Arrays.copyOf(times, grown);
            kinds = Arrays.copyOf(kinds, grown);
            values = Arrays.copyOf(values, grown);
        }
        times[size] = time;
        kinds[size] = (byte) kind;
        values[size] = value;
        size++;
    }

    /** Writes the sealed file if anything changed. Call off the main thread. */
    public synchronized void save() {
        if (!loaded || !dirty) return;
        ByteBuffer plain = ByteBuffer.allocate(4 + 8 + 4 + size * RECORD).order(ByteOrder.LITTLE_ENDIAN);
        plain.putInt(MAGIC).putLong(cursor).putInt(size);
        for (int i = 0; i < size; i++) {
            plain.putInt((int) times[i]).put(kinds[i]).putShort((short) values[i]);
        }
        byte[] data = plain.array();
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key(true));
            cipher.updateAAD(AAD);
            byte[] sealed = cipher.doFinal(data);
            byte[] nonce = cipher.getIV();
            if (nonce.length != NONCE) throw new GeneralSecurityException("Unexpected GCM nonce");
            File dir = file.getParentFile();
            if (dir != null && !dir.isDirectory() && !dir.mkdirs()) throw new IOException("No health directory");
            File tmp = new File(file.getPath() + ".tmp");
            try (FileOutputStream out = new FileOutputStream(tmp)) {
                out.write(VERSION);
                out.write(nonce);
                out.write(sealed);
                out.getFD().sync();
            }
            if (!tmp.renameTo(file)) throw new IOException("Could not replace the health file");
            dirty = false;
            error = ERROR_NONE;
        } catch (GeneralSecurityException | IOException failure) {
            error = ERROR_SAVE;
        } finally {
            Arrays.fill(data, (byte) 0);
        }
    }

    /**
     * Replaces every record with those of a backup and seals them under this
     * phone's key. Call off the main thread.
     */
    public synchronized void restore(long savedCursor, long[] restoredTimes, byte[] restoredKinds, int[] restoredValues, int count) {
        times = new long[0];
        kinds = new byte[0];
        values = new int[0];
        size = 0;
        seen.clear();
        loaded = true;
        error = ERROR_NONE;
        for (int i = 0; i < count; i++) {
            int kind = restoredKinds[i];
            if (kind != Protocol.HEALTH_KIND_HEART_RATE && kind != Protocol.HEALTH_KIND_STEPS) continue;
            if (restoredTimes[i] < 0 || restoredTimes[i] > 0xFFFFFFFFL || restoredValues[i] < 0 || restoredValues[i] > 0xFFFF) continue;
            put(restoredTimes[i], kind, restoredValues[i]);
        }
        cursor = Math.max(0, savedCursor);
        dirty = true;
        save();
    }

    /** Deletes every record and the key; the next sync starts over from the watch. */
    public synchronized void wipe() {
        times = new long[0];
        kinds = new byte[0];
        values = new int[0];
        size = 0;
        seen.clear();
        cursor = 0;
        dirty = false;
        loaded = true;
        //noinspection ResultOfMethodCallIgnored
        file.delete();
        try {
            KeyStore store = KeyStore.getInstance("AndroidKeyStore");
            store.load(null);
            store.deleteEntry(ALIAS);
        } catch (GeneralSecurityException | IOException ignored) {
            // The file is gone; a stale key seals nothing.
        }
    }

    private void load() {
        if (loaded) return;
        loaded = true;
        if (!file.exists()) return;
        byte[] plain = null;
        try {
            byte[] envelope = Files.readAllBytes(file.toPath());
            if (envelope.length < 1 + NONCE + TAG_BITS / 8 || envelope[0] != VERSION) {
                throw new GeneralSecurityException("Unknown health file");
            }
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, key(false), new GCMParameterSpec(TAG_BITS, envelope, 1, NONCE));
            cipher.updateAAD(AAD);
            plain = cipher.doFinal(envelope, 1 + NONCE, envelope.length - 1 - NONCE);
            ByteBuffer in = ByteBuffer.wrap(plain).order(ByteOrder.LITTLE_ENDIAN);
            if (in.getInt() != MAGIC) throw new GeneralSecurityException("Bad health file");
            long savedCursor = in.getLong();
            int count = in.getInt();
            if (count < 0 || in.remaining() != count * RECORD) throw new GeneralSecurityException("Bad health file size");
            for (int i = 0; i < count; i++) {
                long time = in.getInt() & 0xFFFFFFFFL;
                int kind = in.get();
                int value = in.getShort() & 0xFFFF;
                put(time, kind, value);
            }
            cursor = savedCursor;
        } catch (GeneralSecurityException | IOException | RuntimeException failure) {
            error = ERROR_UNREADABLE;
            size = 0;
            seen.clear();
            cursor = 0;
        } finally {
            if (plain != null) Arrays.fill(plain, (byte) 0);
        }
    }

    private static SecretKey key(boolean create) throws GeneralSecurityException, IOException {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        SecretKey key = (SecretKey) store.getKey(ALIAS, null);
        if (key != null) return key;
        if (!create) throw new GeneralSecurityException("Health key unavailable");
        KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(ALIAS,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build());
        return generator.generateKey();
    }
}
