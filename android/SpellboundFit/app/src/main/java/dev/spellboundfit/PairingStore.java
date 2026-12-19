package dev.spellboundfit;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyStore;
import java.util.Arrays;
import java.util.Locale;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

public final class PairingStore {
    private static final String ALIAS = "dev.spellboundfit.pairing.aes";
    private static final String SEALED_KEY = "pairing_sealed";
    private static final String LEGACY_KEY = "psk_hex";
    /** The preferences file, and its fields that only this phone's Keystore can open. */
    static final String PREFS = "spellboundfit_prefs";
    static final String[] SEALED_FIELDS = {SEALED_KEY, LEGACY_KEY};
    private static final String ADDRESS = "watch_mac";
    private static final int NONCE_SIZE = 12;
    private static final int TAG_BITS = 128;
    private static final byte VERSION = 1;
    private static final String DEMO_KEY =
            "404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f";

    private final SharedPreferences preferences;

    public PairingStore(Context context) {
        preferences = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    public String address() {
        return preferences.getString(ADDRESS, "");
    }

    public boolean hasPairing() {
        return preferences.contains(SEALED_KEY);
    }

    void migrate() throws GeneralSecurityException, IOException {
        String old = preferences.getString(LEGACY_KEY, null);
        if (old == null) return;
        if (!hasPairing() && !address().isEmpty()) {
            byte[] key = null;
            try {
                key = parse(old);
            } catch (IllegalArgumentException ignored) {
                // Legacy defaults and malformed values cannot authenticate a device.
            }
            if (key != null) {
                try {
                    save(address(), key);
                } catch (GeneralSecurityException | IOException error) {
                    commit(preferences.edit().remove(LEGACY_KEY));
                    throw error;
                } finally {
                    Arrays.fill(key, (byte) 0);
                }
                return;
            }
        }
        commit(preferences.edit().remove(LEGACY_KEY));
    }

    void save(String address, byte[] psk) throws GeneralSecurityException, IOException {
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        KeyStore store = keyStore();
        SecretKey key = (SecretKey) store.getKey(ALIAS, null);
        if (key == null) {
            KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
            generator.init(new KeyGenParameterSpec.Builder(ALIAS,
                    KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                    .setKeySize(256)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                    .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                    .build());
            key = generator.generateKey();
        }
        cipher.init(Cipher.ENCRYPT_MODE, key);
        cipher.updateAAD(aad(address));
        byte[] ciphertext = cipher.doFinal(psk);
        byte[] nonce = cipher.getIV();
        if (nonce.length != NONCE_SIZE) throw new GeneralSecurityException("Unexpected GCM nonce");
        byte[] envelope = new byte[1 + NONCE_SIZE + ciphertext.length];
        envelope[0] = VERSION;
        System.arraycopy(nonce, 0, envelope, 1, NONCE_SIZE);
        System.arraycopy(ciphertext, 0, envelope, 1 + NONCE_SIZE, ciphertext.length);
        commit(preferences.edit().putString(ADDRESS, address)
                .putString(SEALED_KEY, Base64.encodeToString(envelope, Base64.NO_WRAP))
                .remove(LEGACY_KEY));
    }

    /**
     * The watch answered at a new address and proved it holds the key: bind the
     * stored key to that address. The sealed record authenticates the address,
     * so it is unsealed and sealed again rather than the address edited.
     */
    public void rebind(String newAddress) throws GeneralSecurityException, IOException {
        String normal = dev.spellboundfit.ble.WatchLocator.normalize(newAddress);
        if (normal == null) throw new IllegalArgumentException("Not a Bluetooth address");
        byte[] key = load();
        if (key == null) throw new GeneralSecurityException("No pairing to move");
        try {
            save(normal, key);
        } finally {
            Arrays.fill(key, (byte) 0);
        }
    }

    public byte[] load() throws GeneralSecurityException, IOException {
        String encoded = preferences.getString(SEALED_KEY, null);
        if (encoded == null) return null;
        byte[] envelope = Base64.decode(encoded, Base64.NO_WRAP);
        if (envelope.length != 1 + NONCE_SIZE + 32 + TAG_BITS / 8 || envelope[0] != VERSION) {
            throw new GeneralSecurityException("Invalid pairing record");
        }
        SecretKey key = (SecretKey) keyStore().getKey(ALIAS, null);
        if (key == null) throw new GeneralSecurityException("Pairing key unavailable");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG_BITS, envelope, 1, NONCE_SIZE));
        cipher.updateAAD(aad(address()));
        return cipher.doFinal(envelope, 1 + NONCE_SIZE, envelope.length - 1 - NONCE_SIZE);
    }

    void clear() throws GeneralSecurityException, IOException {
        keyStore().deleteEntry(ALIAS);
        commit(preferences.edit().remove(ADDRESS).remove(SEALED_KEY).remove(LEGACY_KEY));
    }

    static byte[] parse(String text) {
        String hex = text.trim().toLowerCase(Locale.ROOT);
        if (!hex.matches("[0-9a-f]{64}") || DEMO_KEY.equals(hex)) {
            throw new IllegalArgumentException("Expected a private 32-byte provisioning key");
        }
        byte[] key = new byte[32];
        for (int i = 0; i < key.length; i++) {
            key[i] = (byte) Integer.parseInt(hex.substring(i * 2, i * 2 + 2), 16);
        }
        return key;
    }

    private static byte[] aad(String address) {
        return (ALIAS + ":1:" + address).getBytes(StandardCharsets.US_ASCII);
    }

    private static KeyStore keyStore() throws GeneralSecurityException, IOException {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        return store;
    }

    private static void commit(SharedPreferences.Editor editor) throws IOException {
        if (!editor.commit()) throw new IOException("Unable to persist pairing");
    }
}
