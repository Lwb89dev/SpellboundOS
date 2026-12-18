package dev.spellboundfit;

import android.app.Dialog;
import android.content.Intent;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.graphics.drawable.Drawable;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.widget.BaseAdapter;
import android.widget.Button;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.Switch;
import android.widget.TextView;
import dev.spellboundfit.service.AppFilter;
import dev.spellboundfit.service.NotificationFilterStore;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;

/**
 * Full-screen list of the phone's apps with a switch each: which of them may
 * send notifications to the watch. Apps that have already sent some come first.
 */
final class NotificationAppsDialog extends Dialog {
    private static final class App {
        final String pkg;
        final String label;
        final boolean seen;

        App(String pkg, String label, boolean seen) {
            this.pkg = pkg;
            this.label = label;
            this.seen = seen;
        }
    }

    private final MainActivity app;
    private final List<App> all = new ArrayList<>();
    private final List<App> shown = new ArrayList<>();
    private final Map<String, Drawable> icons = new HashMap<>();
    private final Rows rows = new Rows();
    private final TextView status;
    private AppFilter filter;
    private String query = "";

    NotificationAppsDialog(MainActivity app) {
        super(app, android.R.style.Theme_DeviceDefault_NoActionBar);
        this.app = app;
        filter = NotificationFilterStore.filter(app);

        LinearLayout page = app.column();
        page.setBackgroundColor(app.background);
        page.setOnApplyWindowInsetsListener((view, insets) -> {
            int side = app.dp(19);
            if (android.os.Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                view.setPadding(bars.left + side, bars.top + app.dp(12), bars.right + side, bars.bottom);
            } else {
                view.setPadding(insets.getSystemWindowInsetLeft() + side, insets.getSystemWindowInsetTop() + app.dp(12),
                        insets.getSystemWindowInsetRight() + side, insets.getSystemWindowInsetBottom());
            }
            return insets;
        });
        page.addView(app.text(app.getString(R.string.apps_title), 24, app.foreground, true));
        app.add(page, app.text(app.getString(R.string.apps_text), 14, app.muted, false), 6);

        EditText search = app.field(app.getString(R.string.apps_search), InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        search.setTextColor(app.foreground);
        search.setHintTextColor(app.muted);
        search.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) {}
            @Override public void afterTextChanged(Editable s) {
                query = s.toString().trim().toLowerCase(Locale.ROOT);
                refresh();
            }
        });
        app.add(page, search, 10);

        LinearLayout bulk = new LinearLayout(app);
        bulk.addView(bulkButton(app.getString(R.string.apps_all_on), true), new LinearLayout.LayoutParams(0, -2, 1));
        LinearLayout.LayoutParams second = new LinearLayout.LayoutParams(0, -2, 1);
        second.setMarginStart(app.dp(8));
        bulk.addView(bulkButton(app.getString(R.string.apps_all_off), false), second);
        app.add(page, bulk, 8);
        status = app.text(app.getString(R.string.apps_loading), 12, app.muted, false);
        app.add(page, status, 8);

        ListView list = new ListView(app);
        list.setDivider(null);
        list.setAdapter(rows);
        LinearLayout.LayoutParams fill = new LinearLayout.LayoutParams(-1, 0, 1);
        fill.topMargin = app.dp(6);
        page.addView(list, fill);
        Button done = app.primary(app.getString(R.string.done), this::dismiss);
        LinearLayout.LayoutParams end = new LinearLayout.LayoutParams(-1, -2);
        end.topMargin = app.dp(8);
        end.bottomMargin = app.dp(12);
        page.addView(done, end);
        setContentView(page);
        if (android.os.Build.VERSION.SDK_INT >= 30) getWindow().setDecorFitsSystemWindows(false);
        new Thread(this::load, "notification-apps").start();
    }

    private Button bulkButton(String label, boolean allow) {
        Button button = app.button(label, app.tint, app.accent);
        button.setOnClickListener(v -> {
            NotificationFilterStore.setAll(app, allow);
            refresh();
        });
        return button;
    }

    /** Names and icons are read off the main thread: there may be hundreds of apps. */
    private void load() {
        PackageManager pm = app.getPackageManager();
        Set<String> seen = NotificationFilterStore.seenPackages(app);
        Map<String, App> found = new HashMap<>();
        Map<String, Drawable> pictures = new HashMap<>();
        Intent launcher = new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER);
        for (ResolveInfo info : pm.queryIntentActivities(launcher, 0)) {
            ApplicationInfo ai = info.activityInfo == null ? null : info.activityInfo.applicationInfo;
            if (ai != null) put(pm, ai, seen, found, pictures);
        }
        for (String pkg : seen) {
            if (found.containsKey(pkg)) continue;
            try {
                put(pm, pm.getApplicationInfo(pkg, 0), seen, found, pictures);
            } catch (PackageManager.NameNotFoundException hidden) {
                found.put(pkg, new App(pkg, pkg, true)); // not visible to this app, or removed
            }
        }
        found.remove(app.getPackageName());
        List<App> sorted = new ArrayList<>(found.values());
        sorted.sort((a, b) -> a.seen != b.seen ? (a.seen ? -1 : 1) : a.label.compareToIgnoreCase(b.label));
        app.runOnUiThread(() -> {
            if (!isShowing()) return;
            all.addAll(sorted);
            icons.putAll(pictures);
            refresh();
        });
    }

    private static void put(PackageManager pm, ApplicationInfo ai, Set<String> seen, Map<String, App> found,
                            Map<String, Drawable> pictures) {
        if (found.containsKey(ai.packageName)) return;
        CharSequence label = pm.getApplicationLabel(ai);
        found.put(ai.packageName, new App(ai.packageName,
                label == null || label.length() == 0 ? ai.packageName : label.toString(), seen.contains(ai.packageName)));
        pictures.put(ai.packageName, pm.getApplicationIcon(ai));
    }

    private void refresh() {
        filter = NotificationFilterStore.filter(app);
        shown.clear();
        int on = 0;
        for (App a : all) {
            if (filter.allows(a.pkg)) on++;
            if (query.isEmpty() || a.label.toLowerCase(Locale.ROOT).contains(query)
                    || a.pkg.toLowerCase(Locale.ROOT).contains(query)) {
                shown.add(a);
            }
        }
        status.setText(all.isEmpty() ? app.getString(R.string.apps_loading) : app.getString(R.string.active_of, on, all.size()));
        rows.notifyDataSetChanged();
    }

    private final class Rows extends BaseAdapter {
        @Override public int getCount() { return shown.size(); }
        @Override public Object getItem(int position) { return shown.get(position); }
        @Override public long getItemId(int position) { return position; }

        @Override
        public View getView(int position, View old, ViewGroup parent) {
            App a = shown.get(position);
            LinearLayout row = old instanceof LinearLayout ? (LinearLayout) old : newRow();
            ((ImageView) row.getChildAt(0)).setImageDrawable(icons.get(a.pkg));
            LinearLayout names = (LinearLayout) row.getChildAt(1);
            ((TextView) names.getChildAt(0)).setText(a.label);
            ((TextView) names.getChildAt(1)).setText(a.seen ? app.getString(R.string.apps_seen) : a.pkg);
            Switch sw = (Switch) row.getChildAt(2);
            sw.setOnCheckedChangeListener(null); // the row is recycled: this is not the user's tap
            sw.setChecked(filter.allows(a.pkg));
            sw.setContentDescription(a.label);
            sw.setOnCheckedChangeListener((button, allowed) -> {
                NotificationFilterStore.setAllowed(app, a.pkg, allowed);
                refresh();
            });
            row.setOnClickListener(v -> sw.toggle());
            return row;
        }

        private LinearLayout newRow() {
            LinearLayout row = new LinearLayout(app);
            row.setGravity(Gravity.CENTER_VERTICAL);
            row.setPadding(0, app.dp(8), 0, app.dp(8));
            ImageView icon = new ImageView(app);
            icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
            row.addView(icon, new LinearLayout.LayoutParams(app.dp(40), app.dp(40)));
            LinearLayout names = app.column();
            TextView label = app.text("", 16, app.foreground, true);
            TextView detail = app.text("", 12, app.muted, false);
            label.setMaxLines(1);
            detail.setMaxLines(1);
            label.setEllipsize(android.text.TextUtils.TruncateAt.END);
            detail.setEllipsize(android.text.TextUtils.TruncateAt.END);
            names.addView(label);
            names.addView(detail);
            LinearLayout.LayoutParams middle = new LinearLayout.LayoutParams(0, -2, 1);
            middle.setMarginStart(app.dp(12));
            middle.setMarginEnd(app.dp(8));
            row.addView(names, middle);
            row.addView(new Switch(app));
            return row;
        }
    }
}
