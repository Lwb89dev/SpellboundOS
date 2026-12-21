package dev.spellboundfit;

import android.Manifest;
import android.animation.Animator;
import android.animation.AnimatorListenerAdapter;
import android.animation.ObjectAnimator;
import android.animation.PropertyValuesHolder;
import android.animation.ValueAnimator;
import android.app.AlertDialog;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;
import android.view.Gravity;
import android.view.View;
import android.view.ViewAnimationUtils;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import dev.spellboundfit.nostr.NostrIdentity;
import dev.spellboundfit.service.SpeechModel;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

/**
 * The first start: what the app is, the Nostr identity, the permissions the watch needs, then the
 * app. It covers the app until it is finished; the pages turn as a circle, as they do on the watch.
 */
final class Onboarding {
    private static final String PREFS = "spellboundfit_prefs";
    private static final String DONE = "onboarding_done";
    static final int WELCOME = 0, NOSTR = 1, PERMISSIONS = 2;

    final FrameLayout panel;
    private final MainActivity app;
    private final Runnable finished;
    private int page;
    private boolean leaving;
    private ObjectAnimator breath;
    private Animator turn;
    /** The dialogs were shown once: whatever is still missing was refused. */
    private boolean asked;
    /** The settings page for the access to notifications was opened. */
    private boolean sentToAccess;
    /** Android shows no dialog for these any more, only its settings page can change them. */
    private final Set<String> refused = new HashSet<>();

    static boolean wanted(Context context) {
        return !context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean(DONE, false);
    }

    Onboarding(MainActivity app, int page, Runnable finished) {
        this.app = app;
        this.page = Math.max(WELCOME, Math.min(PERMISSIONS, page));
        this.finished = finished;
        panel = new FrameLayout(app);
        panel.setBackgroundColor(app.background);
        panel.setClickable(true); // nothing goes through to the app below
        panel.addView(build());
    }

    int page() {
        return page;
    }

    /** Draws the page again: the identity or a permission changed. */
    void refresh() {
        if (leaving) return;
        stopTurn();
        int position = panel.getChildCount() == 0 ? 0 : scroller(panel.getChildAt(0)).getScrollY();
        View fresh = build();
        panel.removeAllViews();
        panel.addView(fresh);
        if (position != 0) scroller(fresh).post(() -> scroller(fresh).scrollTo(0, position));
    }

    /** False on the first page, where Back leaves the app. */
    boolean back() {
        if (leaving) return true;
        if (page == WELCOME) return false;
        go(page - 1);
        return true;
    }

    void onPermissions(String[] permissions, int[] results) {
        if (results.length == 0) return; // the request was interrupted, not refused
        asked = true;
        for (int i = 0; i < permissions.length && i < results.length; i++) {
            if (results[i] == PackageManager.PERMISSION_GRANTED) refused.remove(permissions[i]);
            else if (!app.shouldShowRequestPermissionRationale(permissions[i])) refused.add(permissions[i]);
        }
        refresh();
    }

    void close() {
        stopTurn();
        if (breath != null) breath.cancel();
    }

    // ---- moving -----------------------------------------------------------

    private void go(int next) {
        stopTurn();
        boolean forward = next > page;
        page = next;
        View old = panel.getChildAt(0), fresh = build();
        panel.addView(fresh);
        if (!panel.isAttachedToWindow() || panel.getWidth() == 0 || !ValueAnimator.areAnimatorsEnabled()) {
            panel.removeView(old);
            return;
        }
        // The new page must be laid out before it can open.
        fresh.setVisibility(View.INVISIBLE);
        panel.post(() -> {
            if (fresh.getParent() != panel || app.isDestroyed()) return;
            int w = panel.getWidth(), h = panel.getHeight();
            int x = forward ? w : 0, y = h - app.dp(60);
            fresh.setVisibility(View.VISIBLE);
            Animator open = ViewAnimationUtils.createCircularReveal(fresh, x, y, 0, (float) Math.hypot(w, h));
            open.setDuration(420);
            open.addListener(new AnimatorListenerAdapter() {
                @Override public void onAnimationEnd(Animator animation) {
                    panel.removeView(old);
                }
            });
            turn = open;
            open.start();
        });
    }

    private void stopTurn() {
        Animator running = turn;
        turn = null;
        if (running != null) running.cancel();
        while (panel.getChildCount() > 1) panel.removeViewAt(0);
        if (panel.getChildCount() == 1) panel.getChildAt(0).setVisibility(View.VISIBLE);
    }

    private void finish() {
        if (leaving) return;
        stopTurn();
        leaving = true;
        app.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean(DONE, true).apply();
        finished.run();
    }

    // ---- the pages --------------------------------------------------------

    private static ScrollView scroller(View pageView) {
        return (ScrollView) ((LinearLayout) pageView).getChildAt(0);
    }

    private View build() {
        if (breath != null) breath.cancel();
        breath = null;
        LinearLayout sheet = app.column();
        sheet.setBackgroundColor(app.background);
        sheet.setPadding(app.dp(24), app.dp(8), app.dp(24), app.dp(14));
        ScrollView scroll = new ScrollView(app);
        scroll.setFillViewport(true);
        scroll.setVerticalScrollBarEnabled(false);
        LinearLayout content = app.column();
        content.setGravity(page == WELCOME ? Gravity.CENTER : Gravity.TOP);
        content.setPadding(0, app.dp(18), 0, app.dp(18));
        scroll.addView(content);
        sheet.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        LinearLayout foot = app.column();
        sheet.addView(foot);
        switch (page) {
            case WELCOME -> welcome(content, foot);
            case NOSTR -> nostr(content, foot);
            default -> permissions(content, foot);
        }
        app.add(foot, dots(), 12);
        return sheet;
    }

    private void logo(LinearLayout content, int size) {
        ImageView logo = new ImageView(app);
        logo.setImageResource(R.drawable.ic_sbos_logo);
        logo.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(app.dp(size), app.dp(size));
        params.gravity = page == WELCOME ? Gravity.CENTER_HORIZONTAL : Gravity.START;
        content.addView(logo, params);
        if (page != WELCOME || !ValueAnimator.areAnimatorsEnabled()) return;
        // It breathes, as on the watch while that starts.
        breath = ObjectAnimator.ofPropertyValuesHolder(logo,
                PropertyValuesHolder.ofFloat(View.SCALE_X, 1f, 1.06f),
                PropertyValuesHolder.ofFloat(View.SCALE_Y, 1f, 1.06f),
                PropertyValuesHolder.ofFloat(View.ALPHA, .86f, 1f));
        breath.setDuration(1700);
        breath.setRepeatCount(ValueAnimator.INFINITE);
        breath.setRepeatMode(ValueAnimator.REVERSE);
        breath.start();
    }

    private void words(LinearLayout content, int title, int body) {
        TextView name = app.text(app.getString(title), 28, app.foreground, true);
        name.setLetterSpacing(-.02f);
        if (Build.VERSION.SDK_INT >= 28) name.setAccessibilityHeading(true);
        TextView text = app.text(app.getString(body), 16, app.muted, false);
        text.setLineSpacing(0, 1.18f);
        if (page == WELCOME) {
            name.setGravity(Gravity.CENTER);
            text.setGravity(Gravity.CENTER);
        }
        app.add(content, name, page == WELCOME ? 30 : 18);
        app.add(content, text, 12);
    }

    private void welcome(LinearLayout content, LinearLayout foot) {
        logo(content, 168);
        words(content, R.string.ob_title, R.string.ob_text);
        app.add(foot, app.primary(app.getString(R.string.ob_begin), () -> go(NOSTR)), 0);
    }

    private void nostr(LinearLayout content, LinearLayout foot) {
        NostrIdentity identity = app.nostr();
        logo(content, 64);
        words(content, R.string.ob_nostr_title, R.string.ob_nostr_text);
        if (!identity.method().isEmpty()) {
            identity.refreshName(dev.spellboundfit.store.Sources.only(RelaysPanel.load(app), false));
            String npub = identity.npub();
            String name = identity.name().isEmpty()
                    ? npub.substring(0, Math.min(12, npub.length())) + "…" : identity.name();
            app.add(content, app.group(app.need("nostr", name, true, app.identityMethod(identity.method()), "", null)), 22);
            app.add(foot, app.primary(app.getString(R.string.continue_), () -> go(PERMISSIONS)), 0);
            return;
        }
        if (identity.busy()) {
            TextView wait = app.text(app.getString(R.string.nostr_wait), 15, app.foreground, true);
            wait.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            app.add(content, wait, 22);
            quiet(foot, R.string.cancel, identity::cancelActive);
            return;
        }
        app.add(foot, app.primary(app.getString(R.string.nostr_amber), identity::loginAmber), 0);
        Button other = app.button(app.getString(R.string.ob_nostr_other), app.tint, app.foreground);
        other.setOnClickListener(v -> otherWays());
        app.add(foot, other, 8);
        quiet(foot, R.string.ob_later, () -> go(PERMISSIONS));
    }

    private void otherWays() {
        String[] names = {"Bunker · " + app.getString(R.string.nostr_bunker_sub),
                app.getString(R.string.nostr_npub) + " · npub"};
        String[] methods = {"bunker", "npub"};
        new AlertDialog.Builder(app).setTitle(app.getString(R.string.ob_nostr_other))
                .setItems(names, (dialog, which) -> app.askIdentity(methods[which]))
                .setNegativeButton(app.getString(R.string.cancel), null).show();
    }

    private void permissions(LinearLayout content, LinearLayout foot) {
        logo(content, 64);
        words(content, R.string.ob_perm_title, R.string.ob_perm_text);
        List<View> rows = new ArrayList<>();
        if (Build.VERSION.SDK_INT >= 31) {
            rows.add(need("watch", "Bluetooth", R.string.ob_bt_ok, R.string.ob_bt_ask, bluetooth()));
        } else {
            rows.add(need("watch", app.getString(R.string.ob_location), R.string.allowed, R.string.ob_location_ask, bluetooth()));
        }
        if (Build.VERSION.SDK_INT >= 33) {
            rows.add(need("send", app.getString(R.string.ob_post), R.string.ob_post_ok, R.string.ob_post_ask,
                    Manifest.permission.POST_NOTIFICATIONS));
        }
        rows.add(need("person", app.getString(R.string.contacts), R.string.contacts_ok, R.string.contacts_ask,
                Manifest.permission.READ_CONTACTS));
        if (microphoneNeeded()) {
            rows.add(need("mic", app.getString(R.string.mic), R.string.mic_ok, R.string.mic_ask,
                    Manifest.permission.RECORD_AUDIO));
        }
        boolean access = app.notificationAccess();
        rows.add(app.need("bell", app.getString(R.string.notify_access), access, app.getString(R.string.allowed),
                app.getString(R.string.ob_access_ask), this::openAccess));
        app.add(content, app.group(rows.toArray(new View[0])), 20);
        if (!access && sentToAccess && Build.VERSION.SDK_INT >= 33) {
            // Android 13 and later lock that switch for apps that come from a file.
            app.add(content, app.text(app.getString(R.string.ob_restricted), 13, app.muted, false), 14);
            Button info = app.button(app.getString(R.string.ob_app_info), app.tint, app.foreground);
            info.setOnClickListener(v -> openAppInfo());
            app.add(content, info, 8);
        }

        List<String> missing = missing();
        if (!missing.isEmpty() && !asked) {
            app.add(foot, app.primary(app.getString(R.string.ob_allow), () -> ask(missing.toArray(new String[0]))), 0);
            quiet(foot, R.string.ob_later, this::finish);
        } else if (!access && !sentToAccess) {
            app.add(foot, app.primary(app.getString(R.string.access_allow), this::openAccess), 0);
            quiet(foot, R.string.ob_later, this::finish);
        } else {
            app.add(foot, app.primary(app.getString(R.string.ob_start), this::finish), 0);
        }
    }

    private View need(String icon, String title, int yes, int no, String... permissions) {
        return app.need(icon, title, granted(permissions), app.getString(yes), app.getString(no), () -> ask(permissions));
    }

    private void quiet(LinearLayout foot, int label, Runnable action) {
        Button button = app.button(app.getString(label), app.background, app.muted);
        button.setOnClickListener(v -> action.run());
        app.add(foot, button, 4);
    }

    private View dots() {
        LinearLayout row = new LinearLayout(app);
        row.setGravity(Gravity.CENTER);
        row.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        for (int i = WELCOME; i <= PERMISSIONS; i++) {
            View dot = new View(app);
            dot.setBackground(app.shape(i == page ? app.accent : app.line, 4));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(app.dp(i == page ? 20 : 7), app.dp(7));
            params.setMargins(app.dp(4), 0, app.dp(4), 0);
            row.addView(dot, params);
        }
        return row;
    }

    // ---- the permissions --------------------------------------------------

    private static String[] bluetooth() {
        return Build.VERSION.SDK_INT >= 31
                ? new String[]{Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT}
                : new String[]{Manifest.permission.ACCESS_FINE_LOCATION};
    }

    /** Where the speech model runs, dictation never touches the phone's microphone. */
    private static boolean microphoneNeeded() {
        return !SpeechModel.supported();
    }

    private boolean granted(String... permissions) {
        for (String permission : permissions) {
            if (app.checkSelfPermission(permission) != PackageManager.PERMISSION_GRANTED) return false;
        }
        return true;
    }

    private List<String> missing() {
        List<String> all = new ArrayList<>(Arrays.asList(bluetooth()));
        if (Build.VERSION.SDK_INT >= 33) all.add(Manifest.permission.POST_NOTIFICATIONS);
        all.add(Manifest.permission.READ_CONTACTS);
        if (microphoneNeeded()) all.add(Manifest.permission.RECORD_AUDIO);
        all.removeIf(this::granted);
        return all;
    }

    private void ask(String... permissions) {
        for (String permission : permissions) {
            if (refused.contains(permission)) {
                openAppInfo();
                return;
            }
        }
        app.requestPermissions(permissions, MainActivity.REQUEST_ONBOARDING);
    }

    private void openAccess() {
        sentToAccess = true;
        app.openNotificationAccess();
    }

    private void openAppInfo() {
        app.startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                Uri.fromParts("package", app.getPackageName(), null)));
    }
}
