package dev.spellboundfit;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.NotificationManager;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothManager;
import android.bluetooth.le.BluetoothLeScanner;
import android.bluetooth.le.ScanCallback;
import android.bluetooth.le.ScanFilter;
import android.bluetooth.le.ScanResult;
import android.bluetooth.le.ScanSettings;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.net.Uri;
import android.graphics.Path;
import android.graphics.LinearGradient;
import android.graphics.Shader;
import android.view.WindowManager;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.content.res.Configuration;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelUuid;
import android.provider.Settings;
import android.text.InputType;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.widget.Button;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.Switch;
import android.widget.TextView;
import android.widget.Toast;
import dev.spellboundfit.ble.BleWatchClient;
import dev.spellboundfit.protocol.PairingHandshake;
import dev.spellboundfit.nostr.NostrIdentity;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.service.CompanionForegroundService;
import dev.spellboundfit.service.SpeechModel;
import dev.spellboundfit.service.WatchNotificationListener;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.TimeZone;

public final class MainActivity extends Activity implements CompanionForegroundService.Observer {
    private static final int REQUEST_BLE = 1001;
    private static final int REQUEST_POST_NOTIFICATIONS = 1002;
    private static final int REQUEST_RECORD_AUDIO = 1003;
    private static final int REQUEST_CONTACTS = 1004;
    private static final int HOME = 0;
    private static final int SENSORS = 1;
    private static final int EFFECTS = 2;
    private static final int SETTINGS = 3;
    private static final int STUDIO = 4;
    private static final int NOSTR = 5;
    private static final int BIOSTATS = 6;
    private static final int STORE = 7;
    private static final String LIGHTNING_ADDRESS = "lwb89@blink.sv";
    private static final String FX_PAGE = "file:///android_asset/fx/effects.html";

    private PairingStore pairing;
    private BluetoothAdapter adapter;
    private BluetoothLeScanner scanner;
    private ScanCallback scan;
    private final Handler timer = new Handler(Looper.getMainLooper());
    private Runnable permissionAction;
    private BleWatchClient.State state = BleWatchClient.State.IDLE;
    private int protocolVersion;
    private Protocol.Telemetry telemetry;
    private Protocol.DeviceStatus capabilities;
    private int pendingFeature = -1;
    private int pendingClock = -1;
    private int tab = HOME;
    private LinearLayout shell;
    private LinearLayout body;
    private LinearLayout navigation;
    private ScrollView scroll;
    private final int[] scrollPositions = new int[8];
    private BiostatsPanel biostats;
    private StorePanel store;
    private NostrIdentity identity;
    private FaceStudio studio;
    private byte[] restoredExport;
    private boolean dark;

    // Effects preview: one WebView kept alive across re-renders so playback is not restarted.
    private WebView effectsWeb;
    private LinearLayout effectsPanel;
    private LinearLayout effectsControls;
    private boolean effectsLoaded;
    private String effectsPending;
    private String fxKind = "zap";
    private String fxClient = "outkast";
    private long fxAmount = 21000;
    private int fxSent;

    int background, surface, foreground, muted, accent, tint, line;
    /** The accent's bright tone: primary buttons, the brand mark, the watch drawing. */
    int bright;
    static final int INK = 0xFF151212;

    @Override
    protected void attachBaseContext(Context base) {
        super.attachBaseContext(base);
        Configuration forced = AppTheme.override(base);
        if (forced != null) applyOverrideConfiguration(forced);
    }

    @Override
    public void onCreate(Bundle restored) {
        int accentIndex = AppTheme.accent(this);
        // One style per accent (res/values*/styles.xml), so switches and dialogs follow it too.
        int accentStyle = getResources().getIdentifier("SpellboundTheme.A" + accentIndex, "style", getPackageName());
        if (accentStyle != 0) setTheme(accentStyle);
        super.onCreate(restored);
        dark = (getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK)
                == Configuration.UI_MODE_NIGHT_YES;
        bright = AppTheme.BRIGHT[accentIndex];
        background = dark ? 0xFF101114 : 0xFFF4F2EE;
        surface = dark ? 0xFF191B20 : Color.WHITE;
        foreground = dark ? 0xFFF2F2F2 : 0xFF191A1D;
        muted = dark ? 0xFFA2A5AD : 0xFF666970;
        accent = dark ? bright : AppTheme.DEEP[accentIndex];
        tint = dark ? 0xFF24262C : 0xFFEAE7E1;
        line = dark ? 0xFF34373F : 0xFFD3CEC5;
        identity = new NostrIdentity(this, () -> { if (tab == NOSTR) render(); },
                this::message, this::authorizeSigner, restored == null ? null : restored.getString("amber_event"));
        restoredExport = restored == null ? null : restored.getByteArray("face_export");
        pairing = new PairingStore(this);
        BluetoothManager manager = getSystemService(BluetoothManager.class);
        adapter = manager == null ? null : manager.getAdapter();
        if (restored != null) tab = restored.getInt("tab", HOME);

        shell = column();
        shell.setBackgroundColor(background);
        shell.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            } else {
                view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(),
                        insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            }
            return insets;
        });
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
        }
        getWindow().setStatusBarColor(dark ? background : Color.TRANSPARENT);
        getWindow().setNavigationBarColor(dark ? background : Color.TRANSPARENT);

        LinearLayout appBar = new LinearLayout(this);
        appBar.setGravity(Gravity.CENTER_VERTICAL);
        appBar.setPadding(dp(20), dp(10), dp(20), dp(8));
        Icon mark = new Icon("mark", INK);
        mark.setBackground(shape(bright, 10));
        appBar.addView(mark, new LinearLayout.LayoutParams(dp(32), dp(32)));
        TextView brand = text("SpellboundFit", 20, foreground, true);
        brand.setLetterSpacing(-0.035f);
        LinearLayout.LayoutParams brandParams = new LinearLayout.LayoutParams(0, -2, 1);
        brandParams.setMarginStart(dp(10));
        appBar.addView(brand, brandParams);
        shell.addView(appBar);
        scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        body = column();
        body.setPadding(dp(19), dp(10), dp(19), dp(23));
        scroll.addView(body);
        navigation = new LinearLayout(this);
        navigation.setBackgroundColor(surface);
        navigation.setPadding(dp(12), dp(5), dp(12), dp(5));
        shell.addView(navigation);
        setContentView(shell);
        if (Build.VERSION.SDK_INT >= 30) {
            WindowInsetsController controller = getWindow().getInsetsController();
            if (controller != null) {
                int flags = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                        | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
                controller.setSystemBarsAppearance(dark ? 0 : flags, flags);
            }
        }

        try {
            pairing.migrate();
        } catch (GeneralSecurityException | IOException error) {
            message("Impossibile trasferire la chiave nell’archivio cifrato.");
        }
        render();
    }

    @Override
    protected void onSaveInstanceState(Bundle out) {
        out.putInt("tab", tab);
        out.putString("amber_event", identity.pendingAmberEvent());
        out.putByteArray("face_export", studio == null ? restoredExport : studio.pendingExport());
        super.onSaveInstanceState(out);
    }

    @Override
    protected void onPause() {
        CompanionForegroundService.setObserver(null);
        if (effectsWeb != null) effectsWeb.onPause();
        super.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        CompanionForegroundService.setObserver(this);
        if (effectsWeb != null) effectsWeb.onResume();
        // The user may come back from the notification-access screen.
        boolean listening = notificationAccess();
        if (listening != lastNotificationAccess) {
            lastNotificationAccess = listening;
            render();
        }
        askPostNotificationsOnce();
    }

    private boolean lastNotificationAccess = true;
    private boolean askedPostNotifications;

    /** Android drops notification access when the app is reinstalled: without it nothing reaches the watch. */
    private boolean notificationAccess() {
        NotificationManager nm = getSystemService(NotificationManager.class);
        return nm != null && nm.isNotificationListenerAccessGranted(
                new ComponentName(this, WatchNotificationListener.class));
    }

    private void openNotificationAccess() {
        Intent intent;
        if (Build.VERSION.SDK_INT >= 30) {
            intent = new Intent(Settings.ACTION_NOTIFICATION_LISTENER_DETAIL_SETTINGS);
            intent.putExtra(Settings.EXTRA_NOTIFICATION_LISTENER_COMPONENT_NAME,
                    new ComponentName(this, WatchNotificationListener.class).flattenToString());
        } else {
            intent = new Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS);
        }
        try {
            startActivity(intent);
        } catch (android.content.ActivityNotFoundException error) {
            startActivity(new Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS));
        }
    }

    /** The link status lives in a notification; Android 13+ hides it until the user allows notifications. */
    private void askPostNotificationsOnce() {
        if (Build.VERSION.SDK_INT < 33 || askedPostNotifications || !pairing.hasPairing()) return;
        if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) return;
        askedPostNotifications = true;
        requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQUEST_POST_NOTIFICATIONS);
    }

    @Override
    protected void onDestroy() {
        identity.close();
        if (effectsWeb != null) {
            ViewGroup parent = (ViewGroup) effectsWeb.getParent();
            if (parent != null) parent.removeView(effectsWeb);
            effectsWeb.destroy();
            effectsWeb = null;
        }
        stopScan();
        timer.removeCallbacksAndMessages(null);
        super.onDestroy();
    }

    private FaceStudio studio() {
        if (studio == null) {
            studio = new FaceStudio(this, restoredExport);
            restoredExport = null;
        }
        return studio;
    }

    private void goTo(int destination) {
        if (destination == tab) return;
        scrollPositions[tab] = scroll.getScrollY();
        tab = destination;
        scroll.scrollTo(0, 0);
        render();
        int position = scrollPositions[destination];
        scroll.post(() -> {
            if (tab == destination) scroll.scrollTo(0, position);
        });
    }

    @Override
    public void onBackPressed() {
        if (tab == EFFECTS) goTo(STUDIO);
        else if (tab != HOME) goTo(HOME);
        else super.onBackPressed();
    }

    private void render() {
        if (studio != null) studio.updateLink();
        if (tab == STUDIO && studio != null && studio.panel.getParent() == body) return;
        // The charts rebuild themselves when new records arrive or the period changes.
        if (tab == BIOSTATS && biostats != null && biostats.panel.getParent() == body) return;
        if (tab == STORE && store != null && store.panel.getParent() == body) {
            store.linkChanged();
            return;
        }
        if (tab == EFFECTS && effectsPanel != null && effectsPanel.getParent() == body) {
            rebuildEffectControls();
            return;
        }
        int position = scroll.getScrollY();
        body.removeAllViews();
        navigation.removeAllViews();
        int[] destinations = {HOME, STUDIO, BIOSTATS, NOSTR, SETTINGS};
        String[] icons = {"watch", "studio", "bio", "nostr", "settings"};
        String[] labels = {"Orologio", "Studio", "Biostats", "Nostr", "Impostazioni"};
        for (int i = 0; i < destinations.length; i++) {
            final int destination = destinations[i];
            boolean active = destination == tab || destination == HOME && (tab == SENSORS || tab == STORE)
                    || destination == STUDIO && tab == EFFECTS;
            LinearLayout item = column();
            item.setGravity(Gravity.CENTER);
            item.setPadding(dp(2), dp(4), dp(2), dp(4));
            GradientDrawable navFill = new GradientDrawable();
            navFill.setCornerRadius(dp(13));
            navFill.setColor(active ? tint : surface);
            item.setBackground(new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000),
                    navFill, null));
            int color = active ? accent : muted;
            item.addView(new Icon(icons[i], color), new LinearLayout.LayoutParams(dp(25), dp(25)));
            TextView label = text(labels[i], 11, color, active);
            label.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
            label.setGravity(Gravity.CENTER);
            label.setMaxLines(1);
            item.addView(label);
            item.setContentDescription(labels[i]);
            item.setSelected(active);
            item.setFocusable(true);
            item.setOnClickListener(v -> goTo(destination));
            navigation.addView(item, new LinearLayout.LayoutParams(0, dp(58), 1));
        }
        switch (tab) {
            case HOME -> renderWatch();
            case SENSORS -> {
                heading("Sensori", "Controlli e capacità dell’orologio");
                renderSensors();
            }
            case STUDIO -> {
                heading("Studio", "Progetta il tuo quadrante");
                add(body, studio().panel, 16);
                add(body, route("spark", "SpellboundFx", "Anteprima di zap e reazioni", EFFECTS), 12);
            }
            case EFFECTS -> {
                heading("SpellboundFx", "Anteprima effetti");
                renderEffects();
            }
            case NOSTR -> renderNostr();
            case BIOSTATS -> {
                if (biostats == null) biostats = new BiostatsPanel(this);
                biostats.show();
                body.addView(biostats.panel);
            }
            case STORE -> {
                if (store == null) store = new StorePanel(this);
                body.addView(store.panel);
                store.show();
            }
            case SETTINGS -> {
                heading("Impostazioni", "Associazione, notifiche, aspetto");
                renderSettings();
            }
            default -> { }
        }
        if (position != 0) scroll.post(() -> scroll.scrollTo(0, position));
    }

    private void heading(String title, String detail) {
        TextView headline = text(title, 37, foreground, true);
        headline.setLetterSpacing(-.052f);
        body.addView(headline);
        add(body, text(detail, 14, muted, false), 3);
    }

    private LinearLayout route(String icon, String title, String detail, int destination) {
        LinearLayout row = new LinearLayout(this);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(dp(13), dp(11), dp(13), dp(11));
        row.setBackground(ripple(surface, 17));
        Icon tile = new Icon(icon, accent);
        tile.setBackground(shape(tint, 10));
        row.addView(tile, new LinearLayout.LayoutParams(dp(39), dp(39)));
        LinearLayout values = column();
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(0, -2, 1);
        textParams.setMarginStart(dp(11));
        values.addView(text(title, 16, foreground, true));
        add(values, text(detail, 12, muted, false), 2);
        row.addView(values, textParams);
        row.addView(new Icon("arrow", muted), new LinearLayout.LayoutParams(dp(23), dp(23)));
        row.setFocusable(true);
        row.setOnClickListener(v -> goTo(destination));
        return row;
    }

    private void renderWatch() {
        heading("Il tuo orologio", "SpellboundOS");
        LinearLayout connection = card(0xFF161619, 25);
        GradientDrawable gradient = new GradientDrawable(GradientDrawable.Orientation.TL_BR,
                new int[]{0xFF1E2025, 0xFF101114, AppTheme.mix(bright, 0xFF101114, .17f)});
        gradient.setCornerRadius(dp(25));
        gradient.setStroke(dp(1), AppTheme.mix(bright, 0xFF26272B, .2f));
        connection.setBackground(gradient);
        LinearLayout head = new LinearLayout(this);
        head.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout copy = column();
        TextView badge = text(state == BleWatchClient.State.READY ? "●  COLLEGATO" : "○  BLUETOOTH", 11,
                state == BleWatchClient.State.READY ? 0xFF8EE6A7 : AppTheme.mix(bright, Color.WHITE, .6f), true);
        badge.setLetterSpacing(.09f);
        copy.addView(badge);
        TextView model = text("Pixel Watch 3", 27, Color.WHITE, true);
        model.setLetterSpacing(-.04f);
        add(copy, model, 7);
        TextView connectionState = text(status(), 14, 0xFFC8C8CB, false);
        connectionState.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        add(copy, connectionState, 4);
        head.addView(copy, new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(new WatchGlyph(), new LinearLayout.LayoutParams(dp(119), dp(136)));
        connection.addView(head);
        boolean busy = state == BleWatchClient.State.CONNECTING || state == BleWatchClient.State.AUTHENTICATING;
        String action = state == BleWatchClient.State.READY ? "Disconnetti"
                : busy ? "Annulla" : pairing.hasPairing() ? "Connetti" : "Associa orologio";
        Button primary = primary(action, () -> {
            if (busy || state == BleWatchClient.State.READY) disconnect();
            else if (pairing.hasPairing()) ensureBluetooth(false, this::connect);
            else showPairing();
        });
        add(connection, primary, 13);
        add(body, connection, 17);

        lastNotificationAccess = notificationAccess();
        if (pairing.hasPairing() && !lastNotificationAccess) {
            LinearLayout access = card(AppTheme.mix(bright, 0xFF161619, .16f), 22);
            access.addView(text("Notifiche e Roadstr non arrivano all’orologio", 16, Color.WHITE, true));
            add(access, text("Android ha tolto a SpellboundFit l’accesso alle notifiche (succede dopo ogni "
                    + "reinstallazione). Riattivalo per inoltrare notifiche, indicazioni Roadstr e controlli musicali.",
                    13, 0xFFE4E1DF, false), 6);
            add(access, primary("Consenti accesso alle notifiche", this::openNotificationAccess), 11);
            add(body, access, 12);
        }

        section("Stato");
        LinearLayout stats = new LinearLayout(this);
        int battery = telemetry == null ? -1 : telemetry.batteryPct;
        int heart = telemetry == null ? -1 : telemetry.hrBpm;
        long steps = telemetry == null ? -1 : telemetry.steps;
        metric(stats, "Batteria", battery >= 0 && battery <= 100 ? battery + "%" : "—");
        metric(stats, "Passi", steps >= 0 && steps != 0xFFFFFFFFL ? String.format(Locale.ITALY, "%,d", steps) : "—");
        metric(stats, "Battito", heart > 0 && heart != 0xFFFF ? heart + " bpm" : "—");
        add(body, stats, 10);

        add(body, route("studio", "Crea un quadrante", "Widget, colori ed effetti nello Studio", STUDIO), 14);
        add(body, route("apps", "App per l’orologio", "Cerca, installa e aggiorna", STORE), 7);
        add(body, route("pulse", "Sensori", "Battito, passi, GPS e display", SENSORS), 7);

        section("Azioni");
        LinearLayout actions = card(surface, 22);
        Button refresh = button("Aggiorna stato", tint, accent);
        refresh.setEnabled(state == BleWatchClient.State.READY);
        refresh.setOnClickListener(v -> queryStatus());
        actions.addView(refresh);
        Button time = button("Sincronizza ora", surface, accent);
        time.setEnabled(state == BleWatchClient.State.READY && pendingClock < 0);
        time.setOnClickListener(v -> {
            long now = System.currentTimeMillis();
            int offset = TimeZone.getDefault().getOffset(now) / 60000;
            int seq = CompanionForegroundService.nextSeq();
            if (seq >= 0 && send(Protocol.encodeTimeSync(seq, now / 1000, offset))) {
                pendingClock = seq;
                timer.postDelayed(clockTimeout, 5000);
                render();
            }
        });
        add(actions, time, 6);
        add(body, actions, 10);
    }

    private void renderSensors() {
        LinearLayout sensors = card(surface, 24);
        feature(sensors, "Frequenza cardiaca", Protocol.FEATURE_HEART_RATE);
        feature(sensors, "Conteggio passi", Protocol.FEATURE_STEPS);
        feature(sensors, "Movimento (IMU / Polso)", Protocol.FEATURE_IMU);
        feature(sensors, "Luminosità automatica", Protocol.FEATURE_AUTO_BRIGHTNESS);
        feature(sensors, "Barometro / Altimetro", Protocol.FEATURE_BAROMETER);
        feature(sensors, "Bussola / Magnetometro", Protocol.FEATURE_MAGNETOMETER);
        add(body, sensors, 18);
        section("Posizione");
        LinearLayout location = card(surface, 24);
        feature(location, "GPS dell’orologio", Protocol.FEATURE_GNSS);
        add(body, location, 10);
    }

    private void feature(LinearLayout card, String name, int flag) {
        LinearLayout row = new LinearLayout(this);
        row.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout description = column();
        description.addView(text(name, 16, foreground, true));
        boolean supported = capabilities != null && (capabilities.supported & flag) != 0;
        String detail = state != BleWatchClient.State.READY ? "Orologio disconnesso"
                : capabilities == null ? "In attesa delle funzioni del watch"
                : !supported ? "Non disponibile sul watch"
                : (capabilities.enabled & flag) != 0 ? "Attivo" : "Spento";
        add(description, text(detail, 13, muted, false), 4);
        row.addView(description, new LinearLayout.LayoutParams(0, -2, 1));
        Switch toggle = new Switch(this);
        toggle.setContentDescription(name);
        toggle.setChecked(supported && (capabilities.enabled & flag) != 0);
        toggle.setEnabled(supported && pendingFeature < 0 && state == BleWatchClient.State.READY);
        toggle.setOnCheckedChangeListener((button, on) -> {
            int seq = CompanionForegroundService.nextSeq();
            if (seq >= 0 && send(Protocol.encodeDeviceSet(seq, flag, on))) {
                pendingFeature = seq;
                timer.postDelayed(statusTimeout, 5000);
            }
            render();
        });
        row.addView(toggle);
        row.setMinimumHeight(dp(66));
        card.addView(row);
    }

    private void renderEffects() {
        if (effectsPanel == null) buildEffectsPanel();
        rebuildEffectControls();
        add(body, effectsPanel, 8);
        // A WebView that was off screen has not been advancing: start the show from the top.
        playEffect();
    }

    private void buildEffectsPanel() {
        effectsPanel = column();
        effectsPanel.addView(text("Come appare sull’orologio quando arriva uno zap o un like "
                + "da Outkast e Mialuna.", 14, muted, false));

        FrameLayout frame = new FrameLayout(this);
        GradientDrawable screen = new GradientDrawable();
        screen.setColor(Color.BLACK);
        screen.setCornerRadius(dp(28));
        screen.setStroke(dp(2), line);
        frame.setBackground(screen);
        frame.setClipToOutline(true);

        effectsWeb = new WebView(this);
        WebSettings web = effectsWeb.getSettings();
        // The page is a local asset and needs no network, file or content access.
        web.setJavaScriptEnabled(true);
        web.setAllowFileAccess(false);
        web.setAllowContentAccess(false);
        web.setBlockNetworkLoads(true);
        web.setDomStorageEnabled(false);
        web.setSupportZoom(false);
        effectsWeb.setBackgroundColor(Color.BLACK);
        effectsWeb.setOverScrollMode(View.OVER_SCROLL_NEVER);
        effectsWeb.setVerticalScrollBarEnabled(false);
        effectsWeb.setContentDescription("Anteprima dell’animazione sull’orologio");
        effectsWeb.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                return true;
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                effectsLoaded = true;
                if (effectsPending != null) {
                    view.evaluateJavascript(effectsPending, null);
                    effectsPending = null;
                }
            }
        });
        frame.addView(effectsWeb, new FrameLayout.LayoutParams(-1, -1));
        effectsLoaded = false;
        effectsWeb.loadUrl(FX_PAGE);

        // Same aspect as the watch face (390 x 450), capped on wide screens.
        int width = Math.min(dp(340), getResources().getDisplayMetrics().widthPixels - dp(48));
        LinearLayout.LayoutParams size = new LinearLayout.LayoutParams(width, width * 450 / 390);
        size.topMargin = dp(14);
        size.gravity = Gravity.CENTER_HORIZONTAL;
        effectsPanel.addView(frame, size);

        effectsControls = column();
        add(effectsPanel, effectsControls, 8);
    }

    private void rebuildEffectControls() {
        effectsControls.removeAllViews();
        boolean zap = "zap".equals(fxKind);
        effectsControls.addView(text("Effetto", 13, muted, false));
        add(effectsControls, chips(new String[]{"Fulmine · zap", "Cuore · like"}, zap ? 0 : 1, which -> {
            fxKind = which == 0 ? "zap" : "like";
            playEffect();
            rebuildEffectControls();
        }), 6);
        add(effectsControls, text("Client", 13, muted, false), 14);
        add(effectsControls, chips(new String[]{"Outkast", "Mialuna"}, "outkast".equals(fxClient) ? 0 : 1, which -> {
            fxClient = which == 0 ? "outkast" : "mialuna";
            playEffect();
            rebuildEffectControls();
        }), 6);
        if (zap) {
            long[] amounts = {21, 2100, 21000, 1000000};
            int selected = 2;
            for (int i = 0; i < amounts.length; i++) if (amounts[i] == fxAmount) selected = i;
            add(effectsControls, text("Importo in sats", 13, muted, false), 14);
            add(effectsControls, chips(new String[]{"21", "2,1k", "21k", "1M"}, selected, which -> {
                fxAmount = amounts[which];
                playEffect();
                rebuildEffectControls();
            }), 6);
        }
        Button replay = button("Riproduci", tint, accent);
        replay.setOnClickListener(v -> playEffect());
        add(effectsControls, replay, 18);
        boolean ready = state == BleWatchClient.State.READY;
        Button send = button(ready ? "Invia all’orologio" : "Invia all’orologio (non connesso)", surface, accent);
        send.setEnabled(ready);
        send.setOnClickListener(v -> sendEffectToWatch());
        add(effectsControls, send, 6);
    }

    LinearLayout chips(String[] labels, int selected, java.util.function.IntConsumer onPick) {
        LinearLayout row = new LinearLayout(this);
        for (int i = 0; i < labels.length; i++) {
            final int which = i;
            Button chip = button(labels[i], i == selected ? tint : surface, i == selected ? accent : muted);
            chip.setSelected(i == selected);
            chip.setOnClickListener(v -> onPick.accept(which));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, dp(48), 1);
            params.setMarginEnd(dp(i == labels.length - 1 ? 0 : 6));
            row.addView(chip, params);
        }
        return row;
    }

    private String effectAuthor() {
        boolean zap = "zap".equals(fxKind);
        if ("mialuna".equals(fxClient)) return zap ? "luna" : "giulia";
        return zap ? "npub1q...z4p" : "satoshi";
    }

    /** Runs the effect in the preview. Every value comes from the fixed choices above. */
    private void playEffect() {
        boolean zap = "zap".equals(fxKind);
        String note = zap ? "" : "mialuna".equals(fxClient) ? "liked your story" : "liked your note";
        String script = "SpellboundApp.play({kind:'" + fxKind + "',client:'" + fxClient + "',amount:"
                + (zap ? fxAmount : 0) + ",author:'" + effectAuthor() + "',note:'" + note + "'})";
        if (effectsWeb == null) return;
        if (effectsLoaded) effectsWeb.evaluateJavascript(script, null);
        else effectsPending = script;
    }

    /** Posts the same notification Outkast or Mialuna would produce, to play it on the watch. */
    private void sendEffectToWatch() {
        int seq = CompanionForegroundService.nextSeq();
        if (seq < 0) return;
        boolean zap = "zap".equals(fxKind);
        boolean mialuna = "mialuna".equals(fxClient);
        String sats = String.format(Locale.US, "%,d", fxAmount);
        String text = zap
                ? (mialuna ? "sent you " + sats + " sats" : "zapped your note for a total of " + sats + " sats")
                : (mialuna ? "liked your story" : "liked your note");
        long id = 0xFE000000L + (fxSent++ & 0xFFFFFFL);
        byte[] frame = Protocol.encodeNotifyPost(seq, id, System.currentTimeMillis() / 1000L,
                mialuna ? "Mialuna" : "Outkast", effectAuthor(), text, Collections.<String>emptyList(),
                zap ? Protocol.NOTIFY_CAT_ZAP : Protocol.NOTIFY_CAT_LIKE, zap ? fxAmount : 0L);
        if (send(frame)) message("Inviato all’orologio");
    }

    private void renderNostr() {
        heading("Nostr", "Identità e firma sul telefono");
        String method = identity.method();
        LinearLayout identityCard = card(0xFF161619, 24);
        GradientDrawable gradient = new GradientDrawable(GradientDrawable.Orientation.TL_BR,
                new int[]{AppTheme.mix(bright, 0xFF161619, .17f), 0xFF161619});
        gradient.setCornerRadius(dp(24));
        gradient.setStroke(dp(1), AppTheme.mix(bright, 0xFF161619, .32f));
        identityCard.setBackground(gradient);
        LinearLayout lead = new LinearLayout(this);
        lead.setGravity(Gravity.CENTER_VERTICAL);
        Icon signal = new Icon("nostr", bright);
        signal.setBackground(shape(AppTheme.mix(bright, 0xFF161619, .26f), 12));
        lead.addView(signal, new LinearLayout.LayoutParams(dp(42), dp(42)));
        TextView title = text(method.isEmpty() ? "Collega la tua identità" : identityMethod(method),
                21, Color.WHITE, true);
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(0, -2, 1);
        titleParams.setMarginStart(dp(11));
        lead.addView(title, titleParams);
        identityCard.addView(lead);
        if (method.isEmpty()) {
            add(identityCard, text("Entra con il tuo firmatario o usa una chiave pubblica in sola lettura.",
                    14, 0xFFD9D6D4, false), 12);
            Button amber = primary("Accedi con Amber", identity::loginAmber);
            amber.setEnabled(!identity.busy());
            add(identityCard, amber, 14);
        } else {
            TextView publicKey = text(identity.npub(), 13, AppTheme.mix(bright, Color.WHITE, .65f), false);
            publicKey.setTypeface(Typeface.MONOSPACE);
            publicKey.setTextIsSelectable(true);
            add(identityCard, publicKey, 13);
            Button copy = button("Copia npub", AppTheme.mix(bright, 0xFF161619, .24f), AppTheme.mix(bright, Color.WHITE, .22f));
            copy.setOnClickListener(v -> {
                ClipboardManager clipboard = getSystemService(ClipboardManager.class);
                if (clipboard != null) {
                    clipboard.setPrimaryClip(ClipData.newPlainText("Nostr npub", identity.npub()));
                    if (Build.VERSION.SDK_INT < 33) message("npub copiato.");
                }
            });
            add(identityCard, copy, 10);
        }
        add(body, identityCard, 17);
        if (identity.busy()) {
            LinearLayout pending = card(surface, 17);
            TextView wait = text("In attesa del firmatario…", 15, foreground, true);
            wait.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            pending.addView(wait);
            Button cancel = button("Annulla", tint, accent);
            cancel.setOnClickListener(v -> identity.cancelActive());
            add(pending, cancel, 8);
            add(body, pending, 11);
        }

        if (method.isEmpty()) {
            add(body, identityOption("nostr", "Bunker", "Firmatario remoto via NIP‑46",
                    () -> askIdentity("bunker", "Collega un bunker", "bunker://…",
                            "Il telefono contatta i relay del firmatario dopo la conferma.")), 12);
            add(body, identityOption("mark", "Chiave privata", "Importa nsec sul telefono",
                    () -> askIdentity("nsec", "Importa chiave privata", "nsec1…",
                            "La chiave viene cifrata sul telefono con Android Keystore.")), 7);
            add(body, identityOption("watch", "Sola lettura", "Accedi con npub",
                    () -> askIdentity("npub", "Apri un’identità pubblica", "npub1…",
                            "Usa il profilo pubblico. La firma è disattivata.")), 7);
        } else {
            LinearLayout actions = card(surface, 20);
            if (!"npub".equals(method)) {
                Button verify = button("Verifica firma", tint, accent);
                verify.setEnabled(!identity.busy());
                verify.setOnClickListener(v -> identity.checkSignature());
                actions.addView(verify);
                add(actions, text(identity.signatureConfirmed() ? "Firma verificata · evento mai pubblicato"
                        : "Firma una prova locale senza pubblicarla su Nostr.", 13,
                        identity.signatureConfirmed() ? (dark ? 0xFF8EE6A7 : 0xFF247A45) : muted, false), 7);
            }
            Button logout = button("Esci dall’identità Nostr", surface, foreground);
            logout.setOnClickListener(v -> new AlertDialog.Builder(this).setTitle("Rimuovere l’identità?")
                    .setMessage("La sessione e le eventuali chiavi salvate saranno rimosse da SpellboundFit.")
                    .setNegativeButton("Annulla", null).setPositiveButton("Esci", (dialog, which) -> identity.logout()).show());
            add(actions, logout, "npub".equals(method) ? 0 : 10);
            add(body, actions, 12);
        }
    }

    private String identityMethod(String method) {
        return switch (method) {
            case "amber" -> "Collegato con Amber";
            case "bunker" -> "Bunker collegato";
            case "nsec" -> "Chiave locale";
            default -> "Profilo in sola lettura";
        };
    }

    private LinearLayout identityOption(String icon, String name, String detail, Runnable action) {
        LinearLayout item = route(icon, name, detail, NOSTR);
        item.setEnabled(!identity.busy());
        item.setOnClickListener(v -> action.run());
        return item;
    }

    private void askIdentity(String method, String title, String hint, String explanation) {
        boolean sensitive = !"npub".equals(method);
        LinearLayout form = column();
        form.setPadding(dp(22), dp(6), dp(22), dp(4));
        form.addView(text(explanation, 14, muted, false));
        EditText key = field(hint, InputType.TYPE_CLASS_TEXT | (sensitive
                ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD));
        key.setImeOptions(android.view.inputmethod.EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        key.setFilters(new android.text.InputFilter[]{new android.text.InputFilter.LengthFilter(8192)});
        add(form, key, 9);
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle(title).setView(form)
                .setNegativeButton("Annulla", null).setPositiveButton("Continua", null).create();
        if (sensitive && dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.setOnShowListener(v -> {
            if (sensitive && dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
            dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(button -> {
                String value = key.getText().toString().trim();
                if (value.isEmpty()) {
                    key.setError("Inserisci " + hint);
                    return;
                }
                key.getText().clear();
                dialog.dismiss();
                identity.login(method, value);
            });
        });
        dialog.show();
    }

    private void authorizeSigner(String address) {
        Uri uri = Uri.parse(address);
        new AlertDialog.Builder(this).setTitle("Autorizzazione del firmatario")
                .setMessage("Apri " + uri.getHost() + " per confermare la richiesta del bunker.")
                .setNegativeButton("Annulla accesso", (dialog, which) -> identity.cancelActive())
                .setPositiveButton("Apri nel browser", (dialog, which) -> {
                    try {
                        startActivity(new Intent(Intent.ACTION_VIEW, uri).addCategory(Intent.CATEGORY_BROWSABLE));
                    } catch (android.content.ActivityNotFoundException error) {
                        message("Nessun browser disponibile.");
                    }
                }).show();
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (FaceStudio.handlesRequest(requestCode)) studio().onActivityResult(requestCode, resultCode, data);
        else identity.onActivityResult(requestCode, resultCode, data);
    }

    private void renderSettings() {
        LinearLayout device = card(surface, 24);
        device.addView(text("Associazione", 19, foreground, true));
        add(device, text(pairing.hasPairing() ? pairing.address() : "Nessun dispositivo associato",
                14, muted, false), 6);
        Button pair = button(pairing.hasPairing() ? "Modifica associazione" : "Associa orologio", tint, accent);
        pair.setOnClickListener(v -> showPairing());
        add(device, pair, 14);
        if (pairing.hasPairing()) {
            Button forget = button("Rimuovi associazione", surface, accent);
            forget.setOnClickListener(v -> new AlertDialog.Builder(this).setTitle("Rimuovere l’associazione?")
                    .setMessage("La chiave salvata verrà eliminata dal telefono.")
                    .setNegativeButton("Annulla", null).setPositiveButton("Rimuovi", (dialog, which) -> forget())
                    .show());
            add(device, forget, 6);
        }
        if (pairing.hasPairing()) {
            boolean linked = state == BleWatchClient.State.READY;
            add(device, text("Chiamate e dettatura sull’orologio", 15, foreground, true), 14);
            add(device, text("Per rispondere e parlare dall’orologio, associa qui: "
                    + "telefono e orologio mostreranno lo stesso numero.", 13, muted, false), 4);
            Button calls = button(linked ? "Associa per le chiamate" : "Associa per le chiamate (non connesso)", surface, accent);
            calls.setEnabled(linked);
            calls.setOnClickListener(v -> ensureBluetooth(true, () -> {
                if (!CompanionForegroundService.pairForCalls(this::message)) {
                    message("L’orologio non è connesso");
                }
            }));
            add(device, calls, 8);
            boolean names = checkSelfPermission(Manifest.permission.READ_CONTACTS) == PackageManager.PERMISSION_GRANTED;
            Button contacts = button(names ? "Contatti: nome di chi chiama consentito"
                    : "Consenti i contatti (nome di chi chiama)", surface, accent);
            contacts.setEnabled(!names);
            contacts.setOnClickListener(v -> requestPermissions(
                    new String[]{Manifest.permission.READ_CONTACTS}, REQUEST_CONTACTS));
            add(device, contacts, 8);
            boolean mic = checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED;
            Button micButton = button(mic ? "Dettatura: microfono consentito" : "Consenti il microfono per la dettatura", surface, accent);
            micButton.setEnabled(!mic);
            micButton.setOnClickListener(v -> requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, REQUEST_RECORD_AUDIO));
            if (SpeechModel.supported()) {
                boolean model = SpeechModel.installed(this);
                int percent = SpeechModel.progress();
                Button modelButton = button(model ? "Dettatura: modello vocale pronto"
                        : percent >= 0 ? "Scarico il modello vocale: " + percent + "%"
                        : "Scarica il modello vocale (" + SpeechModel.BYTES / 1_000_000 + " MB)", surface, accent);
                modelButton.setEnabled(!model && percent < 0);
                modelButton.setOnClickListener(v -> {
                    modelButton.setEnabled(false);
                    SpeechModel.download(this, text -> {
                        message(text);
                        if (SpeechModel.progress() >= 0) {
                            modelButton.setText("Scarico il modello vocale: " + SpeechModel.progress() + "%");
                        } else if (!isDestroyed()) {
                            render();
                        }
                    });
                });
                add(device, modelButton, 8);
                if (!model) {
                    add(device, text("Il testo lo scrive il telefono, senza rete. Il modello si scarica una volta sola da Hugging Face (Parakeet di NVIDIA, licenza CC BY 4.0).",
                            13, muted, false), 4);
                }
            } else {
                add(device, micButton, 8);
            }
        }
        add(body, device, 18);
        LinearLayout bridge = card(surface, 24);
        bridge.addView(text("Notifiche universali e Roadstr", 19, foreground, true));
        add(bridge, text("Le notifiche del telefono arrivano sull’orologio. Scegli tu quali app possono mandarle.", 14, muted, false), 6);
        Button permission = button("Accesso alle notifiche", tint, accent);
        permission.setOnClickListener(v -> startActivity(new Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS)));
        add(bridge, permission, 14);
        boolean ready = state == BleWatchClient.State.READY;
        Button testNotif = button(ready ? "Invia notifica di test" : "Invia notifica di test (non connesso)", surface, accent);
        testNotif.setEnabled(ready);
        testNotif.setOnClickListener(v -> {
            int seq = CompanionForegroundService.nextSeq();
            if (seq >= 0 && send(Protocol.encodeNotifyPost(seq, 0xFD000001L, System.currentTimeMillis() / 1000L,
                    "SpellboundFit", "Collegamento attivo", "Notifica di prova dal telefono",
                    Collections.<String>emptyList()))) {
                message("Notifica di prova inviata");
            }
        });
        add(bridge, testNotif, 8);
        Button apps = button("Scegli le app", tint, accent);
        apps.setOnClickListener(v -> new NotificationAppsDialog(this).show());
        add(bridge, apps, 8);
        add(body, bridge, 14);
        renderAppearance();
        add(body, donationTile(), 18);
    }

    /** Light, dark or the system's, and the accent: applied by recreating the screen. */
    private void renderAppearance() {
        LinearLayout look = card(surface, 24);
        look.addView(text("Aspetto", 19, foreground, true));
        add(look, text("Tema", 13, muted, false), 12);
        int mode = AppTheme.mode(this);
        add(look, chips(new String[]{"Sistema", "Chiaro", "Scuro"}, mode, which -> {
            if (which == AppTheme.mode(this)) return;
            AppTheme.setMode(this, which);
            recreate();
        }), 6);
        add(look, text("Colore principale · " + AppTheme.NAMES[AppTheme.accent(this)], 13, muted, false), 16);
        int selected = AppTheme.accent(this);
        for (int rowStart = 0; rowStart < AppTheme.BRIGHT.length; rowStart += 5) {
            LinearLayout row = new LinearLayout(this);
            for (int i = rowStart; i < rowStart + 5; i++) {
                final int index = i;
                int swatchColor = dark ? AppTheme.BRIGHT[i] : AppTheme.DEEP[i];
                View swatch = new View(this);
                GradientDrawable dot = new GradientDrawable();
                dot.setShape(GradientDrawable.OVAL);
                dot.setColor(swatchColor);
                // The chosen one wears a ring in the text colour, with a gap of the card's colour.
                dot.setStroke(dp(i == selected ? 3 : 0), surface);
                swatch.setBackground(new android.graphics.drawable.LayerDrawable(new android.graphics.drawable.Drawable[]{
                        ring(i == selected ? foreground : Color.TRANSPARENT), dot}));
                swatch.setContentDescription("Colore " + AppTheme.NAMES[i] + (i == selected ? ", scelto" : ""));
                swatch.setFocusable(true);
                swatch.setOnClickListener(v -> {
                    if (index == AppTheme.accent(this)) return;
                    AppTheme.setAccent(this, index);
                    recreate();
                });
                FrameLayout cell = new FrameLayout(this);
                FrameLayout.LayoutParams size = new FrameLayout.LayoutParams(dp(44), dp(44), Gravity.CENTER);
                cell.addView(swatch, size);
                row.addView(cell, new LinearLayout.LayoutParams(0, dp(52), 1));
            }
            add(look, row, rowStart == 0 ? 8 : 2);
        }
        add(body, look, 14);
    }

    private GradientDrawable ring(int color) {
        GradientDrawable ring = new GradientDrawable();
        ring.setShape(GradientDrawable.OVAL);
        ring.setColor(Color.TRANSPARENT);
        ring.setStroke(dp(2), color);
        return ring;
    }

    /** Lightning tips to the author: opens a wallet, or copies the address when none is installed. */
    private LinearLayout donationTile() {
        LinearLayout tile = new LinearLayout(this);
        tile.setGravity(Gravity.CENTER_VERTICAL);
        tile.setPadding(dp(16), dp(13), dp(16), dp(13));
        GradientDrawable fill = new GradientDrawable();
        fill.setColor(surface);
        fill.setCornerRadius(dp(18));
        fill.setStroke(dp(1), AppTheme.mix(accent, surface, .45f));
        tile.setBackground(new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000), fill, null));
        tile.addView(new Icon("spark", accent), new LinearLayout.LayoutParams(dp(22), dp(22)));
        LinearLayout copy = column();
        copy.addView(text("Sostieni SpellboundFit", 14, foreground, true));
        add(copy, text(LIGHTNING_ADDRESS, 12, muted, false), 2);
        LinearLayout.LayoutParams copyParams = new LinearLayout.LayoutParams(0, -2, 1);
        copyParams.setMarginStart(dp(12));
        tile.addView(copy, copyParams);
        tile.addView(new Icon("arrow", accent), new LinearLayout.LayoutParams(dp(18), dp(18)));
        tile.setContentDescription("Sostieni SpellboundFit con Lightning, " + LIGHTNING_ADDRESS);
        tile.setFocusable(true);
        tile.setOnClickListener(v -> {
            try {
                startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse("lightning:" + LIGHTNING_ADDRESS)));
            } catch (android.content.ActivityNotFoundException noWallet) {
                ClipboardManager clipboard = getSystemService(ClipboardManager.class);
                if (clipboard != null) {
                    clipboard.setPrimaryClip(ClipData.newPlainText("Lightning address", LIGHTNING_ADDRESS));
                }
                message("Nessun wallet Lightning: indirizzo " + LIGHTNING_ADDRESS + " copiato");
            }
        });
        return tile;
    }

    private String status() {
        switch (state) {
            case CONNECTING: return "Connessione Bluetooth (servizio attivo)";
            case AUTHENTICATING: return "Verifica chiavi FIPS 140-3";
            case READY: return protocolVersion >= 3 ? "Connessione cifrata attiva (v3 FIPS 140-3)"
                    : protocolVersion == 2 ? "Connessione cifrata attiva (v2 X25519)"
                    : "Connessione cifrata attiva (v1)";
            case FAILED: return "Riconnessione automatica in corso…";
            default: return pairing.hasPairing() ? "Disconnesso" : "Da associare";
        }
    }

    private BleWatchClient pairClient;

    /** Pairing by comparing a six-digit number: nothing to type, nothing to copy. */
    private void showPairing() {
        LinearLayout form = column();
        form.setPadding(dp(24), dp(6), dp(24), dp(8));
        TextView intro = text("Sull’orologio apri Impostazioni → Associa telefono. Poi scegli qui il tuo orologio.",
                14, muted, false);
        form.addView(intro);
        TextView scanStatus = text("", 13, muted, false);
        LinearLayout devices = column();
        Button find = button("Cerca l’orologio", tint, accent);
        add(form, find, 12);
        add(form, scanStatus, 6);
        form.addView(devices);
        TextView code = text("", 40, foreground, true);
        code.setGravity(Gravity.CENTER);
        code.setVisibility(View.GONE);
        add(form, code, 12);
        TextView hint = text("", 14, muted, false);
        hint.setGravity(Gravity.CENTER);
        form.addView(hint);

        boolean[] paired = {false};
        String[] chosen = {null};
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle("Associa orologio").setView(form)
                .setNegativeButton("Annulla", null).setNeutralButton("Chiave manuale", null)
                .setPositiveButton("Corrisponde", null).create();
        dialog.getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE);

        Runnable idle = () -> {
            code.setVisibility(View.GONE);
            dialog.getButton(AlertDialog.BUTTON_POSITIVE).setVisibility(View.GONE);
            devices.removeAllViews();
        };
        Runnable closePairClient = () -> {
            BleWatchClient client = pairClient;
            pairClient = null;
            if (client != null) client.disconnect();
        };
        BleWatchClient.PairingListener listener = new BleWatchClient.PairingListener() {
            @Override
            public void onPairingCode(String digits) {
                runOnUiThread(() -> {
                    code.setText(digits.substring(0, 3) + " " + digits.substring(3));
                    code.setVisibility(View.VISIBLE);
                    hint.setText("Sull’orologio c’è lo stesso numero? Tocca Corrisponde qui e Uguale sull’orologio.");
                    scanStatus.setText("");
                    Button yes = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
                    yes.setEnabled(true);
                    yes.setVisibility(View.VISIBLE);
                });
            }

            @Override
            public void onPaired(byte[] psk) {
                runOnUiThread(() -> {
                    try {
                        pairing.save(chosen[0], psk);
                        paired[0] = true;
                    } catch (GeneralSecurityException | IOException error) {
                        message("Impossibile salvare la chiave cifrata.");
                    } finally {
                        Arrays.fill(psk, (byte) 0);
                    }
                    closePairClient.run();
                    dialog.dismiss();
                    if (paired[0]) {
                        message("Orologio associato");
                        connect();
                    }
                    render();
                });
            }

            @Override
            public void onPairingFailed(int reason) {
                runOnUiThread(() -> {
                    closePairClient.run();
                    idle.run();
                    code.setVisibility(View.GONE);
                    hint.setText(pairingFailure(reason));
                });
            }
        };

        find.setOnClickListener(v -> ensureBluetooth(true, () -> {
            idle.run();
            hint.setText("");
            startScan(mac -> {
                chosen[0] = mac;
                stopScan();
                devices.removeAllViews();
                scanStatus.setText("Associazione con " + mac + "…");
                CompanionForegroundService.stopConnection(this); // the watch talks to one phone at a time
                closePairClient.run();
                pairClient = BleWatchClient.forPairing(listener);
                try {
                    pairClient.connect(this, adapter.getRemoteDevice(mac));
                } catch (IllegalArgumentException error) {
                    listener.onPairingFailed(BleWatchClient.FAILED_LINK);
                }
            }, devices, scanStatus);
        }));
        dialog.setOnDismissListener(ignored -> {
            stopScan();
            closePairClient.run();
            if (!paired[0] && pairing.hasPairing()) connect();
        });
        dialog.setOnShowListener(ignored -> {
            Button yes = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
            yes.setVisibility(View.GONE);
            yes.setOnClickListener(v -> {
                BleWatchClient client = pairClient;
                if (client != null && client.confirmPairing()) {
                    yes.setEnabled(false);
                    hint.setText("Ora tocca Uguale sull’orologio.");
                }
            });
            dialog.getButton(AlertDialog.BUTTON_NEGATIVE).setOnClickListener(v -> {
                BleWatchClient client = pairClient;
                if (client != null) client.rejectPairing();
                dialog.dismiss();
            });
            dialog.getButton(AlertDialog.BUTTON_NEUTRAL).setOnClickListener(v -> {
                dialog.dismiss();
                showPairingKey();
            });
            find.performClick();
        });
        dialog.show();
    }

    private static String pairingFailure(int reason) {
        switch (reason) {
            case PairingHandshake.ABORT_CLOSED:
                return "L’orologio non è in modalità associazione. Apri Impostazioni → Associa telefono e riprova.";
            case PairingHandshake.ABORT_REJECTED:
                return "Associazione annullata: i numeri non coincidevano.";
            case PairingHandshake.ABORT_TIMEOUT:
                return "Tempo scaduto. Riavvia l’associazione dall’orologio.";
            case PairingHandshake.ABORT_BUSY:
                return "L’orologio sta già associando un altro telefono.";
            case PairingHandshake.ABORT_TRIES:
                return "Troppi tentativi. Riavvia l’associazione dall’orologio.";
            case BleWatchClient.FAILED_LINK:
                return "Collegamento Bluetooth perso. Riprova.";
            default:
                return "Scambio non valido. Riprova.";
        }
    }

    /** The old way: the watch's 64-character key typed or pasted in. Kept for watches paired from the console. */
    private void showPairingKey() {
        LinearLayout form = column();
        form.setPadding(dp(24), dp(6), dp(24), dp(8));
        EditText address = field("Indirizzo Bluetooth del watch", InputType.TYPE_CLASS_TEXT);
        address.setText(pairing.address());
        form.addView(address);
        TextView scanStatus = text("", 13, muted, false);
        LinearLayout devices = column();
        Button find = button("Cerca via Bluetooth", tint, accent);
        find.setOnClickListener(v -> ensureBluetooth(true, () -> startScan(mac -> address.setText(mac), devices, scanStatus)));
        add(form, find, 6);
        add(form, scanStatus, 6);
        form.addView(devices);
        EditText psk = field("Chiave del watch · 64 caratteri", InputType.TYPE_CLASS_TEXT
                | InputType.TYPE_TEXT_VARIATION_PASSWORD | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        add(form, psk, 10);
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle("Associa orologio").setView(form)
                .setNegativeButton("Annulla", null).setPositiveButton("Salva", null).create();
        dialog.getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE);
        dialog.setOnDismissListener(ignored -> stopScan());
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE)
                .setOnClickListener(v -> {
                    String mac = address.getText().toString().trim().toUpperCase(Locale.ROOT);
                    if (!BluetoothAdapter.checkBluetoothAddress(mac)) {
                        address.setError("Inserisci un indirizzo Bluetooth valido");
                        return;
                    }
                    byte[] key;
                    try {
                        key = PairingStore.parse(psk.getText().toString());
                    } catch (IllegalArgumentException error) {
                        psk.setError("Usa la chiave privata del watch, in 64 caratteri esadecimali");
                        return;
                    }
                    try {
                        pairing.save(mac, key);
                        disconnect();
                        psk.getText().clear();
                        dialog.dismiss();
                        render();
                    } catch (GeneralSecurityException | IOException error) {
                        message("Impossibile salvare la chiave cifrata.");
                    } finally {
                        Arrays.fill(key, (byte) 0);
                    }
                }));
        dialog.show();
    }

    private void connect() {
        if (!pairing.hasPairing()) return;
        CompanionForegroundService.startConnection(this);
    }

    private void disconnect() {
        CompanionForegroundService.stopConnection(this);
        timer.removeCallbacks(statusTimeout);
        timer.removeCallbacks(clockTimeout);
        pendingFeature = pendingClock = -1;
        telemetry = null;
        capabilities = null;
        state = BleWatchClient.State.IDLE;
        protocolVersion = 0;
        render();
    }

    private void forget() {
        disconnect();
        try {
            pairing.clear();
            render();
        } catch (GeneralSecurityException | IOException error) {
            message("Impossibile rimuovere l’associazione.");
        }
    }

    private void ensureBluetooth(boolean scanning, Runnable action) {
        if (adapter == null) {
            message("Bluetooth non disponibile sul telefono");
            return;
        }
        String[] required = Build.VERSION.SDK_INT >= 31
                ? (scanning ? new String[]{Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT}
                            : new String[]{Manifest.permission.BLUETOOTH_CONNECT})
                : (scanning ? new String[]{Manifest.permission.ACCESS_FINE_LOCATION} : new String[0]);
        for (String permission : required) {
            if (checkSelfPermission(permission) != PackageManager.PERMISSION_GRANTED) {
                permissionAction = () -> ensureBluetooth(scanning, action);
                requestPermissions(required, REQUEST_BLE);
                return;
            }
        }
        if (!adapter.isEnabled()) {
            startActivity(new Intent(BluetoothAdapter.ACTION_REQUEST_ENABLE));
            return;
        }
        action.run();
    }

    @Override
    public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        if (code == REQUEST_CONTACTS) {
            boolean granted = results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED;
            message(granted ? "Le chiamate mostreranno il nome salvato" : "Senza contatti si vede solo il numero");
            render();
            return;
        }
        if (code == REQUEST_RECORD_AUDIO) {
            boolean granted = results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED;
            message(granted ? "Microfono consentito: riavvio il collegamento" : "Senza microfono la dettatura non funziona");
            if (granted && pairing.hasPairing()) {
                // The service restarts with the microphone type, now in the foreground.
                CompanionForegroundService.startConnection(this);
            }
            render();
            return;
        }
        if (code != REQUEST_BLE) return;
        Runnable action = permissionAction;
        permissionAction = null;
        if (results.length == 0) return;
        for (int result : results) {
            if (result != PackageManager.PERMISSION_GRANTED) {
                message("Autorizzazione Bluetooth o di ricerca mancante");
                return;
            }
        }
        if (action != null) action.run();
    }

    private Runnable scanTimeout;

    private void startScan(java.util.function.Consumer<String> pick, LinearLayout results, TextView label) {
        stopScan();
        results.removeAllViews();
        scanner = adapter.getBluetoothLeScanner();
        if (scanner == null) {
            label.setText("Ricerca Bluetooth non disponibile");
            return;
        }
        Set<String> seen = new HashSet<>();
        scan = new ScanCallback() {
            @Override
            public void onScanResult(int type, ScanResult result) {
                runOnUiThread(() -> {
                    if (scan != this || seen.size() >= 5) return;
                    String mac = result.getDevice().getAddress();
                    if (!seen.add(mac)) return;
                    label.setText("Seleziona un orologio");
                    Button option = button(mac, tint, accent);
                    option.setOnClickListener(v -> {
                        stopScan();
                        results.removeAllViews();
                        label.setText("Dispositivo selezionato");
                        pick.accept(mac);
                    });
                    results.addView(option);
                });
            }

            @Override
            public void onScanFailed(int code) {
                runOnUiThread(() -> {
                    if (scan == this) {
                        stopScan();
                        label.setText("Ricerca Bluetooth non riuscita");
                    }
                });
            }
        };
        label.setText("Ricerca in corso…");
        scanTimeout = () -> {
            stopScan();
            if (seen.isEmpty()) label.setText("Nessun orologio trovato");
        };
        try {
            ScanFilter filter = new ScanFilter.Builder().setServiceUuid(new ParcelUuid(BleWatchClient.SERVICE_UUID)).build();
            scanner.startScan(Collections.singletonList(filter),
                    new ScanSettings.Builder().setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY).build(), scan);
            timer.postDelayed(scanTimeout, 12000);
        } catch (SecurityException | IllegalStateException error) {
            stopScan();
            label.setText("Ricerca Bluetooth non disponibile");
        }
    }

    private void stopScan() {
        if (scanTimeout != null) {
            timer.removeCallbacks(scanTimeout);
            scanTimeout = null;
        }
        if (scanner != null && scan != null) {
            try {
                scanner.stopScan(scan);
            } catch (SecurityException ignored) {
                // Permission may have been revoked during the scan.
            }
        }
        scanner = null;
        scan = null;
    }

    private final Runnable statusTimeout = () -> {
        pendingFeature = -1;
        message("Il watch non ha confermato il comando");
        render();
    };

    private final Runnable clockTimeout = () -> {
        pendingClock = -1;
        message("Il watch non ha confermato la sincronizzazione");
        render();
    };

    private boolean send(byte[] frame) {
        if (CompanionForegroundService.sendFrame(frame)) return true;
        message("Comando non inviato");
        return false;
    }

    private void queryStatus() {
        int seq = CompanionForegroundService.nextSeq();
        if (seq >= 0) send(Protocol.encodeDeviceQuery(seq));
    }

    @Override
    public void onServiceStateChanged(BleWatchClient.State newState, int protoVer) {
        runOnUiThread(() -> {
            if (isDestroyed()) return;
            state = newState;
            protocolVersion = protoVer;
            if (state != BleWatchClient.State.READY) {
                timer.removeCallbacks(statusTimeout);
                timer.removeCallbacks(clockTimeout);
                pendingFeature = pendingClock = -1;
                telemetry = null;
                capabilities = null;
            }
            render();
        });
    }

    @Override
    public void onServiceTelemetry(Protocol.Telemetry status) {
        runOnUiThread(() -> {
            if (isDestroyed()) return;
            telemetry = status;
            render();
        });
    }

    @Override
    public void onServiceDeviceStatus(int seq, Protocol.DeviceStatus status) {
        runOnUiThread(() -> {
            if (isDestroyed()) return;
            if (pendingFeature == seq) {
                timer.removeCallbacks(statusTimeout);
                pendingFeature = -1;
            }
            capabilities = status;
            telemetry = status.telemetry;
            render();
        });
    }

    @Override
    public void onServiceReply(int seq, boolean accepted) {
        runOnUiThread(() -> {
            if (isDestroyed()) return;
            if (pendingClock == seq) {
                timer.removeCallbacks(clockTimeout);
                pendingClock = -1;
                message(accepted ? "Ora sincronizzata" : "Il watch ha rifiutato la sincronizzazione");
                render();
            } else if (pendingFeature == seq && !accepted) {
                timer.removeCallbacks(statusTimeout);
                pendingFeature = -1;
                message("Comando sensore rifiutato");
                render();
            }
        });
    }

    /** The native Nostr code; its ask() serves the store too. */
    NostrIdentity nostr() {
        return identity;
    }

    int dp(float value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    LinearLayout column() {
        LinearLayout view = new LinearLayout(this);
        view.setOrientation(LinearLayout.VERTICAL);
        return view;
    }

    LinearLayout card(int fill, int radius) {
        LinearLayout view = column();
        view.setPadding(dp(16), dp(14), dp(16), dp(14));
        view.setBackground(shape(fill, radius));
        return view;
    }

    GradientDrawable shape(int fill, int radius) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(fill);
        drawable.setCornerRadius(dp(radius));
        if (fill == surface) drawable.setStroke(dp(1), line);
        return drawable;
    }

    TextView text(String value, int size, int color, boolean emphasis) {
        TextView view = new TextView(this);
        view.setText(value);
        view.setTextSize(size);
        view.setTextColor(color);
        view.setTypeface(Typeface.create(emphasis ? "sans-serif-medium" : "sans-serif", Typeface.NORMAL));
        return view;
    }

    Button button(String label, int fill, int color) {
        Button view = new Button(this);
        view.setText(label);
        view.setAllCaps(false);
        view.setTextSize(14);
        view.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        view.setMinHeight(dp(48));
        view.setMinWidth(0);
        view.setPadding(dp(8), dp(6), dp(8), dp(6));
        view.setStateListAnimator(null);
        styleButton(view, fill, color);
        return view;
    }

    EditText field(String hint, int inputType) {
        EditText field = new EditText(this);
        field.setSingleLine(true);
        field.setInputType(inputType);
        field.setHint(hint);
        field.setSaveEnabled(false);
        field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        return field;
    }

    void add(LinearLayout parent, View child, int margin) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.topMargin = dp(margin);
        parent.addView(child, params);
    }

    private void section(String title) {
        add(body, text(title, 19, foreground, true), 22);
    }

    private void metric(LinearLayout parent, String label, String value) {
        LinearLayout tile = card(surface, 20);
        tile.setPadding(dp(10), dp(12), dp(10), dp(12));
        tile.addView(text(label, 12, muted, false));
        add(tile, text(value, 16, foreground, true), 5);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, -2, 1);
        params.setMarginEnd(dp(parent.getChildCount() == 2 ? 0 : 8));
        parent.addView(tile, params);
    }

    void message(String value) {
        Toast.makeText(this, value, Toast.LENGTH_SHORT).show();
    }

    Button primary(String label, Runnable action) {
        Button button = button(label, bright, INK);
        button.setOnClickListener(v -> action.run());
        return button;
    }

    RippleDrawable ripple(int fill, int radius) {
        return new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000),
                shape(fill, radius), null);
    }

    void styleButton(Button button, int fill, int color) {
        button.setBackground(ripple(fill, 11));
        button.setTextColor(new ColorStateList(new int[][]{
                new int[]{-android.R.attr.state_enabled}, new int[]{}},
                new int[]{muted, color}));
    }

    private final class Icon extends View {
        private final String kind;
        private final Paint ink = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final Path path = new Path();

        Icon(String kind, int color) {
            super(MainActivity.this);
            this.kind = kind;
            ink.setColor(color);
            ink.setStrokeWidth(1.7f);
            ink.setStrokeCap(Paint.Cap.ROUND);
            ink.setStrokeJoin(Paint.Join.ROUND);
            setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        }

        private void line(Canvas canvas, float x, float y, float x2, float y2) {
            canvas.drawLine(x, y, x2, y2, ink);
        }

        private void poly(Canvas canvas, float... points) {
            path.rewind();
            path.moveTo(points[0], points[1]);
            for (int i = 2; i < points.length; i += 2) path.lineTo(points[i], points[i+1]);
            canvas.drawPath(path, ink);
        }

        @Override
        protected void onDraw(Canvas canvas) {
            super.onDraw(canvas);
            float size = Math.min(getWidth(), getHeight()) * .82f;
            canvas.save();
            canvas.translate((getWidth() - size) / 2, (getHeight() - size) / 2);
            canvas.scale(size / 24, size / 24);
            ink.setStyle(Paint.Style.STROKE);
            switch (kind) {
                case "mark", "spark" -> {
                    ink.setStyle(Paint.Style.FILL);
                    poly(canvas, 14, 2, 5, 13, 11, 13, 9, 22, 20, 10, 13, 10, 14, 2);
                }
                case "watch" -> {
                    canvas.drawCircle(12, 12, 6.7f, ink);
                    poly(canvas, 8, 6, 9.5f, 2.5f, 14.5f, 2.5f, 16, 6);
                    poly(canvas, 8, 18, 9.5f, 21.5f, 14.5f, 21.5f, 16, 18);
                    poly(canvas, 12, 8.6f, 12, 12, 15, 13.6f);
                    line(canvas, 20.6f, 10.1f, 20.6f, 13);
                }
                case "studio" -> {
                    canvas.drawRoundRect(3, 3, 21, 21, 4, 4, ink);
                    poly(canvas, 12, 6, 14.4f, 9.6f, 18, 12, 14.4f, 14.4f, 12, 18,
                            9.6f, 14.4f, 6, 12, 9.6f, 9.6f, 12, 6);
                }
                case "nostr" -> {
                    canvas.drawCircle(12, 4, 2.3f, ink);
                    canvas.drawCircle(5, 17.5f, 2.5f, ink);
                    canvas.drawCircle(19, 17.5f, 2.5f, ink);
                    line(canvas, 10.9f, 6.3f, 6, 15.1f);
                    line(canvas, 13.1f, 6.3f, 18, 15.1f);
                    line(canvas, 7.5f, 17.5f, 16.5f, 17.5f);
                }
                case "settings" -> {
                    for (int i = 0; i < 3; i++) {
                        int y = 6 + i * 6;
                        int x = i == 1 ? 15 : i == 0 ? 8 : 10;
                        line(canvas, 3, y, x - 2, y);
                        line(canvas, x + 2, y, 21, y);
                        canvas.drawCircle(x, y, 2, ink);
                    }
                }
                case "apps" -> {
                    for (int i = 0; i < 4; i++) {
                        float x = i % 2 == 0 ? 3.5f : 13.5f;
                        float y = i < 2 ? 3.5f : 13.5f;
                        canvas.drawRoundRect(x, y, x + 7, y + 7, 2, 2, ink);
                    }
                }
                case "pulse" -> poly(canvas, 2, 12, 6, 12, 9, 6, 13, 18, 16, 10, 18, 12, 22, 12);
                case "bio" -> {
                    path.rewind();
                    path.moveTo(12, 20.5f);
                    path.cubicTo(4, 15, 2.5f, 11, 2.5f, 8.2f);
                    path.cubicTo(2.5f, 5.2f, 4.8f, 3.2f, 7.4f, 3.2f);
                    path.cubicTo(9.4f, 3.2f, 11, 4.4f, 12, 6.1f);
                    path.cubicTo(13, 4.4f, 14.6f, 3.2f, 16.6f, 3.2f);
                    path.cubicTo(19.2f, 3.2f, 21.5f, 5.2f, 21.5f, 8.2f);
                    path.cubicTo(21.5f, 11, 20, 15, 12, 20.5f);
                    canvas.drawPath(path, ink);
                    poly(canvas, 5.5f, 11, 9, 11, 10.5f, 8.2f, 13, 13.8f, 14.5f, 11, 18.5f, 11);
                }
                default -> poly(canvas, 9, 6, 15, 12, 9, 18);
            }
            canvas.restore();
        }
    }

    private final class WatchGlyph extends View {
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final RectF dial = new RectF(13, 24, 107, 118);
        private final Path spark = new Path();

        WatchGlyph() {
            super(MainActivity.this);
            setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        }

        @Override
        protected void onDraw(Canvas canvas) {
            super.onDraw(canvas);
            canvas.save();
            canvas.scale(getWidth() / 120f, getHeight() / 143f);
            paint.setStyle(Paint.Style.FILL);
            paint.setShader(new LinearGradient(37, 0, 86, 0,
                    new int[]{0xFF29292D, 0xFF424146, 0xFF252427}, null, Shader.TileMode.CLAMP));
            canvas.drawRoundRect(37, 0, 83, 143, 13, 13, paint);
            paint.setShader(null);
            paint.setColor(AppTheme.mix(bright, 0xFF29292D, .32f));
            canvas.drawRoundRect(106, 56, 114, 78, 4, 4, paint);
            paint.setColor(0xFF44444B);
            canvas.drawCircle(60, 71, 50, paint);
            paint.setColor(0xFF070708);
            canvas.drawCircle(60, 71, 47, paint);
            paint.setColor(AppTheme.mix(bright, 0xFF0C0D10, .3f));
            canvas.drawCircle(60, 71, 43, paint);
            paint.setColor(0xFF0C0D10);
            canvas.drawCircle(60, 71, 41, paint);
            paint.setStyle(Paint.Style.STROKE);
            paint.setStrokeWidth(3.2f);
            paint.setStrokeCap(Paint.Cap.ROUND);
            paint.setColor(bright);
            dial.set(19, 30, 101, 112);
            canvas.drawArc(dial, -133, 188, false, paint);
            paint.setStyle(Paint.Style.FILL);
            spark.rewind();
            spark.moveTo(62, 42);
            spark.lineTo(53, 54);
            spark.lineTo(60, 54);
            spark.lineTo(58, 61);
            spark.lineTo(68, 49);
            spark.lineTo(61, 49);
            spark.close();
            canvas.drawPath(spark, paint);
            paint.setColor(0xFFF4F2EE);
            paint.setTypeface(Typeface.create("sans-serif-black", Typeface.NORMAL));
            paint.setTextSize(20);
            paint.setTextAlign(Paint.Align.CENTER);
            canvas.drawText(new java.text.SimpleDateFormat("HH:mm", Locale.ITALY)
                    .format(new java.util.Date()), 60, 81, paint);
            paint.setColor(AppTheme.mix(bright, Color.WHITE, .62f));
            paint.setTextSize(6.5f);
            paint.setTypeface(Typeface.MONOSPACE);
            canvas.drawText("SPELLBOUND", 60, 94, paint);
            canvas.restore();
        }
    }
}
