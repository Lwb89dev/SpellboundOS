package dev.spellboundfit.update;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import dev.spellboundfit.MainActivity;
import dev.spellboundfit.R;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Once a day, asks GitHub whether the project has published a new version of the watch's system or of this app.
 * It is a plain request for a public page: nothing about the phone, the watch or the owner is in it.
 */
public final class UpdateCheck {
    private static final String PAGE = Releases.REPOSITORY.replace("//github.com/", "//api.github.com/repos/") + "releases?per_page=30";
    private static final long DAY_MS = 24 * 60 * 60 * 1000L;
    private static final long RETRY_MS = 60 * 60 * 1000L;
    private static final String CHANNEL = "spellbound_updates";
    private static final int NOTIFICATION = 102;

    private static final String ENABLED = "daily", CHECKED = "checked", TRIED = "tried", TOLD = "told";
    private static final String CODE = "watch_code", MANIFEST = "watch_manifest", IMAGE = "watch_image", IMAGE_PAGE = "watch_page";
    private static final String APP = "app_version", APP_PAGE = "app_page";
    private static final String RUNNING = "running", TOO_OLD = "too_old", SKIP_WATCH = "skip_watch", SKIP_APP = "skip_app";

    private static final Handler main = new Handler(Looper.getMainLooper());
    private static boolean checking; // main thread

    private UpdateCheck() {}

    private static SharedPreferences store(Context context) {
        return context.getSharedPreferences("updates", Context.MODE_PRIVATE);
    }

    public static boolean daily(Context context) {
        return store(context).getBoolean(ENABLED, true);
    }

    public static void setDaily(Context context, boolean on) {
        store(context).edit().putBoolean(ENABLED, on).apply();
    }

    /** The watch said what it runs; code 0 is a watch from before updates over Bluetooth. */
    public static void running(Context context, long code) {
        store(context).edit().putLong(RUNNING, code).putBoolean(TOO_OLD, code == 0).apply();
    }

    /** What there is to offer. */
    public static final class Offer {
        public final long code;
        public final String page;
        final String manifest, image;

        Offer(long code, String page, String manifest, String image) {
            this.code = code;
            this.page = page;
            this.manifest = manifest;
            this.image = image;
        }

        public String version() {
            return "v" + code;
        }

        /** Signed for updates over Bluetooth: otherwise it can only be installed over USB. */
        public boolean overBluetooth() {
            return !manifest.isEmpty() && !image.isEmpty();
        }

        public int megabytes() {
            try {
                return (int) (new JSONObject(manifest).getLong("image_size") / 1_000_000);
            } catch (JSONException none) {
                return 0;
            }
        }
    }

    /** A watch version newer than the one that runs, or null. */
    public static Offer watch(Context context, boolean alsoSkipped) {
        SharedPreferences s = store(context);
        long code = s.getLong(CODE, 0);
        if (!Releases.newer(code, s.getLong(RUNNING, 0), s.getBoolean(TOO_OLD, false))) return null;
        if (!alsoSkipped && s.getLong(SKIP_WATCH, 0) >= code) return null;
        return new Offer(code, s.getString(IMAGE_PAGE, ""), s.getString(MANIFEST, ""), s.getString(IMAGE, ""));
    }

    /** Whether the watch is one that takes updates over USB only. */
    public static boolean tooOld(Context context) {
        return store(context).getBoolean(TOO_OLD, false);
    }

    /** The name of a newer version of this app, or null. */
    public static String app(Context context) {
        SharedPreferences s = store(context);
        String name = s.getString(APP, "");
        long code = Releases.appCode(name);
        return code > Releases.appCode(installed(context)) && s.getLong(SKIP_APP, 0) < code ? name : null;
    }

    public static String appPage(Context context) {
        return store(context).getString(APP_PAGE, "");
    }

    public static void skipWatch(Context context, long code) {
        store(context).edit().putLong(SKIP_WATCH, code).apply();
    }

    public static void skipApp(Context context) {
        store(context).edit().putLong(SKIP_APP, Releases.appCode(store(context).getString(APP, ""))).apply();
    }

    private static String installed(Context context) {
        try {
            String name = context.getPackageManager().getPackageInfo(context.getPackageName(), 0).versionName;
            return name == null ? "" : name;
        } catch (PackageManager.NameNotFoundException impossible) {
            return "";
        }
    }

    /** The daily check, if it is due. Called often, on the main thread; done runs only after a check. */
    public static void ifDue(Context context, Runnable done) {
        SharedPreferences s = store(context);
        long now = System.currentTimeMillis();
        // A clock set back must not stop the checks for months.
        boolean due = Math.abs(now - s.getLong(CHECKED, 0)) >= DAY_MS && Math.abs(now - s.getLong(TRIED, 0)) >= RETRY_MS;
        if (due && daily(context)) check(context, ok -> done.run());
    }

    /** Asks now. result hears, on the main thread, whether GitHub answered. */
    public static void check(Context context, Consumer<Boolean> result) {
        if (checking) return;
        checking = true;
        Context app = context.getApplicationContext();
        store(app).edit().putLong(TRIED, System.currentTimeMillis()).apply();
        new Thread(() -> {
            boolean ok = false;
            try {
                ask(app);
                ok = true;
            } catch (IOException | JSONException error) {
                Log.i("SpellboundFit", "Release check: " + error.getClass().getSimpleName());
            }
            boolean answered = ok;
            main.post(() -> {
                checking = false;
                result.accept(answered);
            });
        }, "release-check").start();
    }

    private static void ask(Context context) throws IOException, JSONException {
        JSONArray releases = new JSONArray(read(PAGE, 2 << 20));
        long code = 0, appCode = 0;
        String manifestUrl = "", image = "", page = "", appName = "", appPage = "";
        for (int i = 0; i < releases.length(); i++) {
            JSONObject release = releases.getJSONObject(i);
            if (release.optBoolean("draft")) continue;
            String tag = release.getString("tag_name"), at = release.getString("html_url");
            if (!at.startsWith(Releases.REPOSITORY)) continue;
            long watch = Releases.watchCode(tag), own = Releases.appCode(tag);
            if (own > appCode) {
                appCode = own;
                appName = tag.substring(1);
                appPage = at;
            }
            if (watch <= code) continue;
            code = watch;
            page = at;
            manifestUrl = image = "";
            JSONArray files = release.getJSONArray("assets");
            for (int f = 0; f < files.length(); f++) {
                String name = files.getJSONObject(f).getString("name");
                String url = files.getJSONObject(f).getString("browser_download_url");
                if (!Releases.ours(url)) continue;
                if (name.equals("update.json")) manifestUrl = url;
                else if (name.endsWith("-boot.img")) image = url;
            }
        }
        String manifest = "";
        if (!manifestUrl.isEmpty()) {
            manifest = read(manifestUrl, 16 << 10);
            if (new JSONObject(manifest).getLong("version_code") != code) manifest = "";
        }
        store(context).edit().putLong(CHECKED, System.currentTimeMillis()).putLong(CODE, code).putString(MANIFEST, manifest)
                .putString(IMAGE, image).putString(IMAGE_PAGE, page).putString(APP, appName).putString(APP_PAGE, appPage).apply();
    }

    static HttpURLConnection open(String url) throws IOException {
        HttpURLConnection http = (HttpURLConnection) new URL(url).openConnection();
        http.setConnectTimeout(20_000);
        http.setReadTimeout(30_000);
        http.setRequestProperty("User-Agent", "SpellboundFit");
        return http;
    }

    private static String read(String url, int limit) throws IOException {
        HttpURLConnection http = open(url);
        try {
            if (http.getResponseCode() != 200) throw new IOException("HTTP " + http.getResponseCode());
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            try (InputStream in = http.getInputStream()) {
                byte[] buffer = new byte[1 << 14];
                for (int n; (n = in.read(buffer)) > 0; ) {
                    out.write(buffer, 0, n);
                    if (out.size() > limit) throw new IOException("answer too long");
                }
            }
            return new String(out.toByteArray(), StandardCharsets.UTF_8);
        } finally {
            http.disconnect();
        }
    }

    /** With the app closed the pop-up cannot open: a notification, once per version, leads to it. */
    public static void tell(Context context) {
        Offer offer = watch(context, false);
        String app = app(context);
        if (offer == null && app == null) return;
        String what = offer != null ? offer.version() : app;
        SharedPreferences s = store(context);
        if (what.equals(s.getString(TOLD, ""))) return;
        NotificationManager nm = context.getSystemService(NotificationManager.class);
        if (nm == null) return;
        s.edit().putString(TOLD, what).apply();
        nm.createNotificationChannel(new NotificationChannel(CHANNEL, context.getString(R.string.upd_title),
                NotificationManager.IMPORTANCE_DEFAULT));
        PendingIntent open = PendingIntent.getActivity(context, 1, new Intent(context, MainActivity.class),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        nm.notify(NOTIFICATION, new Notification.Builder(context, CHANNEL)
                .setContentTitle(context.getString(R.string.upd_title))
                .setContentText(context.getString(offer != null ? R.string.upd_new : R.string.upd_app, what))
                .setSmallIcon(android.R.drawable.stat_sys_download_done)
                .setAutoCancel(true).setContentIntent(open).build());
    }

    public static void untell(Context context) {
        NotificationManager nm = context.getSystemService(NotificationManager.class);
        if (nm != null) nm.cancel(NOTIFICATION);
    }
}
