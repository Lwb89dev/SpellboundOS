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
import android.text.TextUtils;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.widget.Button;
import android.view.animation.DecelerateInterpolator;
import android.view.animation.OvershootInterpolator;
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
import dev.spellboundfit.health.HealthStats;
import dev.spellboundfit.health.HealthStore;
import dev.spellboundfit.nostr.NostrIdentity;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.service.CompanionForegroundService;
import dev.spellboundfit.service.SpeechModel;
import dev.spellboundfit.service.WatchNotificationListener;
import dev.spellboundfit.pay.CardRequest;
import dev.spellboundfit.pay.CardSetup;
import dev.spellboundfit.store.Sources;
import dev.spellboundfit.update.UpdateCheck;
import dev.spellboundfit.update.UpdateLink;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.time.LocalDate;
import java.time.ZoneId;
import java.util.ArrayList;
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
    static final int REQUEST_ONBOARDING = 1005;
    private static final int BACKUP_EXPORT = 1301;
    private static final int BACKUP_IMPORT = 1302;
    private static final int HOME = 0;
    private static final int SENSORS = 1;
    private static final int EFFECTS = 2;
    private static final int SETTINGS = 3;
    private static final int STUDIO = 4;
    private static final int NOSTR = 5;
    private static final int BIOSTATS = 6;
    private static final int STORE = 7;
    private static final int LINK = 8;
    private static final int CALLS = 9;
    private static final int NOTIFY = 10;
    private static final int LOOK = 11;
    private static final int RELAYS = 12;
    private static final int CARD = 13;
    private static final String LIGHTNING_ADDRESS = "lwb89@blink.sv";
    private static final String LINK_WANTED = "link_wanted";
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
    /** The main page the current one was opened from: where Back leads. */
    private int root = HOME;
    private LinearLayout topBar;
    private LinearLayout shell;
    private LinearLayout body;
    private LinearLayout navigation;
    private ScrollView scroll;
    private final int[] scrollPositions = new int[14];
    private BiostatsPanel biostats;
    private StorePanel store;
    private RelaysPanel relays;
    private NostrIdentity identity;
    private FaceStudio studio;
    /** The first-start pages, over the rest until they are finished. */
    private Onboarding onboarding;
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
        surface = dark ? 0xFF1B1D22 : Color.WHITE;
        foreground = dark ? 0xFFF2F2F2 : 0xFF191A1D;
        muted = dark ? 0xFFA2A5AD : 0xFF666970;
        accent = dark ? bright : AppTheme.DEEP[accentIndex];
        tint = dark ? 0xFF292C33 : 0xFFEAE7E1;
        line = dark ? 0xFF34373F : 0xFFD3CEC5;
        identity = new NostrIdentity(this, () -> {
                    if (onboarding != null) onboarding.refresh();
                    if (tab == NOSTR || tab == SETTINGS) render();
                },
                this::message, this::authorizeSigner, restored == null ? null : restored.getString("amber_event"));
        restoredExport = restored == null ? null : restored.getByteArray("face_export");
        pairing = new PairingStore(this);
        BluetoothManager manager = getSystemService(BluetoothManager.class);
        adapter = manager == null ? null : manager.getAdapter();
        if (restored != null) {
            tab = restored.getInt("tab", HOME);
            root = restored.getInt("root", HOME);
        }

        shell = column();
        shell.setBackgroundColor(background);
        View.OnApplyWindowInsetsListener bars = (view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets edges = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout());
                view.setPadding(edges.left, edges.top, edges.right, edges.bottom);
            } else {
                view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(),
                        insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            }
            return insets;
        };
        shell.setOnApplyWindowInsetsListener(bars);
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
        }
        getWindow().setStatusBarColor(dark ? background : Color.TRANSPARENT);
        getWindow().setNavigationBarColor(dark ? background : Color.TRANSPARENT);

        topBar = new LinearLayout(this);
        topBar.setGravity(Gravity.CENTER_VERTICAL);
        topBar.setPadding(dp(19), dp(6), dp(19), dp(6));
        shell.addView(topBar, new LinearLayout.LayoutParams(-1, dp(60)));
        scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        body = column();
        body.setPadding(dp(19), dp(6), dp(19), dp(26));
        scroll.addView(body);
        navigation = new LinearLayout(this);
        navigation.setBackgroundColor(surface);
        navigation.setPadding(dp(12), dp(5), dp(12), dp(5));
        shell.addView(navigation);
        FrameLayout stage = new FrameLayout(this);
        stage.addView(shell);
        setContentView(stage);
        if (Onboarding.wanted(this)) {
            onboarding = new Onboarding(this, restored == null ? 0 : restored.getInt("onboarding"), this::leaveOnboarding);
            onboarding.panel.setOnApplyWindowInsetsListener(bars);
            shell.setVisibility(View.INVISIBLE); // also out of reach of a screen reader
            stage.addView(onboarding.panel);
        }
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
            message(getString(R.string.key_migrate_failed));
        }
        render();
        if (restored == null) {
            resumeLink();
            openCardLink(getIntent());
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        openCardLink(intent);
    }

    /** A wallet service's page opened boltcard://program?url=… to give out a card. */
    private void openCardLink(Intent intent) {
        if (intent == null || !Intent.ACTION_VIEW.equals(intent.getAction()) || intent.getData() == null || onboarding != null) return;
        String link = intent.getData().toString();
        intent.setData(null); // not again after a rotation
        root = SETTINGS;
        tab = CARD;
        render();
        setUpCard(link);
    }

    /** The guide opens onto the app: it shrinks into the middle, as the watch's own guide does. */
    private void leaveOnboarding() {
        Onboarding guide = onboarding;
        onboarding = null;
        shell.setVisibility(View.VISIBLE);
        render();
        resumeLink(); // the permission for Bluetooth may have come only now
        Runnable away = () -> {
            guide.close();
            ViewGroup parent = (ViewGroup) guide.panel.getParent();
            if (parent != null) parent.removeView(guide.panel);
        };
        int w = guide.panel.getWidth(), h = guide.panel.getHeight();
        if (!guide.panel.isAttachedToWindow() || w == 0 || !android.animation.ValueAnimator.areAnimatorsEnabled()) {
            away.run();
            return;
        }
        android.animation.Animator shrink = android.view.ViewAnimationUtils.createCircularReveal(
                guide.panel, w / 2, h / 2, (float) Math.hypot(w, h) / 2, 0);
        shrink.setDuration(420);
        shrink.addListener(new android.animation.AnimatorListenerAdapter() {
            @Override public void onAnimationEnd(android.animation.Animator animation) {
                guide.panel.setVisibility(View.GONE);
                guide.panel.post(away);
            }
        });
        shrink.start();
    }

    /** Opening the app brings the watch back, unless the user was the one who disconnected it. */
    private void resumeLink() {
        if (!pairing.hasPairing() || adapter == null || !adapter.isEnabled()
                || CompanionForegroundService.currentState() != BleWatchClient.State.IDLE
                || !getPreferences(MODE_PRIVATE).getBoolean(LINK_WANTED, true)) return;
        if (Build.VERSION.SDK_INT >= 31 && checkSelfPermission(Manifest.permission.BLUETOOTH_CONNECT)
                != PackageManager.PERMISSION_GRANTED) return;
        connect();
    }

    @Override
    protected void onSaveInstanceState(Bundle out) {
        out.putInt("tab", tab);
        out.putInt("root", root);
        if (onboarding != null) out.putInt("onboarding", onboarding.page());
        out.putString("amber_event", identity.pendingAmberEvent());
        out.putByteArray("face_export", studio == null ? restoredExport : studio.pendingExport());
        super.onSaveInstanceState(out);
    }

    @Override
    protected void onPause() {
        CompanionForegroundService.setObserver(null);
        UpdateLink.setObserver(null);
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
        if (onboarding != null) onboarding.refresh(); // it asks for the permissions itself
        else askPostNotificationsOnce();
        UpdateLink.setObserver(() -> { if (tab == LINK && !isDestroyed()) render(); });
        UpdateCheck.ifDue(this, this::offerUpdate);
        offerUpdate();
    }

    // ---- new versions ----

    private AlertDialog updateDialog;
    /** Asked once per opening of the app: "later" means later. */
    private boolean updateAsked;

    /** The pop-up about a new version, of the watch's system first, then of this app. */
    private void offerUpdate() {
        if (updateAsked || onboarding != null || isFinishing() || isDestroyed() || (updateDialog != null && updateDialog.isShowing())) return;
        UpdateLink link = CompanionForegroundService.updates();
        UpdateCheck.Offer offer = UpdateCheck.watch(this, false);
        if (offer != null && (link == null || !link.busy())) {
            boolean bluetooth = offer.overBluetooth() && !UpdateCheck.tooOld(this);
            // Without the watch near there is nothing to start: it asks when the link is up.
            if (bluetooth && state != BleWatchClient.State.READY) return;
            askUpdate(offer, bluetooth);
            return;
        }
        String app = UpdateCheck.app(this);
        if (app == null) return;
        showUpdate(getString(R.string.upd_app, app), getString(R.string.upd_open), () -> openPage(UpdateCheck.appPage(this)),
                () -> UpdateCheck.skipApp(this));
    }

    private void askUpdate(UpdateCheck.Offer offer, boolean bluetooth) {
        String text = getString(R.string.upd_new, offer.version()) + "\n\n"
                + (bluetooth ? getString(R.string.upd_ask, offer.megabytes()) : getString(R.string.upd_usb));
        showUpdate(text, getString(bluetooth ? R.string.upd_install : R.string.upd_open), () -> {
            if (bluetooth) installUpdate(offer);
            else openPage(offer.page);
        }, () -> UpdateCheck.skipWatch(this, offer.code));
    }

    private void showUpdate(String text, String yes, Runnable action, Runnable skip) {
        updateAsked = true;
        UpdateCheck.untell(this);
        updateDialog = new AlertDialog.Builder(this).setTitle(getString(R.string.upd_title)).setMessage(text)
                .setPositiveButton(yes, (dialog, which) -> action.run())
                .setNegativeButton(getString(R.string.upd_later), null)
                .setNeutralButton(getString(R.string.upd_skip), (dialog, which) -> {
                    skip.run();
                    render();
                }).show();
    }

    private void installUpdate(UpdateCheck.Offer offer) {
        UpdateLink link = CompanionForegroundService.updates();
        if (link == null) {
            message(getString(R.string.connect_first));
            return;
        }
        root = SETTINGS;
        tab = LINK;
        link.install(offer);
        render();
    }

    private void openPage(String address) {
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(address)));
        } catch (android.content.ActivityNotFoundException noBrowser) {
            message(address);
        }
    }

    private void renderUpdates() {
        section(getString(R.string.upd_title));
        UpdateLink link = CompanionForegroundService.updates();
        boolean busy = link != null && link.busy();
        String how = link == null ? "" : link.text(), running = link == null ? "" : link.running();
        UpdateCheck.Offer offer = UpdateCheck.watch(this, true);
        List<View> rows = new ArrayList<>();
        if (busy) {
            rows.add(act("refresh", how, getString(R.string.cancel), true, link::cancel));
        } else if (offer != null) {
            boolean bluetooth = offer.overBluetooth() && !UpdateCheck.tooOld(this);
            rows.add(row("refresh", getString(R.string.upd_new, offer.version()), how.isEmpty() ? getString(R.string.upd_install) : how,
                    accent, "arrow", accent, () -> askUpdate(offer, bluetooth)));
        }
        if (!busy) {
            String now = running.isEmpty() ? "" : getString(R.string.upd_watch, running);
            rows.add(act("clock", getString(R.string.upd_check), offer == null && !how.isEmpty() ? how : now, true,
                    () -> UpdateCheck.check(this, ok -> {
                        if (isDestroyed()) return;
                        boolean none = UpdateCheck.watch(this, true) == null && UpdateCheck.app(this) == null;
                        if (!ok || none) message(getString(ok ? R.string.upd_none : R.string.upd_offline));
                        updateAsked = false;
                        offerUpdate();
                        render();
                    })));
        }
        boolean daily = UpdateCheck.daily(this);
        rows.add(row("bell", getString(R.string.upd_daily), getString(R.string.upd_daily_sub), muted, daily ? "check" : null, good(), () -> {
            UpdateCheck.setDaily(this, !daily);
            render();
        }));
        add(body, group(rows.toArray(new View[0])), 8);
    }

    // ---- the payment card ----

    private Protocol.CardInfo card;

    private void renderCard() {
        boolean ready = state == BleWatchClient.State.READY;
        add(body, text(getString(R.string.card_intro), 14, muted, false), 0);
        List<View> rows = new ArrayList<>();
        if (ready && card != null) {
            rows.add(row("card", card.name.isEmpty() ? card.host : card.name, card.host, muted, "check", good(), null));
        }
        String uid = CardRequest.uid(this);
        rows.add(act("key", getString(R.string.card_uid, uid), getString(R.string.card_uid_sub), true, () -> {
            ClipboardManager clipboard = getSystemService(ClipboardManager.class);
            if (clipboard != null) clipboard.setPrimaryClip(ClipData.newPlainText("UID", uid));
        }));
        if (ready && card != null) {
            rows.add(act("trash", getString(R.string.card_remove), "", true, () -> CompanionForegroundService.setCard(null, done -> {
                if (isDestroyed()) return;
                if (done) {
                    CardRequest.newUid(this);
                    card = null;
                } else message(getString(R.string.card_refused));
                render();
            })));
        }
        add(body, group(rows.toArray(new View[0])), 14);
        EditText link = field(getString(R.string.card_link), InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI
                | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        link.setTextColor(foreground);
        link.setHintTextColor(muted);
        add(body, link, 14);
        add(body, primary(getString(R.string.card_add), () -> setUpCard(link.getText().toString())), 10);
        add(body, text(getString(R.string.card_limit), 13, muted, false), 14);
        if (ready && !cardAsked) {
            cardAsked = true;
            CompanionForegroundService.askCard(info -> {
                card = info;
                if (tab == CARD && !isDestroyed() && info != null) render();
            });
        }
    }

    private boolean cardAsked;
    /** A setup link that waits for the watch. */
    private String cardLink;

    private void setUpCard(String pasted) {
        String address = CardSetup.address(pasted);
        if (address == null) {
            message(getString(R.string.card_bad));
            return;
        }
        if (state != BleWatchClient.State.READY) {
            // The link works once: it is not spent before the watch can take the card.
            cardLink = pasted;
            message(getString(R.string.connect_first));
            return;
        }
        new AlertDialog.Builder(this).setTitle(getString(R.string.card_title))
                .setMessage(getString(R.string.card_confirm, CardSetup.host(address)))
                .setNegativeButton(getString(R.string.cancel), null)
                .setPositiveButton(getString(R.string.card_add), (dialog, which) -> CardRequest.ask(this, address, found -> {
                    if (found == null) {
                        if (!isDestroyed()) message(getString(R.string.card_bad));
                        return;
                    }
                    CompanionForegroundService.setCard(found, done -> {
                        found.wipe();
                        if (isDestroyed()) return;
                        message(getString(done ? R.string.card_done : R.string.card_refused));
                        cardAsked = false;
                        render();
                    });
                })).show();
    }

    private boolean lastNotificationAccess = true;
    private boolean askedPostNotifications;

    /** Android drops notification access when the app is reinstalled: without it nothing reaches the watch. */
    boolean notificationAccess() {
        NotificationManager nm = getSystemService(NotificationManager.class);
        return nm != null && nm.isNotificationListenerAccessGranted(
                new ComponentName(this, WatchNotificationListener.class));
    }

    void openNotificationAccess() {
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
        if (onboarding != null) onboarding.close();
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

    private static boolean isRoot(int page) {
        return page == HOME || page == STUDIO || page == BIOSTATS || page == STORE || page == SETTINGS;
    }

    private void goTo(int destination) {
        if (destination == tab) {
            scroll.smoothScrollTo(0, 0);
            return;
        }
        boolean deeper = !isRoot(destination);
        boolean back = !isRoot(tab) && destination == root;
        if (!back) scrollPositions[destination] = deeper ? 0 : scrollPositions[destination];
        scrollPositions[tab] = scroll.getScrollY();
        tab = destination;
        if (!deeper) root = destination;
        scroll.scrollTo(0, 0);
        render();
        int position = scrollPositions[destination];
        scroll.post(() -> {
            if (tab == destination) scroll.scrollTo(0, position);
        });
        // Sub-pages come from the right and leave to it, the main ones rise a little.
        body.animate().cancel();
        body.setAlpha(0);
        body.setTranslationX(deeper ? dp(36) : back ? -dp(36) : 0);
        body.setTranslationY(deeper || back ? 0 : dp(14));
        body.animate().alpha(1).translationX(0).translationY(0).setDuration(240)
                .setInterpolator(new DecelerateInterpolator(1.8f)).start();
    }

    @Override
    public void onBackPressed() {
        if (onboarding != null) {
            if (!onboarding.back()) super.onBackPressed();
        } else if (tab != root) goTo(root);
        else if (tab != HOME) goTo(HOME);
        else super.onBackPressed();
    }

    private String title(int page) {
        return switch (page) {
            case SENSORS -> getString(R.string.page_sensors);
            case EFFECTS -> "SpellboundFx";
            case SETTINGS -> getString(R.string.tab_settings);
            case STUDIO -> "Studio";
            case NOSTR -> getString(R.string.set_nostr);
            case RELAYS -> getString(R.string.page_relays);
            case BIOSTATS -> "Biostats";
            case STORE -> "Store";
            case LINK -> getString(R.string.tab_watch);
            case CALLS -> getString(R.string.page_calls);
            case NOTIFY -> getString(R.string.page_notifications);
            case LOOK -> getString(R.string.page_look);
            case CARD -> getString(R.string.card_title);
            default -> "SpellboundFit";
        };
    }

    /** The bar on top: the page's name, the way back, and how the watch is, on every page. */
    private void renderTopBar() {
        topBar.removeAllViews();
        if (tab != root) {
            Icon back = new Icon(this, "back", foreground);
            back.setPadding(0, 0, 0, 0);
            back.setBackground(ripple(tint, 20));
            back.setContentDescription(getString(R.string.back));
            back.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_YES);
            back.setFocusable(true);
            back.setOnClickListener(v -> onBackPressed());
            topBar.addView(back, new LinearLayout.LayoutParams(dp(40), dp(40)));
        } else if (tab == HOME) {
            Icon mark = new Icon(this, "mark", INK);
            mark.setBackground(shape(bright, 11));
            topBar.addView(mark, new LinearLayout.LayoutParams(dp(34), dp(34)));
        }
        TextView name = text(title(tab), tab == root && tab != HOME ? 28 : 21, foreground, true);
        name.setLetterSpacing(-.03f);
        name.setMaxLines(1);
        name.setEllipsize(android.text.TextUtils.TruncateAt.END);
        if (Build.VERSION.SDK_INT >= 28) name.setAccessibilityHeading(true);
        LinearLayout.LayoutParams nameParams = new LinearLayout.LayoutParams(0, -2, 1);
        nameParams.setMarginStart(dp(topBar.getChildCount() > 0 ? 11 : 0));
        nameParams.setMarginEnd(dp(8));
        topBar.addView(name, nameParams);

        boolean ready = state == BleWatchClient.State.READY;
        int battery = telemetry == null ? -1 : telemetry.batteryPct;
        boolean level = ready && battery >= 0 && battery <= 100;
        LinearLayout chip = new LinearLayout(this);
        chip.setGravity(Gravity.CENTER_VERTICAL);
        chip.setPadding(dp(11), 0, dp(12), 0);
        chip.setBackground(ripple(tint, 17));
        View dot = new View(this);
        dot.setBackground(shape(ready ? good() : linking() ? bright : muted, 4));
        chip.addView(dot, new LinearLayout.LayoutParams(dp(8), dp(8)));
        TextView value = text(level ? battery + "%" : ready ? getString(R.string.chip_on) : linking() ? getString(R.string.chip_search) : getString(R.string.chip_off), 13, foreground, true);
        LinearLayout.LayoutParams valueParams = new LinearLayout.LayoutParams(-2, -2);
        valueParams.setMarginStart(dp(7));
        chip.addView(value, valueParams);
        chip.setContentDescription((ready ? getString(R.string.chip_on_long) : linking() ? getString(R.string.chip_search_long) : getString(R.string.chip_off_long))
                + (level ? ", " + getString(R.string.battery_percent, battery) : ""));
        chip.setFocusable(true);
        chip.setOnClickListener(v -> goTo(LINK));
        springy(chip);
        topBar.addView(chip, new LinearLayout.LayoutParams(-2, dp(34)));
    }

    private boolean linking() {
        return state == BleWatchClient.State.CONNECTING || state == BleWatchClient.State.AUTHENTICATING
                || state == BleWatchClient.State.FAILED;
    }

    int good() {
        return dark ? 0xFF6EE7A0 : 0xFF247A45;
    }

    int danger() {
        return dark ? 0xFFFF7B7B : 0xFFB3261E;
    }

    private void render() {
        renderTopBar();
        if (studio != null) studio.updateLink();
        if (tab == STUDIO && studio != null && studio.panel.getParent() == body) return;
        // The charts rebuild themselves when new records arrive or the period changes.
        if (tab == BIOSTATS && biostats != null && biostats.panel.getParent() == body) return;
        if (tab == STORE && store != null && store.panel.getParent() == body) {
            store.linkChanged();
            return;
        }
        if (tab == RELAYS && relays != null && relays.panel.getParent() == body) return;
        if (tab == EFFECTS && effectsPanel != null && effectsPanel.getParent() == body) {
            rebuildEffectControls();
            return;
        }
        int position = scroll.getScrollY();
        body.removeAllViews();
        navigation.removeAllViews();
        int[] destinations = {HOME, STUDIO, BIOSTATS, STORE, SETTINGS};
        String[] icons = {"watch", "studio", "bio", "store", "settings"};
        String[] labels = {getString(R.string.tab_watch), "Studio", "Biostats", "Store", getString(R.string.tab_settings)};
        for (int i = 0; i < destinations.length; i++) {
            final int destination = destinations[i];
            boolean active = destination == root;
            LinearLayout item = column();
            item.setGravity(Gravity.CENTER);
            item.setPadding(dp(1), dp(4), dp(1), dp(3));
            item.setBackground(new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000),
                    null, shape(Color.WHITE, 18)));
            int color = active ? accent : muted;
            FrameLayout seat = new FrameLayout(this);
            if (active) seat.setBackground(shape(AppTheme.mix(bright, surface, dark ? .22f : .26f), 15));
            seat.addView(new Icon(this, icons[i], color), new FrameLayout.LayoutParams(dp(25), dp(25), Gravity.CENTER));
            item.addView(seat, new LinearLayout.LayoutParams(dp(54), dp(30)));
            TextView label = text(labels[i], 11, active ? foreground : muted, active);
            // Five names side by side: large text grows them only as far as they fit.
            label.setTextSize(android.util.TypedValue.COMPLEX_UNIT_DIP,
                    11 * Math.min(1.12f, getResources().getConfiguration().fontScale));
            label.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
            label.setGravity(Gravity.CENTER);
            label.setMaxLines(1);
            add(item, label, 3);
            item.setContentDescription(labels[i]);
            item.setSelected(active);
            item.setFocusable(true);
            item.setOnClickListener(v -> goTo(destination));
            navigation.addView(item, new LinearLayout.LayoutParams(0, dp(60), 1));
        }
        switch (tab) {
            case HOME -> renderWatch();
            case SENSORS -> renderSensors();
            case STUDIO -> {
                add(body, studio().panel, 4);
                add(body, group(row("spark", "SpellboundFx", getString(R.string.effects_row), () -> goTo(EFFECTS))), 12);
            }
            case EFFECTS -> renderEffects();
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
            case SETTINGS -> renderSettings();
            case LINK -> renderLink();
            case CALLS -> renderCalls();
            case NOTIFY -> renderNotify();
            case LOOK -> renderAppearance();
            case CARD -> renderCard();
            case RELAYS -> {
                if (relays == null) relays = new RelaysPanel(this);
                body.addView(relays.panel);
                relays.show();
            }
            default -> { }
        }
        if (position != 0) scroll.post(() -> scroll.scrollTo(0, position));
    }

    /** Round shaded picture with its name below, as on the watch. */
    private View shortcut(String icon, String name, Runnable action) {
        LinearLayout cell = column();
        cell.setGravity(Gravity.CENTER_HORIZONTAL);
        cell.setPadding(0, dp(7), 0, dp(7));
        cell.addView(disc(icon, 66), new LinearLayout.LayoutParams(dp(66), dp(66)));
        TextView label = text(name, 13, foreground, false);
        label.setGravity(Gravity.CENTER);
        label.setMaxLines(2);
        add(cell, label, 6);
        cell.setFocusable(true);
        cell.setContentDescription(name);
        cell.setOnClickListener(v -> action.run());
        springy(cell);
        return cell;
    }

    private View disc(String icon, int size) {
        FrameLayout disc = new FrameLayout(this);
        disc.setBackground(new DiscDrawable(bright, getResources().getDisplayMetrics().density));
        disc.addView(new Icon(this, icon, Color.WHITE), new FrameLayout.LayoutParams(dp(size * .56f), dp(size * .56f), Gravity.CENTER));
        return disc;
    }

    /** Rows in one card, with a hairline between them. */
    LinearLayout group(View... rows) {
        LinearLayout card = column();
        card.setBackground(shape(surface, 24));
        card.setClipToOutline(true);
        for (int i = 0; i < rows.length; i++) {
            if (i > 0) {
                View hair = new View(this);
                hair.setBackgroundColor(AppTheme.mix(line, surface, .6f));
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, Math.max(1, dp(.7f)));
                params.setMarginStart(dp(70));
                card.addView(hair, params);
            }
            card.addView(rows[i], new LinearLayout.LayoutParams(-1, -2));
        }
        return card;
    }

    /** A row that leads somewhere. */
    private LinearLayout row(String icon, String title, String detail, Runnable action) {
        return row(icon, title, detail, muted, "arrow", muted, action);
    }

    /** A row that does something, or only says something when there is nothing left to do. */
    private LinearLayout act(String icon, String title, String detail, boolean enabled, Runnable action) {
        LinearLayout row = row(icon, title, detail, muted, null, 0, action);
        row.setEnabled(enabled);
        row.setAlpha(enabled ? 1 : .45f);
        return row;
    }

    /** A permission or a download: a check mark once it is there. */
    LinearLayout need(String icon, String title, boolean done, String yes, String no, Runnable action) {
        return row(icon, title, done ? yes : no, done ? muted : accent, done ? "check" : "arrow",
                done ? good() : accent, done ? null : action);
    }

    LinearLayout row(String icon, String title, String detail, int detailColor, String trail, int trailColor, Runnable action) {
        LinearLayout row = new LinearLayout(this);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(dp(15), dp(12), dp(14), dp(12));
        row.setMinimumHeight(dp(66));
        row.addView(disc(icon, 42), new LinearLayout.LayoutParams(dp(42), dp(42)));
        LinearLayout words = column();
        words.addView(text(title, 16, foreground, true));
        TextView small = text(detail, 13, detailColor, false);
        small.setVisibility(detail.isEmpty() ? View.GONE : View.VISIBLE);
        add(words, small, 2);
        row.setTag(small);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, -2, 1);
        params.setMarginStart(dp(13));
        params.setMarginEnd(dp(8));
        row.addView(words, params);
        if (trail != null) row.addView(new Icon(this, trail, trailColor), new LinearLayout.LayoutParams(dp(22), dp(22)));
        if (action != null) {
            row.setBackground(new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000),
                    null, new android.graphics.drawable.ColorDrawable(Color.WHITE)));
            row.setFocusable(true);
            row.setOnClickListener(v -> action.run());
        }
        return row;
    }

    /** Gives under the finger and springs back. */
    private void springy(View view) {
        view.setOnTouchListener((v, event) -> {
            switch (event.getActionMasked()) {
                case MotionEvent.ACTION_DOWN -> v.animate().scaleX(.93f).scaleY(.93f).setDuration(90)
                        .setInterpolator(new DecelerateInterpolator()).start();
                case MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> v.animate().scaleX(1).scaleY(1).setDuration(320)
                        .setInterpolator(new OvershootInterpolator(3.2f)).start();
                default -> { }
            }
            return false;
        });
    }

    private void renderWatch() {
        boolean ready = state == BleWatchClient.State.READY;
        LinearLayout hero = card(0xFF161619, 28);
        GradientDrawable gradient = new GradientDrawable(GradientDrawable.Orientation.TL_BR,
                new int[]{0xFF2A2C32, 0xFF17181C, AppTheme.mix(bright, 0xFF101114, .34f)});
        gradient.setCornerRadius(dp(28));
        hero.setBackground(gradient);
        hero.setPadding(dp(20), dp(16), dp(14), dp(16));
        LinearLayout head = new LinearLayout(this);
        head.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout copy = column();
        TextView model = text("Pixel Watch 3", 25, Color.WHITE, true);
        model.setLetterSpacing(-.03f);
        copy.addView(model);
        TextView how = text(status(), 14, ready ? 0xFF8EE6A7 : 0xFFD2D2D6, false);
        how.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        add(copy, how, 4);
        int battery = telemetry == null ? -1 : telemetry.batteryPct;
        if (ready && battery >= 0 && battery <= 100) {
            TextView level = text(battery + "%", 34, Color.WHITE, true);
            level.setLetterSpacing(-.04f);
            add(copy, level, 10);
            add(copy, text(getString(R.string.battery), 12, 0xFFB9B9BF, false), 0);
        }
        head.addView(copy, new LinearLayout.LayoutParams(0, -2, 1));
        head.addView(new WatchGlyph(), new LinearLayout.LayoutParams(dp(136), dp(160)));
        hero.addView(head);
        if (ready) {
            hero.setFocusable(true);
            hero.setOnClickListener(v -> goTo(LINK));
            springy(hero);
        } else {
            boolean busy = linking();
            add(hero, primary(busy ? getString(R.string.cancel) : pairing.hasPairing() ? getString(R.string.connect) : getString(R.string.pair_watch), () -> {
                if (busy) disconnect();
                else if (pairing.hasPairing()) ensureBluetooth(false, this::connect);
                else showPairing();
            }), 12);
        }
        add(body, hero, 4);

        lastNotificationAccess = notificationAccess();
        if (pairing.hasPairing() && !lastNotificationAccess) {
            LinearLayout access = card(AppTheme.mix(bright, 0xFF161619, .16f), 24);
            access.addView(text(getString(R.string.access_lost), 16, Color.WHITE, true));
            add(access, text(getString(R.string.access_lost_text),
                    13, 0xFFE4E1DF, false), 6);
            add(access, primary(getString(R.string.access_allow), this::openNotificationAccess), 11);
            add(body, access, 12);
        }

        renderToday();

        LinearLayout first = new LinearLayout(this), second = new LinearLayout(this);
        View[] cells = {
                shortcut("studio", getString(R.string.cut_faces), () -> goTo(STUDIO)),
                shortcut("apps", getString(R.string.cut_apps), () -> goTo(STORE)),
                shortcut("bell", getString(R.string.page_notifications), () -> goTo(NOTIFY)),
                shortcut("phone", getString(R.string.cut_calls), () -> goTo(CALLS)),
                shortcut("pulse", getString(R.string.page_sensors), () -> goTo(SENSORS)),
                shortcut("spark", getString(R.string.cut_effects), () -> goTo(EFFECTS)),
                shortcut("palette", getString(R.string.page_look), () -> goTo(LOOK)),
                shortcut("watch", getString(R.string.tab_watch), () -> goTo(LINK))};
        for (int i = 0; i < cells.length; i++) {
            (i < 4 ? first : second).addView(cells[i], new LinearLayout.LayoutParams(0, -2, 1));
        }
        add(body, first, 16);
        add(body, second, 8);
    }

    /** Today's steps and heart rate: live from the watch, else the last ones it sent. */
    private void renderToday() {
        ZoneId zone = ZoneId.systemDefault();
        HealthStore.Snapshot data = HealthStore.get(this).snapshot();
        HealthStats today = HealthStats.compute(data, HealthStats.Period.DAY, LocalDate.now(zone), zone);
        long steps = telemetry != null && telemetry.steps >= 0 && telemetry.steps != 0xFFFFFFFFL
                ? telemetry.steps : today.totalSteps;
        int heart = telemetry != null && telemetry.hrBpm > 0 && telemetry.hrBpm != 0xFFFF ? telemetry.hrBpm : -1;
        String when = heart > 0 ? getString(R.string.now) : getString(R.string.no_reading_today);
        if (heart < 0 && !today.dayPoints.isEmpty()) {
            double[] last = today.dayPoints.get(today.dayPoints.size() - 1);
            long minutes = Math.round(last[0] * 1440);
            heart = (int) Math.round(last[1]);
            when = getString(R.string.at_time, String.format(Locale.ROOT, "%d:%02d", minutes / 60, minutes % 60));
        }
        double[] hours = new double[today.buckets];
        for (int i = 0; i < hours.length; i++) hours[i] = today.steps[i];
        LinearLayout pair = new LinearLayout(this);
        today(pair, "steps", getString(R.string.steps), steps > 0 ? String.format(locale(), "%,d", steps) : "—", getString(R.string.today_small), MiniChart.bars(this, hours, accent, tint));
        today(pair, "bio", getString(R.string.heartbeat), heart > 0 ? String.valueOf(heart) : "—", heart > 0 ? "bpm · " + when : when,
                MiniChart.points(this, today.dayPoints, accent, tint));
        add(body, pair, 12);
    }

    private void today(LinearLayout pair, String icon, String label, String value, String detail, View chart) {
        LinearLayout tile = card(surface, 24);
        LinearLayout head = new LinearLayout(this);
        head.setGravity(Gravity.CENTER_VERTICAL);
        head.addView(new Icon(this, icon, accent), new LinearLayout.LayoutParams(dp(20), dp(20)));
        TextView name = text(label, 14, muted, true);
        LinearLayout.LayoutParams nameParams = new LinearLayout.LayoutParams(0, -2, 1);
        nameParams.setMarginStart(dp(7));
        head.addView(name, nameParams);
        tile.addView(head);
        TextView number = text(value, 30, foreground, true);
        number.setLetterSpacing(-.03f);
        number.setMaxLines(1);
        add(tile, number, 6);
        add(tile, text(detail, 12, muted, false), 0);
        add(tile, chart, 10);
        chart.getLayoutParams().height = dp(34);
        tile.setFocusable(true);
        tile.setOnClickListener(v -> goTo(BIOSTATS));
        springy(tile);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, -1, 1);
        params.setMarginEnd(dp(pair.getChildCount() == 0 ? 10 : 0));
        pair.addView(tile, params);
    }

    private void renderSensors() {
        LinearLayout sensors = card(surface, 24);
        feature(sensors, getString(R.string.sensor_heart), Protocol.FEATURE_HEART_RATE);
        feature(sensors, getString(R.string.sensor_steps), Protocol.FEATURE_STEPS);
        feature(sensors, getString(R.string.sensor_motion), Protocol.FEATURE_IMU);
        feature(sensors, getString(R.string.sensor_light), Protocol.FEATURE_AUTO_BRIGHTNESS);
        feature(sensors, getString(R.string.sensor_baro), Protocol.FEATURE_BAROMETER);
        feature(sensors, getString(R.string.sensor_compass), Protocol.FEATURE_MAGNETOMETER);
        add(body, sensors, 4);
        section(getString(R.string.sensor_section_place));
        LinearLayout location = card(surface, 24);
        feature(location, getString(R.string.sensor_gps), Protocol.FEATURE_GNSS);
        add(body, location, 10);
    }

    private void feature(LinearLayout card, String name, int flag) {
        LinearLayout row = new LinearLayout(this);
        row.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout description = column();
        description.addView(text(name, 16, foreground, true));
        boolean supported = capabilities != null && (capabilities.supported & flag) != 0;
        String detail = state != BleWatchClient.State.READY ? getString(R.string.chip_off_long)
                : capabilities == null ? getString(R.string.feature_waiting)
                : !supported ? getString(R.string.feature_missing)
                : (capabilities.enabled & flag) != 0 ? getString(R.string.feature_on) : getString(R.string.feature_off);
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
        effectsPanel.addView(text(getString(R.string.fx_intro), 14, muted, false));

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
        effectsWeb.setContentDescription(getString(R.string.fx_preview));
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
        effectsControls.addView(text(getString(R.string.fx_effect), 13, muted, false));
        add(effectsControls, chips(new String[]{getString(R.string.fx_zap), getString(R.string.fx_like)}, zap ? 0 : 1, which -> {
            fxKind = which == 0 ? "zap" : "like";
            playEffect();
            rebuildEffectControls();
        }), 6);
        add(effectsControls, text(getString(R.string.fx_client), 13, muted, false), 14);
        add(effectsControls, chips(new String[]{"Outkast", "Mialuna"}, "outkast".equals(fxClient) ? 0 : 1, which -> {
            fxClient = which == 0 ? "outkast" : "mialuna";
            playEffect();
            rebuildEffectControls();
        }), 6);
        if (zap) {
            long[] amounts = {21, 2100, 21000, 1000000};
            int selected = 2;
            for (int i = 0; i < amounts.length; i++) if (amounts[i] == fxAmount) selected = i;
            add(effectsControls, text(getString(R.string.fx_amount), 13, muted, false), 14);
            add(effectsControls, chips(new String[]{"21", String.format(locale(), "%.1fk", 2.1), "21k", "1M"}, selected, which -> {
                fxAmount = amounts[which];
                playEffect();
                rebuildEffectControls();
            }), 6);
        }
        Button replay = button(getString(R.string.fx_play), tint, accent);
        replay.setOnClickListener(v -> playEffect());
        add(effectsControls, replay, 18);
        boolean ready = state == BleWatchClient.State.READY;
        Button send = button(ready ? getString(R.string.fx_send) : getString(R.string.fx_send_off), surface, accent);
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
        if (send(frame)) message(getString(R.string.fx_sent));
    }

    private void renderNostr() {
        String method = identity.method();
        LinearLayout identityCard = card(0xFF161619, 24);
        GradientDrawable gradient = new GradientDrawable(GradientDrawable.Orientation.TL_BR,
                new int[]{AppTheme.mix(bright, 0xFF161619, .17f), 0xFF161619});
        gradient.setCornerRadius(dp(24));
        gradient.setStroke(dp(1), AppTheme.mix(bright, 0xFF161619, .32f));
        identityCard.setBackground(gradient);
        LinearLayout lead = new LinearLayout(this);
        lead.setGravity(Gravity.CENTER_VERTICAL);
        Icon signal = new Icon(this, "nostr", bright);
        signal.setBackground(shape(AppTheme.mix(bright, 0xFF161619, .26f), 12));
        lead.addView(signal, new LinearLayout.LayoutParams(dp(42), dp(42)));
        LinearLayout who = column();
        if (method.isEmpty()) who.addView(text(getString(R.string.nostr_link), 21, Color.WHITE, true));
        else {
            identity.refreshName(Sources.only(RelaysPanel.load(this), false));
            String npub = identity.npub();
            String name = identity.name().isEmpty() ? npub.substring(0, Math.min(12, npub.length())) + "…" : identity.name();
            TextView title = text(name, 23, Color.WHITE, true);
            title.setMaxLines(2);
            title.setEllipsize(TextUtils.TruncateAt.END);
            who.addView(title);
            String below = identityMethod(method);
            if (!identity.handle().isEmpty()) below = "@" + identity.handle() + " · " + below;
            else if (identity.name().isEmpty()) {
                below += identity.nameLoading() ? " · " + getString(R.string.nostr_name_search) : " · " + getString(R.string.nostr_name_none);
            }
            add(who, text(below, 14, AppTheme.mix(bright, Color.WHITE, .65f), false), 2);
        }
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(0, -2, 1);
        titleParams.setMarginStart(dp(13));
        lead.addView(who, titleParams);
        identityCard.addView(lead);
        if (method.isEmpty()) {
            add(identityCard, text(getString(R.string.nostr_intro),
                    14, 0xFFD9D6D4, false), 12);
            Button amber = primary(getString(R.string.nostr_amber), identity::loginAmber);
            amber.setEnabled(!identity.busy());
            add(identityCard, amber, 14);
        } else {
            Button copy = button(getString(R.string.nostr_copy), AppTheme.mix(bright, 0xFF161619, .24f), AppTheme.mix(bright, Color.WHITE, .22f));
            copy.setOnClickListener(v -> {
                ClipboardManager clipboard = getSystemService(ClipboardManager.class);
                if (clipboard != null) {
                    clipboard.setPrimaryClip(ClipData.newPlainText("Nostr npub", identity.npub()));
                    if (Build.VERSION.SDK_INT < 33) message(getString(R.string.nostr_copied));
                }
            });
            add(identityCard, copy, 14);
        }
        add(body, identityCard, 4);
        if (identity.busy()) {
            LinearLayout pending = card(surface, 17);
            TextView wait = text(getString(R.string.nostr_wait), 15, foreground, true);
            wait.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            pending.addView(wait);
            Button cancel = button(getString(R.string.cancel), tint, accent);
            cancel.setOnClickListener(v -> identity.cancelActive());
            add(pending, cancel, 8);
            add(body, pending, 11);
        }

        if (method.isEmpty()) {
            add(body, group(
                    act("nostr", "Bunker", getString(R.string.nostr_bunker_sub), !identity.busy(),
                            () -> askIdentity("bunker")),
                    act("person", getString(R.string.nostr_npub), getString(R.string.nostr_npub_sub), !identity.busy(),
                            () -> askIdentity("npub"))), 12);
        } else {
            LinearLayout logout = act("power", getString(R.string.nostr_logout), getString(R.string.nostr_logout_sub), true,
                    () -> new AlertDialog.Builder(this).setTitle(getString(R.string.nostr_logout_title))
                            .setMessage(getString(R.string.nostr_logout_text))
                            .setNegativeButton(getString(R.string.cancel), null).setPositiveButton(getString(R.string.nostr_logout_yes), (dialog, which) -> identity.logout()).show());
            if ("npub".equals(method)) add(body, group(logout), 12);
            else {
                boolean signed = identity.signatureConfirmed();
                add(body, group(row("key", getString(R.string.nostr_check), signed ? getString(R.string.nostr_checked)
                        : getString(R.string.nostr_check_sub), signed ? good() : muted, signed ? "check" : "arrow",
                        signed ? good() : muted, identity.busy() ? null : identity::checkSignature), logout), 12);
            }
        }
    }

    String identityMethod(String method) {
        return switch (method) {
            case "amber" -> getString(R.string.nostr_by_amber);
            case "bunker" -> getString(R.string.nostr_by_bunker);
            case "nsec" -> getString(R.string.nostr_by_nsec); // from an older version, see NostrIdentity.login
            default -> getString(R.string.nostr_by_npub);
        };
    }

    /** Asks for what a way to sign in needs: a bunker address or a public key. Never a private key. */
    void askIdentity(String method) {
        switch (method) {
            case "bunker" -> askIdentity(method, getString(R.string.nostr_bunker_title), "bunker://…",
                    getString(R.string.nostr_bunker_text));
            default -> askIdentity(method, getString(R.string.nostr_npub_title), "npub1…",
                    getString(R.string.nostr_npub_text));
        }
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
                .setNegativeButton(getString(R.string.cancel), null).setPositiveButton(getString(R.string.continue_), null).create();
        if (sensitive && dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.setOnShowListener(v -> {
            if (sensitive && dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
            dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(button -> {
                String value = key.getText().toString().trim();
                if (value.isEmpty()) {
                    key.setError(getString(R.string.field_empty, hint));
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
        new AlertDialog.Builder(this).setTitle(getString(R.string.signer_title))
                .setMessage(getString(R.string.signer_text, uri.getHost()))
                .setNegativeButton(getString(R.string.signer_cancel), (dialog, which) -> identity.cancelActive())
                .setPositiveButton(getString(R.string.signer_open), (dialog, which) -> {
                    try {
                        startActivity(new Intent(Intent.ACTION_VIEW, uri).addCategory(Intent.CATEGORY_BROWSABLE));
                    } catch (android.content.ActivityNotFoundException error) {
                        message(getString(R.string.no_browser));
                    }
                }).show();
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == BACKUP_EXPORT || requestCode == BACKUP_IMPORT) {
            Uri uri = resultCode == RESULT_OK && data != null ? data.getData() : null;
            if (requestCode == BACKUP_EXPORT) writeBackup(uri);
            else readBackup(uri);
        } else if (FaceStudio.handlesRequest(requestCode)) studio().onActivityResult(requestCode, resultCode, data);
        else identity.onActivityResult(requestCode, resultCode, data);
    }

    void openRelays() {
        goTo(RELAYS);
    }

    /** The owner changed the relays: the store's list is out of date. */
    void sourcesChanged() {
        if (store != null) store.sourcesChanged();
    }

    private void renderSettings() {
        boolean paired = pairing.hasPairing();
        String sensors = capabilities == null ? (state == BleWatchClient.State.READY ? getString(R.string.feature_waiting) : getString(R.string.chip_off_long))
                : getString(R.string.active_of, Integer.bitCount(capabilities.enabled & capabilities.supported),
                Integer.bitCount(capabilities.supported));
        section(getString(R.string.tab_watch));
        add(body, group(
                row("watch", getString(R.string.set_link), paired ? status() : getString(R.string.no_watch), () -> goTo(LINK)),
                row("phone", getString(R.string.page_calls), callsSummary(), () -> goTo(CALLS)),
                row("card", getString(R.string.card_title), getString(R.string.card_sub), () -> goTo(CARD)),
                row("pulse", getString(R.string.page_sensors), sensors, () -> goTo(SENSORS))), 8);
        section("Nostr");
        String method = identity.method();
        add(body, group(
                row("person", getString(R.string.set_nostr), method.isEmpty() ? getString(R.string.set_nostr_none)
                        : (identity.name().isEmpty() ? "" : identity.name() + " · ") + identityMethod(method), () -> goTo(NOSTR)),
                row("relay", getString(R.string.page_relays), RelaysPanel.summary(this), this::openRelays)), 8);
        section(getString(R.string.set_phone));
        boolean access = notificationAccess();
        String[] modes = {getString(R.string.mode_system), getString(R.string.mode_light), getString(R.string.mode_dark)};
        add(body, group(
                row("bell", getString(R.string.page_notifications), access ? getString(R.string.notif_ok) : getString(R.string.notif_missing),
                        access ? muted : danger(), "arrow", access ? muted : danger(), () -> goTo(NOTIFY)),
                row("palette", getString(R.string.page_look), modes[AppTheme.mode(this)] + " · " + getString(AppTheme.NAMES[AppTheme.accent(this)]),
                        () -> goTo(LOOK))), 8);
        section(getString(R.string.set_data));
        add(body, group(
                act("key", getString(R.string.backup_export), getString(R.string.backup_export_sub), true, this::exportData),
                act("refresh", getString(R.string.backup_import), getString(R.string.backup_import_sub), true, this::importData)), 8);
        section(getString(R.string.set_project));
        add(body, group(row("spark", getString(R.string.set_support), LIGHTNING_ADDRESS, this::donate)), 8);
    }

    /** The passphrase chosen for the export, kept only until the file is written. */
    private char[] backupPassphrase;

    private static char[] chars(EditText field) {
        android.text.Editable text = field.getText();
        char[] out = new char[text.length()];
        text.getChars(0, text.length(), out, 0);
        return out;
    }

    private static void wipe(char[] value) {
        if (value != null) Arrays.fill(value, '\0');
    }

    private void exportData() {
        int secret = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD;
        EditText first = field(getString(R.string.backup_pass_hint), secret);
        EditText again = field(getString(R.string.backup_pass_again), secret);
        LinearLayout fields = column();
        fields.setPadding(dp(22), dp(4), dp(22), 0);
        add(fields, first, 0);
        add(fields, again, 8);
        new AlertDialog.Builder(this).setTitle(getString(R.string.backup_pass_title))
                .setMessage(getString(R.string.backup_pass_text)).setView(fields)
                .setNegativeButton(getString(R.string.cancel), null)
                .setPositiveButton(getString(R.string.backup_export), (dialog, which) -> {
                    char[] a = chars(first), b = chars(again);
                    first.setText("");
                    again.setText("");
                    if (a.length < dev.spellboundfit.backup.BackupCrypto.MIN_PASSPHRASE) {
                        message(getString(R.string.backup_pass_short));
                        wipe(a);
                    } else if (!Arrays.equals(a, b)) {
                        message(getString(R.string.backup_pass_mismatch));
                        wipe(a);
                    } else {
                        wipe(backupPassphrase);
                        backupPassphrase = a;
                        String day = new java.text.SimpleDateFormat("yyyy-MM-dd", java.util.Locale.ROOT).format(new java.util.Date());
                        startActivityForResult(new Intent(Intent.ACTION_CREATE_DOCUMENT)
                                .addCategory(Intent.CATEGORY_OPENABLE).setType("application/octet-stream")
                                .putExtra(Intent.EXTRA_TITLE, "spellboundfit-" + day + ".sbfbackup"), BACKUP_EXPORT);
                    }
                    wipe(b);
                }).show();
    }

    private void writeBackup(Uri uri) {
        char[] passphrase = backupPassphrase;
        backupPassphrase = null;
        if (uri == null || passphrase == null) {
            wipe(passphrase);
            return;
        }
        message(getString(R.string.backup_working));
        android.content.Context app = getApplicationContext();
        new Thread(() -> {
            byte[] content = null;
            boolean ok = false;
            try {
                content = DataBackup.collect(app);
                byte[] sealed = dev.spellboundfit.backup.BackupCrypto.seal(content, passphrase);
                try (java.io.OutputStream out = getContentResolver().openOutputStream(uri, "wt")) {
                    if (out == null) throw new IOException("no output");
                    out.write(sealed);
                }
                ok = true;
            } catch (Exception error) {
                ok = false;
            } finally {
                if (content != null) Arrays.fill(content, (byte) 0);
                wipe(passphrase);
            }
            boolean saved = ok;
            runOnUiThread(() -> message(getString(saved ? R.string.backup_saved : R.string.backup_save_failed)));
        }, "backup-export").start();
    }

    private void importData() {
        startActivityForResult(new Intent(Intent.ACTION_OPEN_DOCUMENT)
                .addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"), BACKUP_IMPORT);
    }

    private void readBackup(Uri uri) {
        if (uri == null) return;
        new Thread(() -> {
            byte[] file = null;
            try (java.io.InputStream in = getContentResolver().openInputStream(uri)) {
                if (in == null) throw new IOException("no input");
                java.io.ByteArrayOutputStream all = new java.io.ByteArrayOutputStream();
                byte[] buf = new byte[65536];
                for (int n; (n = in.read(buf)) > 0; ) {
                    if (all.size() + n > (80 << 20)) throw new IOException("too large");
                    all.write(buf, 0, n);
                }
                file = all.toByteArray();
            } catch (IOException | SecurityException ignored) {
                // Reported below as not a backup.
            }
            byte[] read = file;
            runOnUiThread(() -> {
                if (!dev.spellboundfit.backup.BackupCrypto.looksLikeBackup(read)) message(getString(R.string.backup_not_ours));
                else askBackupPassphrase(read);
            });
        }, "backup-read").start();
    }

    private void askBackupPassphrase(byte[] file) {
        EditText pass = field(getString(R.string.backup_pass_hint), InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        LinearLayout fields = column();
        fields.setPadding(dp(22), dp(4), dp(22), 0);
        add(fields, pass, 0);
        new AlertDialog.Builder(this).setTitle(getString(R.string.backup_pass_title))
                .setMessage(getString(R.string.backup_open_text)).setView(fields)
                .setNegativeButton(getString(R.string.cancel), null)
                .setPositiveButton(getString(R.string.backup_import), (dialog, which) -> {
                    char[] passphrase = chars(pass);
                    pass.setText("");
                    message(getString(R.string.backup_working));
                    new Thread(() -> {
                        byte[] content = null;
                        DataBackup.Summary summary = null;
                        int problem = 0;
                        try {
                            content = dev.spellboundfit.backup.BackupCrypto.open(file, passphrase);
                            summary = DataBackup.summarize(content);
                        } catch (dev.spellboundfit.backup.BackupCrypto.WrongPassphrase wrong) {
                            problem = R.string.backup_wrong_pass;
                        } catch (Exception error) {
                            problem = R.string.backup_not_ours;
                        } finally {
                            wipe(passphrase);
                        }
                        byte[] opened = content;
                        DataBackup.Summary found = summary;
                        int failure = problem;
                        runOnUiThread(() -> {
                            if (failure != 0 || opened == null || found == null) message(getString(failure != 0 ? failure : R.string.backup_not_ours));
                            else confirmRestore(opened, found);
                        });
                    }, "backup-open").start();
                }).show();
    }

    private void confirmRestore(byte[] content, DataBackup.Summary summary) {
        String when = java.text.DateFormat.getDateTimeInstance(java.text.DateFormat.MEDIUM, java.text.DateFormat.SHORT)
                .format(new java.util.Date(summary.created));
        String yes = getString(R.string.backup_yes), no = getString(R.string.backup_no);
        new AlertDialog.Builder(this).setTitle(getString(R.string.backup_confirm_title))
                .setMessage(getString(R.string.backup_confirm_text, when, summary.settings, summary.healthRecords,
                        summary.pairing ? yes : no, summary.nostr ? yes : no))
                .setNegativeButton(getString(R.string.cancel), (dialog, which) -> Arrays.fill(content, (byte) 0))
                .setOnCancelListener(dialog -> Arrays.fill(content, (byte) 0))
                .setPositiveButton(getString(R.string.backup_replace), (dialog, which) -> {
                    disconnect();
                    android.content.Context app = getApplicationContext();
                    new Thread(() -> {
                        boolean ok;
                        try {
                            DataBackup.restore(app, content);
                            ok = true;
                        } catch (Exception error) {
                            ok = false;
                        } finally {
                            Arrays.fill(content, (byte) 0);
                        }
                        boolean restored = ok;
                        runOnUiThread(() -> {
                            message(getString(restored ? R.string.backup_restored : R.string.backup_restore_failed));
                            recreate();
                        });
                    }, "backup-restore").start();
                }).show();
    }

    private String callsSummary() {
        boolean names = checkSelfPermission(Manifest.permission.READ_CONTACTS) == PackageManager.PERMISSION_GRANTED;
        boolean voice = SpeechModel.supported() ? SpeechModel.installedFor(this, locale().getLanguage()) != null
                : checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED;
        return (names ? getString(R.string.contacts_names) : getString(R.string.contacts_numbers)) + " · " + (voice ? getString(R.string.dictation_ready) : getString(R.string.dictation_off));
    }

    /** The watch itself: the link, its clock, the pairing. */
    private void renderLink() {
        boolean ready = state == BleWatchClient.State.READY, paired = pairing.hasPairing();
        LinearLayout info = card(surface, 24);
        info.addView(text(paired ? "Pixel Watch 3" : getString(R.string.no_watch), 20, foreground, true));
        TextView how = text(status(), 14, ready ? good() : muted, false);
        how.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        add(info, how, 3);
        if (paired) {
            add(info, text(pairing.address() + (ready ? " · " + cipher() : ""), 12, muted, false), 6);
        }
        if (ready) {
            Button off = button(getString(R.string.disconnect), tint, foreground);
            off.setOnClickListener(v -> disconnect());
            add(info, off, 14);
        } else {
            add(info, primary(!paired ? getString(R.string.pair_watch) : linking() ? getString(R.string.cancel) : getString(R.string.connect), () -> {
                if (!paired) showPairing();
                else if (linking()) disconnect();
                else ensureBluetooth(false, this::connect);
            }), 14);
        }
        add(body, info, 4);
        if (!paired) return;
        section(getString(R.string.maintenance));
        add(body, group(
                act("refresh", getString(R.string.refresh), getString(R.string.refresh_sub), ready, this::queryStatus),
                act("clock", getString(R.string.clock_sync), getString(R.string.clock_sync_sub), ready && pendingClock < 0, this::syncClock)), 8);
        renderUpdates();
        section(getString(R.string.pairing));
        LinearLayout forget = act("trash", getString(R.string.unpair), getString(R.string.unpair_sub), true,
                () -> new AlertDialog.Builder(this).setTitle(getString(R.string.unpair_title))
                        .setMessage(getString(R.string.unpair_text))
                        .setNegativeButton(getString(R.string.cancel), null).setPositiveButton(getString(R.string.remove), (dialog, which) -> forget())
                        .show());
        add(body, group(act("watch", getString(R.string.pair_again), getString(R.string.pair_again_sub), true, this::showPairing), forget), 8);
    }

    private void syncClock() {
        long now = System.currentTimeMillis();
        int offset = TimeZone.getDefault().getOffset(now) / 60000;
        int seq = CompanionForegroundService.nextSeq();
        if (seq >= 0 && send(Protocol.encodeTimeSync(seq, now / 1000, offset))) {
            pendingClock = seq;
            timer.postDelayed(clockTimeout, 5000);
            render();
        }
    }

    private void renderCalls() {
        boolean linked = state == BleWatchClient.State.READY;
        add(body, text(getString(R.string.calls_intro), 14, muted, false), 0);
        LinearLayout calls = act("phone", getString(R.string.calls_pair), linked
                ? getString(R.string.calls_pair_sub) : getString(R.string.connect_first), linked,
                () -> ensureBluetooth(true, () -> {
                    if (!CompanionForegroundService.pairForCalls(this::message)) message(getString(R.string.watch_not_connected));
                }));
        LinearLayout contacts = need("person", getString(R.string.contacts),
                checkSelfPermission(Manifest.permission.READ_CONTACTS) == PackageManager.PERMISSION_GRANTED,
                getString(R.string.contacts_ok), getString(R.string.contacts_ask),
                () -> requestPermissions(new String[]{Manifest.permission.READ_CONTACTS}, REQUEST_CONTACTS));
        if (!SpeechModel.supported()) {
            add(body, group(calls, contacts, need("mic", getString(R.string.mic),
                    checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED,
                    getString(R.string.mic_ok), getString(R.string.mic_ask),
                    () -> requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, REQUEST_RECORD_AUDIO))), 14);
            return;
        }
        // Parakeet knows no Chinese or Japanese; once it is there, the light model has nothing to add.
        String language = locale().getLanguage();
        SpeechModel light = SpeechModel.light(language);
        boolean accurate = SpeechModel.ACCURATE.understands(language), haveAccurate = accurate && SpeechModel.ACCURATE.installed(this);
        List<View> rows = new ArrayList<>(Arrays.asList(calls, contacts));
        if (accurate) {
            rows.add(speechModel(SpeechModel.ACCURATE, getString(R.string.dictation), getString(R.string.model_ready),
                    getString(R.string.model_get, SpeechModel.ACCURATE.megabytes())));
        }
        boolean offerLight = light != null && (!haveAccurate || light.installed(this) || light.progress() >= 0);
        if (offerLight) {
            String name = locale().getDisplayLanguage(locale());
            rows.add(speechModel(light, getString(accurate ? R.string.model_light : R.string.dictation),
                    getString(R.string.model_light_ready, name), getString(R.string.model_light_get, name, light.megabytes())));
        }
        add(body, group(rows.toArray(new View[0])), 14);
        if (accurate && !haveAccurate) add(body, text(getString(R.string.model_text), 13, muted, false), 10);
        if (offerLight && !light.installed(this)) add(body, text(getString(R.string.model_light_text), 13, muted, false), 10);
    }

    /** One speech model: there, being downloaded, or to be downloaded with a tap. */
    private LinearLayout speechModel(SpeechModel model, String title, String ready, String get) {
        int percent = model.progress();
        TextView[] detail = new TextView[1];
        LinearLayout row = need("mic", title, model.installed(this), ready,
                percent >= 0 ? getString(R.string.model_loading, percent) : get, () -> {
                    if (model.progress() >= 0) return;
                    model.download(this, text -> {
                        message(text);
                        if (model.progress() >= 0) detail[0].setText(getString(R.string.model_loading, model.progress()));
                        else if (!isDestroyed()) render();
                    });
                });
        detail[0] = (TextView) row.getTag();
        return row;
    }

    private void renderNotify() {
        boolean ready = state == BleWatchClient.State.READY, access = notificationAccess();
        lastNotificationAccess = access;
        add(body, text(getString(R.string.notify_intro), 14, muted, false), 0);
        add(body, group(
                row("bell", getString(R.string.notify_access), access ? getString(R.string.allowed) : getString(R.string.notify_access_ask),
                        access ? muted : danger(), access ? "check" : "arrow", access ? good() : danger(), this::openNotificationAccess),
                row("apps", getString(R.string.notify_apps), getString(R.string.notify_apps_sub), () -> new NotificationAppsDialog(this).show()),
                act("send", getString(R.string.notify_test), ready ? getString(R.string.notify_test_sub) : getString(R.string.connect_first), ready, this::testNotification)), 14);
    }

    private void testNotification() {
        int seq = CompanionForegroundService.nextSeq();
        if (seq >= 0 && send(Protocol.encodeNotifyPost(seq, 0xFD000001L, System.currentTimeMillis() / 1000L,
                "SpellboundFit", getString(R.string.notify_test_title), getString(R.string.notify_test_text),
                Collections.<String>emptyList()))) {
            message(getString(R.string.notify_test_done));
        }
    }

    /** Light, dark or the system's, and the accent: applied by recreating the screen. */
    private void renderAppearance() {
        LinearLayout look = card(surface, 24);
        look.addView(text(getString(R.string.theme), 14, muted, true));
        int mode = AppTheme.mode(this);
        add(look, chips(new String[]{getString(R.string.mode_system_short), getString(R.string.mode_light), getString(R.string.mode_dark)}, mode, which -> {
            if (which == AppTheme.mode(this)) return;
            AppTheme.setMode(this, which);
            recreate();
        }), 6);
        add(look, text(getString(R.string.accent_is, getString(AppTheme.NAMES[AppTheme.accent(this)])), 14, muted, true), 20);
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
                swatch.setContentDescription(getString(i == selected ? R.string.color_chosen : R.string.color_is, getString(AppTheme.NAMES[i])));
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
        add(body, look, 4);
        LinearLayout sample = card(surface, 24);
        sample.addView(text(getString(R.string.preview), 14, muted, true));
        LinearLayout icons = new LinearLayout(this);
        for (String kind : new String[]{"studio", "bio", "bell", "spark"}) {
            FrameLayout cell = new FrameLayout(this);
            cell.addView(disc(kind, 56), new FrameLayout.LayoutParams(dp(56), dp(56), Gravity.CENTER));
            icons.addView(cell, new LinearLayout.LayoutParams(0, dp(60), 1));
        }
        add(sample, icons, 10);
        add(body, sample, 12);
    }

    private GradientDrawable ring(int color) {
        GradientDrawable ring = new GradientDrawable();
        ring.setShape(GradientDrawable.OVAL);
        ring.setColor(Color.TRANSPARENT);
        ring.setStroke(dp(2), color);
        return ring;
    }

    /** Lightning tips to the author: opens a wallet, or copies the address when none is installed. */
    private void donate() {
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse("lightning:" + LIGHTNING_ADDRESS)));
        } catch (android.content.ActivityNotFoundException noWallet) {
            ClipboardManager clipboard = getSystemService(ClipboardManager.class);
            if (clipboard != null) {
                clipboard.setPrimaryClip(ClipData.newPlainText("Lightning address", LIGHTNING_ADDRESS));
            }
            message(getString(R.string.no_wallet, LIGHTNING_ADDRESS));
        }
    }

    /** The language of the texts, with the owner's region: English where the app has no translation. */
    Locale locale() {
        Locale wanted = getResources().getConfiguration().getLocales().get(0);
        String shown = getString(R.string.language);
        return wanted.getLanguage().equals(shown) ? wanted : Locale.forLanguageTag(shown);
    }

    private String status() {
        return switch (state) {
            case CONNECTING -> getString(R.string.link_connecting);
            case AUTHENTICATING -> getString(R.string.link_checking);
            case READY -> getString(R.string.link_ready);
            case FAILED -> getString(R.string.link_failed);
            default -> pairing.hasPairing() ? getString(R.string.chip_off) : getString(R.string.link_unpaired);
        };
    }

    private String cipher() {
        return protocolVersion >= 3 ? "v3 FIPS 140-3" : protocolVersion == 2 ? "v2 X25519" : "v1";
    }

    private BleWatchClient pairClient;

    /** Pairing by comparing a six-digit number: nothing to type, nothing to copy. */
    private void showPairing() {
        LinearLayout form = column();
        form.setPadding(dp(24), dp(6), dp(24), dp(8));
        TextView intro = text(getString(R.string.pair_intro),
                14, muted, false);
        form.addView(intro);
        TextView scanStatus = text("", 13, muted, false);
        LinearLayout devices = column();
        Button find = button(getString(R.string.pair_find), tint, accent);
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
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle(getString(R.string.pair_watch)).setView(form)
                .setNegativeButton(getString(R.string.cancel), null).setNeutralButton(getString(R.string.pair_manual), null)
                .setPositiveButton(getString(R.string.pair_match), null).create();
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
                    hint.setText(getString(R.string.pair_compare));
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
                        message(getString(R.string.pair_save_failed));
                    } finally {
                        Arrays.fill(psk, (byte) 0);
                    }
                    closePairClient.run();
                    dialog.dismiss();
                    if (paired[0]) {
                        message(getString(R.string.pair_done));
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
                scanStatus.setText(getString(R.string.pair_with, mac));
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
                    hint.setText(getString(R.string.pair_now_watch));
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

    private String pairingFailure(int reason) {
        switch (reason) {
            case PairingHandshake.ABORT_CLOSED:
                return getString(R.string.pair_err_closed);
            case PairingHandshake.ABORT_REJECTED:
                return getString(R.string.pair_err_rejected);
            case PairingHandshake.ABORT_TIMEOUT:
                return getString(R.string.pair_err_timeout);
            case PairingHandshake.ABORT_BUSY:
                return getString(R.string.pair_err_busy);
            case PairingHandshake.ABORT_TRIES:
                return getString(R.string.pair_err_tries);
            case BleWatchClient.FAILED_LINK:
                return getString(R.string.pair_err_link);
            default:
                return getString(R.string.pair_err_other);
        }
    }

    /** The old way: the watch's 64-character key typed or pasted in. Kept for watches paired from the console. */
    private void showPairingKey() {
        LinearLayout form = column();
        form.setPadding(dp(24), dp(6), dp(24), dp(8));
        EditText address = field(getString(R.string.key_address), InputType.TYPE_CLASS_TEXT);
        address.setText(pairing.address());
        form.addView(address);
        TextView scanStatus = text("", 13, muted, false);
        LinearLayout devices = column();
        Button find = button(getString(R.string.key_search), tint, accent);
        find.setOnClickListener(v -> ensureBluetooth(true, () -> startScan(mac -> address.setText(mac), devices, scanStatus)));
        add(form, find, 6);
        add(form, scanStatus, 6);
        form.addView(devices);
        EditText psk = field(getString(R.string.key_field), InputType.TYPE_CLASS_TEXT
                | InputType.TYPE_TEXT_VARIATION_PASSWORD | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        add(form, psk, 10);
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle(getString(R.string.pair_watch)).setView(form)
                .setNegativeButton(getString(R.string.cancel), null).setPositiveButton(getString(R.string.save), null).create();
        dialog.getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE);
        dialog.setOnDismissListener(ignored -> stopScan());
        dialog.setOnShowListener(ignored -> dialog.getButton(AlertDialog.BUTTON_POSITIVE)
                .setOnClickListener(v -> {
                    String mac = address.getText().toString().trim().toUpperCase(Locale.ROOT);
                    if (!BluetoothAdapter.checkBluetoothAddress(mac)) {
                        address.setError(getString(R.string.key_bad_address));
                        return;
                    }
                    byte[] key;
                    try {
                        key = PairingStore.parse(psk.getText().toString());
                    } catch (IllegalArgumentException error) {
                        psk.setError(getString(R.string.key_bad));
                        return;
                    }
                    try {
                        pairing.save(mac, key);
                        disconnect();
                        psk.getText().clear();
                        dialog.dismiss();
                        render();
                    } catch (GeneralSecurityException | IOException error) {
                        message(getString(R.string.pair_save_failed));
                    } finally {
                        Arrays.fill(key, (byte) 0);
                    }
                }));
        dialog.show();
    }

    private void connect() {
        if (!pairing.hasPairing()) return;
        getPreferences(MODE_PRIVATE).edit().putBoolean(LINK_WANTED, true).apply();
        CompanionForegroundService.startConnection(this);
    }

    private void disconnect() {
        getPreferences(MODE_PRIVATE).edit().putBoolean(LINK_WANTED, false).apply();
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
            message(getString(R.string.unpair_failed));
        }
    }

    private void ensureBluetooth(boolean scanning, Runnable action) {
        if (adapter == null) {
            message(getString(R.string.bt_none));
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
        if (code == REQUEST_ONBOARDING) {
            if (onboarding != null) onboarding.onPermissions(permissions, results);
            return;
        }
        if (code == REQUEST_CONTACTS) {
            boolean granted = results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED;
            message(granted ? getString(R.string.contacts_granted) : getString(R.string.contacts_denied));
            render();
            return;
        }
        if (code == REQUEST_RECORD_AUDIO) {
            boolean granted = results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED;
            message(granted ? getString(R.string.mic_granted) : getString(R.string.mic_denied));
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
                message(getString(R.string.bt_permission));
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
            label.setText(getString(R.string.scan_none));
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
                    label.setText(getString(R.string.scan_pick));
                    Button option = button(mac, tint, accent);
                    option.setOnClickListener(v -> {
                        stopScan();
                        results.removeAllViews();
                        label.setText(getString(R.string.scan_picked));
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
                        label.setText(getString(R.string.scan_failed));
                    }
                });
            }
        };
        label.setText(getString(R.string.scan_running));
        scanTimeout = () -> {
            stopScan();
            if (seen.isEmpty()) label.setText(getString(R.string.scan_empty));
        };
        try {
            ScanFilter filter = new ScanFilter.Builder().setServiceUuid(new ParcelUuid(BleWatchClient.SERVICE_UUID)).build();
            scanner.startScan(Collections.singletonList(filter),
                    new ScanSettings.Builder().setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY).build(), scan);
            timer.postDelayed(scanTimeout, 12000);
        } catch (SecurityException | IllegalStateException error) {
            stopScan();
            label.setText(getString(R.string.scan_none));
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
        message(getString(R.string.cmd_unconfirmed));
        render();
    };

    private final Runnable clockTimeout = () -> {
        pendingClock = -1;
        message(getString(R.string.clock_unconfirmed));
        render();
    };

    private boolean send(byte[] frame) {
        if (CompanionForegroundService.sendFrame(frame)) return true;
        message(getString(R.string.cmd_not_sent));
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
                cardAsked = false;
            }
            render();
            if (state == BleWatchClient.State.READY && cardLink != null && tab == CARD) {
                String link = cardLink;
                cardLink = null;
                setUpCard(link);
            } else offerUpdate();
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
                message(accepted ? getString(R.string.clock_done) : getString(R.string.clock_refused));
                render();
            } else if (pendingFeature == seq && !accepted) {
                timer.removeCallbacks(statusTimeout);
                pendingFeature = -1;
                message(getString(R.string.sensor_refused));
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
        TextView view = text(title, 14, muted, true);
        if (Build.VERSION.SDK_INT >= 28) view.setAccessibilityHeading(true);
        view.setPadding(dp(6), 0, 0, 0);
        add(body, view, body.getChildCount() == 0 ? 2 : 20);
    }

    void message(String value) {
        Toast.makeText(this, value, Toast.LENGTH_SHORT).show();
    }

    Button primary(String label, Runnable action) {
        Button button = button(label, bright, INK);
        button.setOnClickListener(v -> action.run());
        springy(button);
        return button;
    }

    RippleDrawable ripple(int fill, int radius) {
        return new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000),
                shape(fill, radius), null);
    }

    void styleButton(Button button, int fill, int color) {
        GradientDrawable plate = shape(fill, 16);
        if (fill == surface) plate.setStroke(dp(1), line); // on a card of the same colour
        button.setBackground(new RippleDrawable(ColorStateList.valueOf(dark ? 0x26FFFFFF : 0x20000000), plate, null));
        button.setTextColor(new ColorStateList(new int[][]{
                new int[]{-android.R.attr.state_enabled}, new int[]{}},
                new int[]{muted, color}));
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
            canvas.drawText(new java.text.SimpleDateFormat("HH:mm", Locale.ROOT)
                    .format(new java.util.Date()), 60, 81, paint);
            paint.setColor(AppTheme.mix(bright, Color.WHITE, .62f));
            paint.setTextSize(6.5f);
            paint.setTypeface(Typeface.MONOSPACE);
            canvas.drawText("SPELLBOUND", 60, 94, paint);
            canvas.restore();
        }
    }
}
