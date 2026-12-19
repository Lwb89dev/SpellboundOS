package dev.spellboundfit.nostr;

import dev.spellboundfit.R;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.net.Uri;
import android.os.SystemClock;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyStore;
import java.util.Arrays;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** Phone-only Nostr identity and explicit local signature check. */
public final class NostrIdentity {
    public static final int AMBER_LOGIN = 1101;
    public static final int AMBER_SIGN = 1102;
    private static final String AMBER = "com.greenart7c3.nostrsigner";
    private static final String ALIAS = "spellboundfit.nostr.identity";
    /** Public relays that keep profiles. They are asked only while the Nostr page is open. */
    private static final String[] PROFILE_RELAYS =
            {"wss://purplepag.es", "wss://relay.damus.io", "wss://nos.lol"};
    private static final long NAME_AGE = 24 * 60 * 60 * 1000L;
    private static final long NAME_RETRY = 60 * 1000L;
    private static final AtomicLong NEXT_CALL = new AtomicLong();

    static {
        System.loadLibrary("spellbound_nostr");
    }

    private final Activity activity;
    private final SharedPreferences store;
    private final Runnable changed;
    private final Consumer<String> message;
    private final Consumer<String> authorize;
    private volatile long activeCall;
    private boolean closed;
    private String nameAsked = "";          // the key last asked for, and when
    private long nameAskedAt;
    private boolean nameLoading;
    private boolean signatureConfirmed;
    private String pendingAmberEvent;

    public NostrIdentity(Activity activity, Runnable changed, Consumer<String> message,
                         Consumer<String> authorize, String pendingAmberEvent) {
        this.activity = activity;
        this.changed = changed;
        this.message = message;
        this.authorize = authorize;
        this.pendingAmberEvent = pendingAmberEvent;
        store = activity.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    private native byte[] process(long id, byte[] request);
    private native void cancel(long id);

    @SuppressWarnings("unused") // Invoked on the native worker by the JNI bridge.
    private boolean isCallActive(long id) { return id < 0 || activeCall == id; }

    @SuppressWarnings("unused") // Invoked on the native worker by the JNI bridge.
    private void onSignerAuthorization(long id, String url) {
        activity.runOnUiThread(() -> {
            if (!closed && id != 0 && activeCall == id) authorize.accept(url);
        });
    }

    public String method() { return store.getString("method", ""); }
    public String npub() { return store.getString("npub", ""); }
    /** The name the account chose in its Nostr profile, empty while it is not known. */
    public String name() { return store.getString("name", ""); }
    /** The user name of the account, when it is not the same as {@link #name()}. */
    public String handle() { return store.getString("handle", ""); }
    public boolean nameLoading() { return nameLoading; }
    public boolean busy() { return activeCall != 0; }
    public boolean signatureConfirmed() { return signatureConfirmed; }
    public String pendingAmberEvent() { return pendingAmberEvent; }

    public void loginAmber() {
        Intent request = amberIntent("get_public_key", "");
        request.putExtra("permissions", "[]");
        launchAmber(request, AMBER_LOGIN);
    }

    private Intent amberIntent(String type, String payload) {
        return new Intent(Intent.ACTION_VIEW, Uri.parse("nostrsigner:" + payload))
                .setPackage(AMBER).putExtra("type", type);
    }

    private void launchAmber(Intent intent, int code) {
        try {
            activity.startActivityForResult(intent, code);
        } catch (ActivityNotFoundException | SecurityException error) {
            pendingAmberEvent = null;
            message.accept(activity.getString(R.string.id_no_amber));
        }
    }

    public void onActivityResult(int requestCode, int resultCode, Intent data) {
        if (requestCode != AMBER_LOGIN && requestCode != AMBER_SIGN) return;
        String draft = pendingAmberEvent;
        pendingAmberEvent = null;
        if (resultCode != Activity.RESULT_OK || data == null || data.getBooleanExtra("rejected", false)) {
            message.accept(activity.getString(R.string.id_amber_cancelled));
            return;
        }
        if (requestCode == AMBER_LOGIN) {
            String result = data.getStringExtra("result");
            if (result == null || result.trim().isEmpty()) result = data.getStringExtra("signature");
            login("amber", result == null ? "" : result);
        } else if (draft != null) {
            String signed = data.getStringExtra("event");
            if (signed == null || signed.trim().isEmpty()) signed = data.getStringExtra("result");
            submit(json("operation", "verify", "event", draft, "value", signed),
                    this::signatureResult, activity.getString(R.string.id_amber_mismatch));
        }
    }

    public void login(String method, String value) {
        String operation = "bunker".equals(method) ? "connect" : "nsec".equals(method) ? "secret" : "public";
        submit(json("operation", operation, "value", value), reply -> {
            String protectedValue = switch (method) {
                case "bunker" -> reply.getJSONObject("session").toString();
                case "nsec" -> value.trim();
                default -> "";
            };
            save(method, reply.getString("pubkey"), reply.getString("npub"), protectedValue);
            signatureConfirmed = false;
            message.accept(activity.getString(R.string.id_linked));
        }, switch (method) {
            case "bunker" -> activity.getString(R.string.id_bunker_failed);
            case "nsec" -> activity.getString(R.string.id_bad_nsec);
            default -> activity.getString(R.string.id_bad_npub);
        });
    }

    public void checkSignature() {
        if (busy() || method().isEmpty() || "npub".equals(method())) return;
        signatureConfirmed = false;
        JSONObject draft = json("pubkey", store.getString("pubkey", ""), "kind", 20000,
                "created_at", System.currentTimeMillis() / 1000L, "tags", new JSONArray(),
                "content", "SpellboundFit local check " + UUID.randomUUID());
        if ("amber".equals(method())) {
            pendingAmberEvent = draft.toString();
            launchAmber(amberIntent("sign_event", draft.toString())
                    .putExtra("current_user", draft.optString("pubkey")), AMBER_SIGN);
            return;
        }
        try {
            String secret = decrypt();
            JSONObject request = "nsec".equals(method())
                    ? json("operation", "sign_local", "event", draft.toString(), "value", secret)
                    : json("operation", "sign_remote", "event", draft.toString(), "session", new JSONObject(secret));
            submit(request, this::signatureResult, activity.getString(R.string.id_sign_failed));
        } catch (Exception error) {
            message.accept(activity.getString(R.string.id_unreadable));
        }
    }

    private void signatureResult(JSONObject reply) throws JSONException {
        reply.getString("event");
        signatureConfirmed = true;
        message.accept(activity.getString(R.string.id_verified));
    }

    /**
     * A question to the native code that needs no key of the owner: the store of
     * watch apps, a public profile. It blocks, so never call it on the main thread. Null if it could not be asked.
     */
    public JSONObject ask(JSONObject request) {
        byte[] output = process(-NEXT_CALL.incrementAndGet(), request.toString().getBytes(StandardCharsets.UTF_8));
        try {
            return output == null ? null : new JSONObject(new String(output, StandardCharsets.UTF_8));
        } catch (JSONException broken) {
            return null;
        }
    }

    /** Looks up the name of the account, at most once a day; {@code changed} runs when it is known. */
    public void refreshName() {
        String pubkey = store.getString("pubkey", "");
        long now = System.currentTimeMillis();
        long age = now - store.getLong("name_at", 0);
        boolean justAsked = pubkey.equals(nameAsked) && SystemClock.elapsedRealtime() - nameAskedAt < NAME_RETRY;
        if (closed || nameLoading || pubkey.isEmpty() || justAsked || age >= 0 && age < NAME_AGE) return;
        nameLoading = true;
        nameAsked = pubkey;
        nameAskedAt = SystemClock.elapsedRealtime();
        JSONObject question = json("operation", "profile", "value", pubkey,
                "relays", new JSONArray(Arrays.asList(PROFILE_RELAYS)));
        new Thread(() -> {
            JSONObject reply = ask(question);
            JSONObject profile = reply == null ? null : reply.optJSONObject("profile");
            activity.runOnUiThread(() -> {
                nameLoading = false;
                if (closed) return;
                // The owner may have left or changed identity meanwhile.
                if (profile != null && pubkey.equals(store.getString("pubkey", ""))) {
                    SharedPreferences.Editor edit = store.edit().putLong("name_at", now);
                    String found = profile.optString("name");
                    if (!found.isEmpty()) edit.putString("name", found).putString("handle", profile.optString("handle"));
                    edit.apply();
                }
                changed.run();
            });
        }, "nostr-profile").start();
    }

    private interface Result { void accept(JSONObject reply) throws Exception; }

    private void submit(JSONObject request, Result result, String failure) {
        if (busy() || closed) return;
        long id = NEXT_CALL.incrementAndGet();
        activeCall = id;
        changed.run();
        byte[] raw = request.toString().getBytes(StandardCharsets.UTF_8);
        new Thread(() -> {
            JSONObject parsed = null;
            try {
                byte[] output = process(id, raw);
                if (output != null) {
                    try {
                        parsed = new JSONObject(new String(output, StandardCharsets.UTF_8));
                    } finally {
                        Arrays.fill(output, (byte) 0);
                    }
                }
            } catch (JSONException | RuntimeException error) {
                // A failed request never overwrites the active identity.
            } finally {
                Arrays.fill(raw, (byte) 0);
            }
            JSONObject reply = parsed;
            activity.runOnUiThread(() -> {
                if (closed || activeCall != id) return;
                activeCall = 0;
                try {
                    if (reply == null || reply.has("error")) message.accept(failure);
                    else result.accept(reply);
                } catch (Exception error) {
                    message.accept(activity.getString(R.string.id_io_failed));
                }
                changed.run();
            });
        }, "spellbound-nostr").start();
    }

    public void cancelActive() {
        long id = activeCall;
        activeCall = 0;
        if (id != 0) cancel(id);
        if (!closed) changed.run();
    }

    public void close() {
        closed = true;
        cancelActive();
    }

    public void logout() {
        signatureConfirmed = false;
        cancelActive();
        try {
            if (!store.edit().clear().commit()) throw new GeneralSecurityException("identity write failed");
            keystore().deleteEntry(ALIAS);
            message.accept(activity.getString(R.string.id_removed));
        } catch (Exception error) {
            message.accept(activity.getString(R.string.id_remove_failed));
        }
        changed.run();
    }

    private void save(String method, String pubkey, String npub, String secured) throws Exception {
        SharedPreferences.Editor edit = store.edit().clear().putString("method", method)
                .putString("pubkey", pubkey).putString("npub", npub);
        seal(edit, method, pubkey, secured);
        if (!edit.commit()) throw new GeneralSecurityException("identity write failed");
    }

    /** The preferences file of the identity. */
    public static final String PREFS = "nostr_identity";
    /** Its fields that only this phone's Keystore can open. */
    public static final String[] SEALED_FIELDS = {"iv", "ciphertext"};

    /** The secret the identity keeps (an nsec or a bunker session), for a backup; empty when none. */
    public static String exportSecret(Context context) throws Exception {
        SharedPreferences store = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        if (!store.contains("ciphertext")) return "";
        return unseal(store);
    }

    /** Seals a secret from a backup under this phone's key; method and pubkey are already written. */
    public static void importSecret(Context context, String secret) throws Exception {
        if (secret == null || secret.isEmpty()) return;
        SharedPreferences store = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        SharedPreferences.Editor edit = store.edit();
        seal(edit, store.getString("method", ""), store.getString("pubkey", ""), secret);
        if (!edit.commit()) throw new GeneralSecurityException("identity write failed");
    }

    private static void seal(SharedPreferences.Editor edit, String method, String pubkey, String secured) throws Exception {
        if (!secured.isEmpty()) {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key(true));
            cipher.updateAAD((method + ":" + pubkey).getBytes(StandardCharsets.UTF_8));
            byte[] plaintext = secured.getBytes(StandardCharsets.UTF_8);
            try {
                edit.putString("iv", Base64.encodeToString(cipher.getIV(), Base64.NO_WRAP));
                edit.putString("ciphertext", Base64.encodeToString(cipher.doFinal(plaintext), Base64.NO_WRAP));
            } finally {
                Arrays.fill(plaintext, (byte) 0);
            }
        }
    }

    private String decrypt() throws Exception {
        return unseal(store);
    }

    private static String unseal(SharedPreferences store) throws Exception {
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key(false),
                new GCMParameterSpec(128, Base64.decode(store.getString("iv", ""), Base64.NO_WRAP)));
        cipher.updateAAD((store.getString("method", "") + ":" + store.getString("pubkey", "")).getBytes(StandardCharsets.UTF_8));
        byte[] bytes = cipher.doFinal(Base64.decode(store.getString("ciphertext", ""), Base64.NO_WRAP));
        try {
            return new String(bytes, StandardCharsets.UTF_8);
        } finally {
            Arrays.fill(bytes, (byte) 0);
        }
    }

    private static KeyStore keystore() throws Exception {
        KeyStore keys = KeyStore.getInstance("AndroidKeyStore");
        keys.load(null);
        return keys;
    }

    private static SecretKey key(boolean create) throws Exception {
        KeyStore keys = keystore();
        SecretKey existing = (SecretKey) keys.getKey(ALIAS, null);
        if (existing != null || !create) return existing;
        KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(ALIAS,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        return generator.generateKey();
    }

    private static JSONObject json(Object... fields) {
        JSONObject out = new JSONObject();
        try {
            for (int i = 0; i < fields.length; i += 2) out.put((String) fields[i], fields[i + 1]);
        } catch (JSONException error) {
            throw new IllegalArgumentException(error);
        }
        return out;
    }
}
