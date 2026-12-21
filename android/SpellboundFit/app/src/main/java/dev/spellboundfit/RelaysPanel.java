package dev.spellboundfit;

import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.text.InputType;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.LinearLayout;
import dev.spellboundfit.store.Sources;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** The page of the relays and catalogues: which ones there are, whether they answer, add and remove. */
final class RelaysPanel {
    private static final String KEY = "store_relays";
    private static final String KEY_CATALOG = "store_catalog_known";

    final LinearLayout panel;
    private final MainActivity app;
    private final LinearLayout list;
    private final EditText field;
    private final Set<String> answered = new HashSet<>(), silent = new HashSet<>();
    private int check; // the latest one: an older answer no longer counts

    RelaysPanel(MainActivity app) {
        this.app = app;
        panel = app.column();
        app.add(panel, app.text(app.getString(R.string.relays_intro), 14, app.muted, false), 0);
        list = app.column();
        field = app.field("wss://…", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI
                | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        field.setTextColor(app.foreground);
        field.setHintTextColor(app.muted);
        field.setContentDescription(app.getString(R.string.relay_address));
        field.setImeOptions(EditorInfo.IME_ACTION_DONE);
        field.setOnEditorActionListener((v, action, event) -> {
            if (action == EditorInfo.IME_ACTION_DONE) add(field.getText().toString());
            return true;
        });
        app.add(panel, list, 0);
    }

    private static SharedPreferences prefs(Context context) {
        return context.getSharedPreferences("spellboundfit_prefs", Context.MODE_PRIVATE);
    }

    static List<String> load(Context context) {
        SharedPreferences prefs = prefs(context);
        List<String> out = Sources.parse(prefs.getString(KEY, Sources.DEFAULTS));
        if (!prefs.getBoolean(KEY_CATALOG, false)) {
            // A list saved before there were catalogues gets the project's one, once.
            if (prefs.contains(KEY) && !out.contains(Sources.CATALOG) && out.size() < Sources.MAX) {
                out.add(0, Sources.CATALOG);
                save(context, out);
            }
            prefs.edit().putBoolean(KEY_CATALOG, true).apply();
        }
        return out.isEmpty() ? Sources.parse(Sources.DEFAULTS) : out;
    }

    private static void save(Context context, List<String> sources) {
        prefs(context).edit().putString(KEY, String.join("\n", sources)).apply();
    }

    static String summary(MainActivity app) {
        List<String> all = load(app);
        return app.getString(R.string.store_relays) + ": " + Sources.only(all, false).size() + " · "
                + app.getString(R.string.relays_catalogs) + ": " + Sources.only(all, true).size();
    }

    /** The page was opened: see who is there. */
    void show() {
        answered.clear();
        silent.clear();
        check();
        rebuild();
    }

    private void check() {
        int mine = ++check;
        List<String> asked = load(app);
        JSONObject question;
        try {
            question = new JSONObject().put("operation", "store_list").put("relays", new JSONArray(asked));
        } catch (JSONException impossible) {
            throw new IllegalArgumentException(impossible);
        }
        new Thread(() -> {
            JSONObject reply = app.nostr().ask(question);
            Set<String> failed = new HashSet<>();
            JSONObject store = reply == null ? null : reply.optJSONObject("store");
            if (store == null) failed.addAll(asked);
            else {
                JSONArray names = store.optJSONArray("failed");
                for (int i = 0; names != null && i < names.length(); i++) failed.add(Sources.normalize(names.optString(i)));
            }
            app.runOnUiThread(() -> {
                if (mine != check || app.isDestroyed()) return;
                answered.clear();
                silent.clear();
                for (String s : asked) (failed.contains(s) ? silent : answered).add(s);
                rebuild();
            });
        }, "relay-check").start();
    }

    private void rebuild() {
        list.removeAllViews();
        List<String> all = load(app);
        section(app.getString(R.string.store_relays), "relay", Sources.only(all, false));
        section(app.getString(R.string.relays_catalogs), "store", Sources.only(all, true));

        title(app.getString(R.string.relay_address));
        LinearLayout form = app.card(app.surface, 24);
        if (field.getParent() != null) ((ViewGroup) field.getParent()).removeView(field);
        form.addView(field);
        app.add(form, app.primary(app.getString(R.string.relay_add), () -> add(field.getText().toString())), 10);
        app.add(list, form, 8);

        List<String> suggested = Sources.suggested(all);
        if (suggested.isEmpty()) return;
        title(app.getString(R.string.relays_suggested));
        View[] rows = new View[suggested.size()];
        for (int i = 0; i < rows.length; i++) {
            String address = suggested.get(i);
            rows[i] = app.row(Sources.isCatalog(address) ? "store" : "relay", Sources.shown(address), "", app.muted,
                    "plus", app.accent, () -> add(address));
            rows[i].setContentDescription(app.getString(R.string.relay_add) + ": " + Sources.shown(address));
        }
        app.add(list, app.group(rows), 8);
    }

    private void title(String text) {
        app.add(list, app.text(text, 14, app.muted, true), 22);
    }

    private void section(String name, String icon, List<String> addresses) {
        if (addresses.isEmpty()) return;
        title(name);
        View[] rows = new View[addresses.size()];
        for (int i = 0; i < rows.length; i++) {
            String address = addresses.get(i);
            boolean ok = answered.contains(address), off = silent.contains(address);
            rows[i] = app.row(icon, Sources.shown(address),
                    app.getString(ok ? R.string.relay_ok : off ? R.string.relay_silent : R.string.relay_checking),
                    ok ? app.good() : off ? app.danger() : app.muted, "trash", app.muted, () -> askRemove(address));
        }
        app.add(list, app.group(rows), 8);
    }

    private void add(String typed) {
        if (typed.trim().isEmpty()) return;
        String address = Sources.normalize(typed);
        List<String> all = new ArrayList<>(load(app));
        if (address == null) app.message(app.getString(R.string.store_relay_bad, typed.trim()));
        else if (all.contains(address)) app.message(app.getString(R.string.relay_known));
        else if (all.size() >= Sources.MAX) app.message(app.getString(R.string.relay_full, Sources.MAX));
        else {
            all.add(address);
            field.setText("");
            changed(all);
        }
    }

    private void askRemove(String address) {
        List<String> all = new ArrayList<>(load(app));
        if (all.size() == 1) {
            app.message(app.getString(R.string.relay_last));
            return;
        }
        new AlertDialog.Builder(app).setTitle(app.getString(R.string.store_remove_title, Sources.shown(address)))
                .setNegativeButton(app.getString(R.string.cancel), null)
                .setPositiveButton(app.getString(R.string.remove), (d, which) -> {
                    all.remove(address);
                    changed(all);
                }).show();
    }

    private void changed(List<String> all) {
        save(app, all);
        app.sourcesChanged();
        check();
        rebuild();
    }
}
