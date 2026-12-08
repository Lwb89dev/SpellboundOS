package dev.spellboundfit;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothManager;
import android.bluetooth.le.BluetoothLeScanner;
import android.bluetooth.le.ScanCallback;
import android.bluetooth.le.ScanFilter;
import android.bluetooth.le.ScanResult;
import android.bluetooth.le.ScanSettings;
import android.content.Intent;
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
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.service.CompanionForegroundService;
import dev.spellboundfit.service.NotificationFilterStore;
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
    private static final int HOME = 0;
    private static final int SENSORS = 1;
    private static final int EFFECTS = 2;
    private static final int SETTINGS = 3;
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

    private int background, surface, foreground, muted, accent, tint, line, hero;

    @Override
    public void onCreate(Bundle restored) {
        super.onCreate(restored);
        boolean dark = (getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK)
                == Configuration.UI_MODE_NIGHT_YES;
        background = dark ? 0xFF15131B : 0xFFFAF8FF;
        surface = dark ? 0xFF231F2B : 0xFFFFFFFF;
        foreground = dark ? 0xFFF0EAF9 : 0xFF20182C;
        muted = dark ? 0xFFC9BDD7 : 0xFF635871;
        accent = dark ? 0xFFD8BCFF : 0xFF5C3799;
        tint = dark ? 0xFF3B2853 : 0xFFEDE3FA;
        line = dark ? 0xFF41364D : 0xFFE7E0EF;
        hero = dark ? 0xFF302041 : 0xFF38235B;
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

        TextView brand = text("SpellboundFit", 21, foreground, true);
        brand.setPadding(dp(24), dp(12), dp(24), dp(10));
        shell.addView(brand);
        scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        body = column();
        body.setPadding(dp(24), dp(12), dp(24), dp(24));
        scroll.addView(body);
        navigation = new LinearLayout(this);
        navigation.setBackgroundColor(surface);
        navigation.setPadding(dp(8), dp(6), dp(8), dp(6));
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
        CompanionForegroundService.setObserver(this);
        render();
    }

    @Override
    protected void onSaveInstanceState(Bundle out) {
        out.putInt("tab", tab);
        super.onSaveInstanceState(out);
    }

    @Override
    protected void onPause() {
        if (effectsWeb != null) effectsWeb.onPause();
        super.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (effectsWeb != null) effectsWeb.onResume();
    }

    @Override
    protected void onDestroy() {
        if (effectsWeb != null) {
            ViewGroup parent = (ViewGroup) effectsWeb.getParent();
            if (parent != null) parent.removeView(effectsWeb);
            effectsWeb.destroy();
            effectsWeb = null;
        }
        stopScan();
        CompanionForegroundService.setObserver(null);
        timer.removeCallbacksAndMessages(null);
        super.onDestroy();
    }

    private void render() {
        if (tab == EFFECTS && effectsPanel != null && effectsPanel.getParent() == body) {
            // Telemetry and connection updates must not restart the animation that is playing.
            rebuildEffectControls();
            return;
        }
        int position = scroll.getScrollY();
        body.removeAllViews();
        navigation.removeAllViews();
        String[] names = {"Orologio", "Sensori", "Effetti", "Impostazioni"};
        for (int i = 0; i < names.length; i++) {
            final int destination = i;
            Button item = button(names[i], destination == tab ? tint : surface,
                    destination == tab ? accent : muted);
            item.setTextSize(13);
            item.setMaxLines(1);
            item.setPadding(dp(2), dp(6), dp(2), dp(6));
            item.setSelected(destination == tab);
            item.setOnClickListener(v -> {
                if (tab == destination) return;
                tab = destination;
                render();
                scroll.scrollTo(0, 0);
            });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, dp(52), 1);
            params.setMarginEnd(dp(i == names.length - 1 ? 0 : 4));
            navigation.addView(item, params);
        }
        body.addView(text(names[tab], 32, foreground, true));
        if (tab == HOME) renderWatch();
        if (tab == SENSORS) renderSensors();
        if (tab == EFFECTS) renderEffects();
        if (tab == SETTINGS) renderSettings();
        scroll.scrollTo(0, position);
    }

    private void renderWatch() {
        LinearLayout connection = card(hero, 30);
        LinearLayout head = new LinearLayout(this);
        head.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout copy = column();
        copy.addView(text("Pixel Watch 3", 23, Color.WHITE, true));
        TextView connectionState = text(status(), 14, 0xFFE7D6FB, false);
        connectionState.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        add(copy, connectionState, 6);
        head.addView(copy, new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(new WatchGlyph(), new LinearLayout.LayoutParams(dp(64), dp(72)));
        connection.addView(head);
        boolean busy = state == BleWatchClient.State.CONNECTING || state == BleWatchClient.State.AUTHENTICATING;
        String action = state == BleWatchClient.State.READY ? "Disconnetti"
                : busy ? "Annulla" : pairing.hasPairing() ? "Connetti" : "Associa orologio";
        Button primary = button(action, 0xFFF0E5FF, 0xFF39265B);
        primary.setOnClickListener(v -> {
            if (busy || state == BleWatchClient.State.READY) disconnect();
            else if (pairing.hasPairing()) ensureBluetooth(false, this::connect);
            else showPairing();
        });
        add(connection, primary, 16);
        add(body, connection, 18);

        section("Stato");
        LinearLayout stats = new LinearLayout(this);
        int battery = telemetry == null ? -1 : telemetry.batteryPct;
        int heart = telemetry == null ? -1 : telemetry.hrBpm;
        long steps = telemetry == null ? -1 : telemetry.steps;
        metric(stats, "Batteria", battery >= 0 && battery <= 100 ? battery + "%" : "—");
        metric(stats, "Passi", steps >= 0 && steps != 0xFFFFFFFFL ? String.format(Locale.ITALY, "%,d", steps) : "—");
        metric(stats, "Battito", heart > 0 && heart != 0xFFFF ? heart + " bpm" : "—");
        add(body, stats, 10);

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
        feature(sensors, "Luminosità automatica", Protocol.FEATURE_AUTO_BRIGHTNESS);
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

    private LinearLayout chips(String[] labels, int selected, java.util.function.IntConsumer onPick) {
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
        add(body, device, 18);
        LinearLayout bridge = card(surface, 24);
        bridge.addView(text("Notifiche universali e Roadstr", 19, foreground, true));
        add(bridge, text("Inoltra tutte le app (Signal, Nostr, messaggi, chiamate, Roadstr) con filtri locali per-app.", 14, muted, false), 6);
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
        List<String> apps = NotificationFilterStore.recentPackages(this);
        Set<String> mutedApps = NotificationFilterStore.mutedPackages(this);
        if (!apps.isEmpty()) {
            add(bridge, text("Filtri per-app (attivo = inoltra)", 15, foreground, true), 14);
            for (String pkg : apps) {
                LinearLayout row = new LinearLayout(this);
                row.setGravity(Gravity.CENTER_VERTICAL);
                String shortName = pkg.contains(".") ? pkg.substring(pkg.lastIndexOf('.') + 1) : pkg;
                LinearLayout desc = column();
                desc.addView(text(shortName, 14, foreground, true));
                desc.addView(text(pkg, 11, muted, false));
                row.addView(desc, new LinearLayout.LayoutParams(0, -2, 1));
                Switch sw = new Switch(this);
                sw.setChecked(!mutedApps.contains(pkg));
                sw.setOnCheckedChangeListener((b, allowed) -> NotificationFilterStore.setMuted(this, pkg, !allowed));
                row.addView(sw);
                add(bridge, row, 8);
            }
        }
        add(body, bridge, 14);
    }

    private String status() {
        switch (state) {
            case CONNECTING: return "Connessione Bluetooth (servizio attivo)";
            case AUTHENTICATING: return "Verifica chiavi X25519";
            case READY: return protocolVersion >= 2 ? "Connessione cifrata attiva (v2 X25519)" : "Connessione cifrata attiva (v1)";
            case FAILED: return "Riconnessione automatica in corso…";
            default: return pairing.hasPairing() ? "Disconnesso" : "Da associare";
        }
    }

    private void showPairing() {
        LinearLayout form = column();
        form.setPadding(dp(24), dp(6), dp(24), dp(8));
        EditText address = field("Indirizzo Bluetooth del watch", InputType.TYPE_CLASS_TEXT);
        address.setText(pairing.address());
        form.addView(address);
        TextView scanStatus = text("", 13, muted, false);
        LinearLayout devices = column();
        Button find = button("Cerca via Bluetooth", tint, accent);
        find.setOnClickListener(v -> ensureBluetooth(true, () -> startScan(address, devices, scanStatus)));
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

    private void startScan(EditText address, LinearLayout results, TextView label) {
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
                        address.setText(mac);
                        stopScan();
                        results.removeAllViews();
                        label.setText("Dispositivo selezionato");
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

    private int dp(float value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private LinearLayout column() {
        LinearLayout view = new LinearLayout(this);
        view.setOrientation(LinearLayout.VERTICAL);
        return view;
    }

    private LinearLayout card(int fill, int radius) {
        LinearLayout view = column();
        view.setPadding(dp(16), dp(14), dp(16), dp(14));
        view.setBackground(shape(fill, radius));
        return view;
    }

    private GradientDrawable shape(int fill, int radius) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(fill);
        drawable.setCornerRadius(dp(radius));
        if (fill == surface) drawable.setStroke(dp(1), line);
        return drawable;
    }

    private TextView text(String value, int size, int color, boolean emphasis) {
        TextView view = new TextView(this);
        view.setText(value);
        view.setTextSize(size);
        view.setTextColor(color);
        view.setTypeface(Typeface.create(emphasis ? "sans-serif-medium" : "sans-serif", Typeface.NORMAL));
        return view;
    }

    private Button button(String label, int fill, int color) {
        Button view = new Button(this);
        view.setText(label);
        view.setAllCaps(false);
        view.setTextSize(14);
        view.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        view.setMinHeight(dp(48));
        view.setMinWidth(0);
        view.setPadding(dp(8), dp(6), dp(8), dp(6));
        view.setTextColor(new ColorStateList(new int[][]{{-android.R.attr.state_enabled}, {}},
                new int[]{muted, color}));
        view.setStateListAnimator(null);
        view.setBackground(new RippleDrawable(ColorStateList.valueOf(0x288969B4), shape(fill, 24), null));
        return view;
    }

    private EditText field(String hint, int inputType) {
        EditText field = new EditText(this);
        field.setSingleLine(true);
        field.setInputType(inputType);
        field.setHint(hint);
        field.setSaveEnabled(false);
        field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        return field;
    }

    private void add(LinearLayout parent, View child, int margin) {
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

    private void message(String value) {
        Toast.makeText(this, value, Toast.LENGTH_SHORT).show();
    }

    private final class WatchGlyph extends View {
        private final Paint pen = new Paint(Paint.ANTI_ALIAS_FLAG);

        WatchGlyph() {
            super(MainActivity.this);
            setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        }

        @Override
        protected void onDraw(Canvas canvas) {
            canvas.save();
            canvas.scale(getWidth() / 64f, getHeight() / 72f);
            pen.setColor(0xFFB88DE6);
            pen.setStyle(Paint.Style.FILL);
            canvas.drawRoundRect(new RectF(22, 3, 42, 69), 7, 7, pen);
            pen.setColor(0xFF4F3276);
            canvas.drawRoundRect(new RectF(8, 15, 56, 57), 20, 20, pen);
            pen.setStyle(Paint.Style.STROKE);
            pen.setStrokeWidth(2.5f);
            pen.setStrokeCap(Paint.Cap.ROUND);
            pen.setColor(0xFFEADAFF);
            canvas.drawRoundRect(new RectF(8, 15, 56, 57), 20, 20, pen);
            canvas.drawLine(32, 27, 32, 36, pen);
            canvas.drawLine(32, 36, 39, 39, pen);
            canvas.drawLine(58, 31, 59, 38, pen);
            canvas.restore();
        }
    }
}
