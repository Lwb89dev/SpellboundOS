package dev.spellboundfit;

import android.app.LocaleManager;
import android.content.Context;
import android.content.SharedPreferences;
import android.os.Build;
import android.os.LocaleList;
import dev.spellboundfit.health.HealthStore;
import dev.spellboundfit.nostr.NostrIdentity;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Iterator;
import java.util.Map;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Everything the app keeps, gathered into one document and put back. Moving
 * from the debug-signed build to the release-signed one means uninstalling
 * the app, and with it the Android Keystore keys that seal the pairing, the
 * Nostr secret and the health history; a backup carries those in the clear
 * inside a passphrase-sealed file ({@link dev.spellboundfit.backup.BackupCrypto})
 * and seals them again under the new install's keys.
 *
 * Gathered: every SharedPreferences file of the app (whatever its name, so
 * settings added later are not forgotten), the pairing key and watch address,
 * the Nostr secret, the health history and the app's language. Left out: the
 * speech model (415 MB, downloaded again with one tap) and what Android itself
 * grants (permissions, notification access, the Bluetooth bond).
 */
final class DataBackup {
    static final String FORMAT = "spellboundfit-backup";
    static final int VERSION = 1;

    private DataBackup() {}

    /** What a backup holds, for the confirmation before it replaces anything. */
    static final class Summary {
        final long created;
        final int settings;
        final boolean pairing;
        final boolean nostr;
        final int healthRecords;

        Summary(long created, int settings, boolean pairing, boolean nostr, int healthRecords) {
            this.created = created;
            this.settings = settings;
            this.pairing = pairing;
            this.nostr = nostr;
            this.healthRecords = healthRecords;
        }
    }

    static byte[] collect(Context context) throws Exception {
        JSONObject root = new JSONObject();
        root.put("format", FORMAT).put("version", VERSION).put("created", System.currentTimeMillis());
        root.put("app_version", versionName(context));

        JSONObject prefs = new JSONObject();
        for (String name : prefsFiles(context)) {
            Set<String> skip = sealedFields(name);
            JSONObject entries = new JSONObject();
            for (Map.Entry<String, ?> entry : context.getSharedPreferences(name, Context.MODE_PRIVATE).getAll().entrySet()) {
                if (skip.contains(entry.getKey())) continue;
                JSONObject typed = typed(entry.getValue());
                if (typed != null) entries.put(entry.getKey(), typed);
            }
            prefs.put(name, entries);
        }
        root.put("prefs", prefs);

        PairingStore pairing = new PairingStore(context);
        if (pairing.hasPairing()) {
            byte[] key = pairing.load();
            if (key != null) {
                try {
                    root.put("pairing", new JSONObject().put("address", pairing.address()).put("key", hex(key)));
                } finally {
                    Arrays.fill(key, (byte) 0);
                }
            }
        }

        String secret = NostrIdentity.exportSecret(context);
        if (!secret.isEmpty()) root.put("nostr_secret", secret);

        HealthStore health = HealthStore.get(context);
        HealthStore.Snapshot snap = health.snapshot();
        JSONArray records = new JSONArray();
        for (int i = 0; i < snap.size; i++) {
            records.put(new JSONArray().put(snap.times[i]).put(snap.kinds[i]).put(snap.values[i]));
        }
        root.put("health", new JSONObject().put("cursor", health.cursor()).put("records", records));

        if (Build.VERSION.SDK_INT >= 33) {
            LocaleManager locales = context.getSystemService(LocaleManager.class);
            if (locales != null) root.put("locales", locales.getApplicationLocales().toLanguageTags());
        }
        return root.toString().getBytes(StandardCharsets.UTF_8);
    }

    static Summary summarize(byte[] content) throws JSONException {
        JSONObject root = parse(content);
        int settings = 0;
        JSONObject prefs = root.optJSONObject("prefs");
        if (prefs != null) {
            for (Iterator<String> it = prefs.keys(); it.hasNext(); ) {
                JSONObject file = prefs.optJSONObject(it.next());
                if (file != null) settings += file.length();
            }
        }
        boolean nostr = root.has("nostr_secret");
        JSONObject identity = prefs == null ? null : prefs.optJSONObject(NostrIdentity.PREFS);
        if (identity != null && identity.has("pubkey")) nostr = true;
        JSONObject health = root.optJSONObject("health");
        JSONArray records = health == null ? null : health.optJSONArray("records");
        return new Summary(root.optLong("created"), settings, root.has("pairing"), nostr,
                records == null ? 0 : records.length());
    }

    /** Replaces the app's data with a backup's. The link to the watch must be stopped first. */
    static void restore(Context context, byte[] content) throws Exception {
        JSONObject root = parse(content);

        JSONObject prefs = root.getJSONObject("prefs");
        Set<String> present = new HashSet<>(Arrays.asList(prefsFiles(context)));
        for (Iterator<String> names = prefs.keys(); names.hasNext(); ) {
            String name = names.next();
            if (!safeName(name)) continue;
            JSONObject entries = prefs.getJSONObject(name);
            SharedPreferences.Editor edit = context.getSharedPreferences(name, Context.MODE_PRIVATE).edit().clear();
            Set<String> skip = sealedFields(name);
            for (Iterator<String> keys = entries.keys(); keys.hasNext(); ) {
                String key = keys.next();
                if (!skip.contains(key)) put(edit, key, entries.getJSONObject(key));
            }
            if (!edit.commit()) throw new IllegalStateException("could not write " + name);
            present.remove(name);
        }
        // Files the backup did not have hold nothing the old install knew about.
        for (String name : present) {
            context.getSharedPreferences(name, Context.MODE_PRIVATE).edit().clear().commit();
        }

        JSONObject pairing = root.optJSONObject("pairing");
        if (pairing != null) {
            byte[] key = PairingStore.parse(pairing.getString("key"));
            try {
                new PairingStore(context).save(pairing.getString("address"), key);
            } finally {
                Arrays.fill(key, (byte) 0);
            }
        }

        NostrIdentity.importSecret(context, root.optString("nostr_secret", ""));

        JSONObject health = root.optJSONObject("health");
        if (health != null) {
            JSONArray records = health.getJSONArray("records");
            int n = records.length();
            long[] times = new long[n];
            byte[] kinds = new byte[n];
            int[] values = new int[n];
            for (int i = 0; i < n; i++) {
                JSONArray r = records.getJSONArray(i);
                times[i] = r.getLong(0);
                kinds[i] = (byte) r.getInt(1);
                values[i] = r.getInt(2);
            }
            HealthStore.get(context).restore(health.optLong("cursor"), times, kinds, values, n);
        }

        if (Build.VERSION.SDK_INT >= 33 && root.has("locales")) {
            LocaleManager locales = context.getSystemService(LocaleManager.class);
            if (locales != null) locales.setApplicationLocales(LocaleList.forLanguageTags(root.getString("locales")));
        }
    }

    private static JSONObject parse(byte[] content) throws JSONException {
        JSONObject root = new JSONObject(new String(content, StandardCharsets.UTF_8));
        if (!FORMAT.equals(root.optString("format"))) throw new JSONException("not a SpellboundFit backup");
        if (root.optInt("version") > VERSION) throw new JSONException("backup from a newer app");
        return root;
    }

    /** Names of the app's SharedPreferences files. */
    private static String[] prefsFiles(Context context) {
        File dir = new File(context.getDataDir(), "shared_prefs");
        String[] files = dir.list();
        if (files == null) return new String[0];
        Set<String> names = new HashSet<>();
        for (String file : files) {
            if (file.endsWith(".xml")) names.add(file.substring(0, file.length() - 4));
        }
        return names.toArray(new String[0]);
    }

    private static boolean safeName(String name) {
        return name.matches("[A-Za-z0-9_.-]{1,100}") && !name.startsWith(".");
    }

    private static Set<String> sealedFields(String prefsName) {
        if (PairingStore.PREFS.equals(prefsName)) return new HashSet<>(Arrays.asList(PairingStore.SEALED_FIELDS));
        if (NostrIdentity.PREFS.equals(prefsName)) return new HashSet<>(Arrays.asList(NostrIdentity.SEALED_FIELDS));
        return new HashSet<>();
    }

    private static JSONObject typed(Object value) throws JSONException {
        if (value instanceof String) return new JSONObject().put("t", "s").put("v", value);
        if (value instanceof Boolean) return new JSONObject().put("t", "b").put("v", value);
        if (value instanceof Integer) return new JSONObject().put("t", "i").put("v", value);
        if (value instanceof Long) return new JSONObject().put("t", "l").put("v", value);
        if (value instanceof Float) return new JSONObject().put("t", "f").put("v", String.valueOf(value));
        if (value instanceof Set) {
            JSONArray items = new JSONArray();
            for (Object item : (Set<?>) value) items.put(String.valueOf(item));
            return new JSONObject().put("t", "set").put("v", items);
        }
        return null;
    }

    private static void put(SharedPreferences.Editor edit, String key, JSONObject typed) throws JSONException {
        switch (typed.getString("t")) {
            case "s" -> edit.putString(key, typed.getString("v"));
            case "b" -> edit.putBoolean(key, typed.getBoolean("v"));
            case "i" -> edit.putInt(key, typed.getInt("v"));
            case "l" -> edit.putLong(key, typed.getLong("v"));
            case "f" -> edit.putFloat(key, Float.parseFloat(typed.getString("v")));
            case "set" -> {
                JSONArray items = typed.getJSONArray("v");
                Set<String> set = new HashSet<>();
                for (int i = 0; i < items.length(); i++) set.add(items.getString(i));
                edit.putStringSet(key, set);
            }
            default -> { }
        }
    }

    private static String hex(byte[] bytes) {
        StringBuilder out = new StringBuilder(bytes.length * 2);
        for (byte b : bytes) out.append(String.format("%02x", b & 0xff));
        return out.toString();
    }

    /** The app's version name, for the backup's header. */
    private static String versionName(Context context) {
        try {
            return context.getPackageManager().getPackageInfo(context.getPackageName(), 0).versionName;
        } catch (Exception error) {
            return "";
        }
    }
}
