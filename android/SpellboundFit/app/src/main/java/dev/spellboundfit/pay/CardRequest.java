package dev.spellboundfit.pay;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.Iterator;
import java.util.Locale;
import java.util.function.Consumer;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Asks the owner's wallet service for the keys of a card. They pass through the phone's memory on their way to
 * the watch and are not kept here.
 */
public final class CardRequest {
    /** What the watch needs. The caller wipes it after sending. */
    public static final class Card {
        public final byte[] uid, k1, k2;
        public final String name, link;

        Card(byte[] uid, byte[] k1, byte[] k2, String name, String link) {
            this.uid = uid;
            this.k1 = k1;
            this.k2 = k2;
            this.name = name;
            this.link = link;
        }

        public void wipe() {
            java.util.Arrays.fill(k1, (byte) 0);
            java.util.Arrays.fill(k2, (byte) 0);
        }
    }

    private static final String UID = "uid";

    private CardRequest() {}

    private static SharedPreferences store(Context context) {
        return context.getSharedPreferences("payment_card", Context.MODE_PRIVATE);
    }

    /** The number the watch gives itself as a card: made here once, seven bytes as a real card has. */
    public static String uid(Context context) {
        String known = store(context).getString(UID, "");
        if (known.matches("04[0-9A-F]{12}")) return known;
        return newUid(context);
    }

    /** A removed card starts its count over: a service must not take the next one for the same. */
    public static String newUid(Context context) {
        byte[] raw = new byte[6];
        new SecureRandom().nextBytes(raw);
        StringBuilder out = new StringBuilder("04");
        for (byte b : raw) out.append(String.format("%02X", b));
        store(context).edit().putString(UID, out.toString()).apply();
        return out.toString();
    }

    /** result hears the card, or null, on the main thread. */
    public static void ask(Context context, String address, Consumer<Card> result) {
        String uid = uid(context);
        Handler main = new Handler(Looper.getMainLooper());
        new Thread(() -> {
            Card card = null;
            try {
                card = read(send(address, uid), uid);
            } catch (IOException | JSONException | IllegalArgumentException error) {
                Log.i("SpellboundFit", "Card request: " + error.getClass().getSimpleName());
            }
            Card found = card;
            main.post(() -> result.accept(found));
        }, "card-request").start();
    }

    /** The service hears the card's number first (POST, BTCPay Server and LNbits); an older one only answers GET. */
    private static String send(String address, String uid) throws IOException {
        byte[] body = ("{\"UID\":\"" + uid + "\"}").getBytes(StandardCharsets.UTF_8);
        HttpURLConnection http = open(address);
        try {
            http.setRequestMethod("POST");
            http.setDoOutput(true);
            http.setFixedLengthStreamingMode(body.length);
            http.setRequestProperty("Content-Type", "application/json");
            try (OutputStream out = http.getOutputStream()) {
                out.write(body);
            }
            int code = http.getResponseCode();
            if (code / 100 == 2) return text(http);
            if (code != 404 && code != 405 && code != 501) throw new IOException("HTTP " + code);
        } finally {
            http.disconnect();
        }
        http = open(address);
        try {
            if (http.getResponseCode() != 200) throw new IOException("HTTP " + http.getResponseCode());
            return text(http);
        } finally {
            http.disconnect();
        }
    }

    private static HttpURLConnection open(String address) throws IOException {
        HttpURLConnection http = (HttpURLConnection) new URL(address).openConnection();
        http.setConnectTimeout(20_000);
        http.setReadTimeout(20_000);
        http.setInstanceFollowRedirects(false); // the keys come from the host the owner has agreed to
        http.setRequestProperty("User-Agent", "SpellboundFit");
        http.setRequestProperty("Accept", "application/json");
        return http;
    }

    private static String text(HttpURLConnection http) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        try (InputStream in = http.getInputStream()) {
            byte[] buffer = new byte[4096];
            for (int n; (n = in.read(buffer)) > 0; ) {
                out.write(buffer, 0, n);
                if (out.size() > 32 << 10) throw new IOException("answer too long");
            }
        }
        return new String(out.toByteArray(), StandardCharsets.UTF_8);
    }

    /** The same fields come in capitals or not, depending on the service. */
    private static Card read(String text, String uid) throws JSONException {
        JSONObject given = new JSONObject(text), json = new JSONObject();
        for (Iterator<String> names = given.keys(); names.hasNext(); ) {
            String name = names.next();
            json.put(name.toLowerCase(Locale.ROOT), given.get(name));
        }
        String link = CardSetup.link(json.has("lnurlw_base") ? json.getString("lnurlw_base") : json.getString("lnurlw"));
        if (link == null) throw new JSONException("no card link");
        return new Card(hex(uid, 7), hex(json.getString("k1"), 16), hex(json.getString("k2"), 16),
                json.optString("card_name", ""), link);
    }

    private static byte[] hex(String text, int length) {
        if (!text.matches("[0-9a-fA-F]{" + 2 * length + "}")) throw new IllegalArgumentException("not a key");
        byte[] out = new byte[length];
        for (int i = 0; i < length; i++) out[i] = (byte) Integer.parseInt(text.substring(2 * i, 2 * i + 2), 16);
        return out;
    }
}
