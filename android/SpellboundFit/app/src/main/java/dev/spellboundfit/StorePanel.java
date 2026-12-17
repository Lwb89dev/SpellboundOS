package dev.spellboundfit;

import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.net.Uri;
import android.text.InputType;
import android.util.Base64;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.service.CompanionForegroundService;
import dev.spellboundfit.store.AppState;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * The store of watch apps. The apps are Nostr events (NIP-82, like Zapstore) on relays the owner can
 * change; nothing is asked before this screen is open. The native code checks signatures and files with
 * the watch's own rules, and the watch checks them again: this screen only shows and passes on.
 */
final class StorePanel {
    private static final String PREFS = "spellboundfit_prefs";
    private static final String KEY_RELAYS = "store_relays";
    private static final String DEFAULT_RELAYS = "wss://relay.zapstore.dev\nwss://relay.damus.io\nwss://nos.lol";
    private static final long FRESH_MS = 10 * 60 * 1000L;

    /** One app a relay offers. */
    private static final class Offer {
        final String id, name, summary, description, author, pubkey, repository, license, version, notes, asset;
        final int bytes;

        Offer(JSONObject o) throws JSONException {
            id = o.getString("id");
            name = o.getString("name");
            summary = o.optString("summary");
            description = o.optString("description");
            author = o.getString("author");
            pubkey = o.getString("pubkey");
            repository = o.getString("repository");
            license = o.optString("license");
            version = o.getString("version");
            notes = o.optString("notes");
            asset = o.getString("asset");
            bytes = o.getInt("bytes");
        }

        boolean matches(String query) {
            return (name + " " + summary + " " + id + " " + author).toLowerCase(Locale.ROOT).contains(query);
        }
    }

    final LinearLayout panel;
    private final MainActivity app;
    private final LinearLayout list;
    private final TextView status;
    private List<Offer> offers;                    // null until the relays have answered
    private List<Protocol.AppEntry> installed;     // null while the watch has not said
    private long loadedAt;
    private boolean loading;
    private String query = "";
    private String working;                        // id of the app being installed or removed
    private String problem;                        // why the relays' list is missing

    StorePanel(MainActivity app) {
        this.app = app;
        panel = app.column();
        TextView headline = app.text("App", 37, app.foreground, true);
        headline.setLetterSpacing(-.052f);
        panel.addView(headline);
        app.add(panel, app.text("Per l’orologio · pubblicate su Nostr dai loro autori", 14, app.muted, false), 3);
        EditText search = app.field("Cerca un’app", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        search.setTextColor(app.foreground);
        search.setHintTextColor(app.muted);
        search.addTextChangedListener(new android.text.TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) {}
            @Override public void afterTextChanged(android.text.Editable s) {
                query = s.toString().trim().toLowerCase(Locale.ROOT);
                rebuild();
            }
        });
        app.add(panel, search, 12);
        status = app.text("", 13, app.accent, false);
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        app.add(panel, status, 8);
        list = app.column();
        app.add(panel, list, 4);
    }

    /** The screen was opened. */
    void show() {
        askWatch();
        if (offers == null || android.os.SystemClock.elapsedRealtime() - loadedAt > FRESH_MS) load();
        rebuild();
    }

    /** The link to the watch came up or went down while the screen is open. */
    void linkChanged() {
        if (CompanionForegroundService.canInstallApps()) {
            if (installed == null) askWatch();
        } else if (installed != null) {
            installed = null;
            rebuild();
        }
    }

    private void askWatch() {
        CompanionForegroundService.listApps(found -> {
            if (found == null && CompanionForegroundService.canInstallApps() && installed != null) return;
            installed = found;
            rebuild();
        });
    }

    private String[] relays() {
        return prefs().getString(KEY_RELAYS, DEFAULT_RELAYS).split("\n");
    }

    private SharedPreferences prefs() {
        return app.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    private static JSONObject request(String operation, String key, Object value) {
        try {
            return new JSONObject().put("operation", operation).put(key, value);
        } catch (JSONException impossible) {
            throw new IllegalArgumentException(impossible);
        }
    }

    private void load() {
        if (loading) return;
        loading = true;
        problem = null;
        JSONObject question = request("store_list", "relays", new JSONArray(Arrays.asList(relays())));
        new Thread(() -> {
            JSONObject reply = app.nostr().ask(question);
            List<Offer> found = null;
            int silent = 0;
            try {
                if (reply != null && reply.has("store")) {
                    JSONObject store = reply.getJSONObject("store");
                    JSONArray apps = store.getJSONArray("apps");
                    JSONArray failed = store.optJSONArray("failed");
                    silent = failed == null ? 0 : failed.length();
                    found = new ArrayList<>();
                    for (int i = 0; i < apps.length(); i++) found.add(new Offer(apps.getJSONObject(i)));
                }
            } catch (JSONException broken) {
                found = null;
            }
            List<Offer> result = found;
            int missing = silent;
            app.runOnUiThread(() -> {
                loading = false;
                if (result != null) {
                    offers = result;
                    loadedAt = android.os.SystemClock.elapsedRealtime();
                    problem = missing == 0 ? null : missing == 1 ? "Un relay non ha risposto: l’elenco può essere incompleto."
                            : missing + " relay non hanno risposto: l’elenco può essere incompleto.";
                } else {
                    problem = "Nessun relay ha risposto. Controlla la connessione.";
                }
                rebuild();
            });
        }, "watch-store").start();
    }

    private Protocol.AppEntry onWatch(String id) {
        if (installed == null) return null;
        for (Protocol.AppEntry entry : installed) if (entry.id.equals(id)) return entry;
        return null;
    }

    private AppState stateOf(Offer offer) {
        Protocol.AppEntry entry = onWatch(offer.id);
        return AppState.of(entry == null ? null : entry.version, entry == null ? null : entry.author,
                offer.version, offer.pubkey);
    }

    /** The store's listing of an app on the watch, from the same author. */
    private Offer offerFor(Protocol.AppEntry entry) {
        if (offers != null) {
            for (Offer o : offers) if (o.id.equals(entry.id) && o.pubkey.equalsIgnoreCase(entry.author)) return o;
        }
        return null;
    }

    private void say(String text) {
        status.setText(text);
        status.setVisibility(text.isEmpty() ? View.GONE : View.VISIBLE);
    }

    private void rebuild() {
        if (app.isDestroyed()) return;
        if (working == null) say(loading ? "Chiedo ai relay…" : problem == null ? "" : problem);
        list.removeAllViews();

        section("Sull’orologio");
        if (installed == null) {
            note(CompanionForegroundService.canInstallApps()
                    ? "L’orologio non dice quali app ha: serve una versione più nuova di SpellboundOS."
                    : "Connetti l’orologio per installare app e vedere quelle che ha già.");
        } else if (installed.isEmpty()) {
            note("Ancora nessuna app installata.");
        } else {
            for (Protocol.AppEntry entry : installed) {
                Offer offer = offerFor(entry);
                String name = !entry.name.isEmpty() ? entry.name : offer != null ? offer.name : entry.id;
                boolean update = offer != null && stateOf(offer) == AppState.UPDATE;
                app.add(list, row(name, update ? "Aggiornamento: " + entry.version + " → " + offer.version
                        : "Versione " + entry.version, update, () -> {
                            if (offer != null) details(offer);
                            else askRemove(entry.id, name);
                        }), 8);
            }
        }

        section("Da scoprire");
        int shown = 0;
        if (offers != null) {
            for (Offer offer : offers) {
                if (!query.isEmpty() && !offer.matches(query)) continue;
                shown++;
                AppState state = stateOf(offer);
                app.add(list, row(offer.name, offer.summary.isEmpty() ? offer.id : offer.summary,
                        state == AppState.UPDATE, () -> details(offer)), 8);
            }
        }
        if (shown == 0) {
            note(offers == null ? (loading ? "Un momento…" : "Elenco non disponibile.")
                    : query.isEmpty() ? "Nessuno ha ancora pubblicato app per SpellboundOS su questi relay."
                    : "Nessuna app con questo nome.");
        }

        LinearLayout foot = new LinearLayout(app);
        Button again = app.button("Aggiorna elenco", app.surface, app.accent);
        again.setEnabled(!loading);
        again.setOnClickListener(v -> {
            load();
            askWatch();
            rebuild();
        });
        Button edit = app.button("Relay", app.surface, app.accent);
        edit.setOnClickListener(v -> editRelays());
        foot.addView(again, new LinearLayout.LayoutParams(0, -2, 1));
        LinearLayout.LayoutParams second = new LinearLayout.LayoutParams(0, -2, 1);
        second.setMarginStart(app.dp(8));
        foot.addView(edit, second);
        app.add(list, foot, 22);
    }

    private void section(String title) {
        app.add(list, app.text(title, 19, app.foreground, true), 20);
    }

    private void note(String text) {
        app.add(list, app.text(text, 14, app.muted, false), 8);
    }

    private LinearLayout row(String name, String detail, boolean marked, Runnable open) {
        LinearLayout row = new LinearLayout(app);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(app.dp(13), app.dp(11), app.dp(13), app.dp(11));
        row.setBackground(app.ripple(app.surface, 17));
        // Only a letter: loading an icon would tell its server who is looking.
        TextView tile = app.text(name.substring(0, name.offsetByCodePoints(0, 1)).toUpperCase(Locale.ROOT), 18, app.accent, true);
        tile.setGravity(Gravity.CENTER);
        tile.setBackground(app.shape(app.tint, 10));
        tile.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        row.addView(tile, new LinearLayout.LayoutParams(app.dp(39), app.dp(39)));
        LinearLayout texts = app.column();
        texts.addView(app.text(name, 16, app.foreground, true));
        TextView line = app.text(detail, 12, marked ? app.accent : app.muted, marked);
        line.setMaxLines(2);
        app.add(texts, line, 2);
        LinearLayout.LayoutParams fill = new LinearLayout.LayoutParams(0, -2, 1);
        fill.setMarginStart(app.dp(11));
        row.addView(texts, fill);
        row.setFocusable(true);
        row.setOnClickListener(v -> open.run());
        return row;
    }

    private static String shortKey(String npub) {
        return npub.length() < 24 ? npub : npub.substring(0, 12) + "…" + npub.substring(npub.length() - 6);
    }

    private void details(Offer offer) {
        AppState state = stateOf(offer);
        StringBuilder text = new StringBuilder();
        if (!offer.description.isEmpty()) text.append(offer.description).append("\n\n");
        if (!offer.notes.isEmpty()) text.append("Novità della ").append(offer.version).append(": ")
                .append(offer.notes).append("\n\n");
        text.append("Versione ").append(offer.version).append(" · ").append((offer.bytes + 1023) / 1024).append(" KB");
        if (!offer.license.isEmpty()) text.append(" · ").append(offer.license);
        text.append("\nAutore: ").append(shortKey(offer.author)).append("\n").append(offer.id);
        if (state == AppState.OTHER_AUTHOR) {
            text.append("\n\nSull’orologio c’è un’app con lo stesso nome tecnico ma di un altro autore. "
                    + "Per installare questa devi prima rimuovere quella.");
        } else if (state == AppState.NEWER_ON_WATCH) {
            text.append("\n\nSull’orologio c’è già una versione più nuova.");
        }
        AlertDialog.Builder dialog = new AlertDialog.Builder(app).setTitle(offer.name).setMessage(text)
                .setNeutralButton("Codice sorgente", (d, which) -> browse(offer.repository));
        if (state == AppState.MISSING || state == AppState.UPDATE) {
            dialog.setNegativeButton("Chiudi", null)
                    .setPositiveButton(state == AppState.UPDATE ? "Aggiorna" : "Installa", (d, which) -> fetch(offer));
        } else {
            dialog.setPositiveButton("Chiudi", null)
                    .setNegativeButton("Rimuovi", (d, which) -> askRemove(offer.id, offer.name));
        }
        dialog.show();
    }

    private void browse(String address) {
        try {
            app.startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(address)));
        } catch (ActivityNotFoundException none) {
            app.message("Nessun browser disponibile.");
        }
    }

    private boolean begin(String id, String text) {
        if (working != null) {
            app.message("Aspetta che finisca l’operazione in corso.");
            return false;
        }
        if (!CompanionForegroundService.canInstallApps()) {
            app.message("Connetti prima l’orologio.");
            return false;
        }
        working = id;
        say(text);
        return true;
    }

    private void end(String text) {
        working = null;
        rebuild();
        app.message(text);
        askWatch();
    }

    /** Downloads and checks the file; only then are its permissions known for certain. */
    private void fetch(Offer offer) {
        if (!begin(offer.id, "Scarico " + offer.name + "…")) return;
        new Thread(() -> {
            JSONObject reply = app.nostr().ask(request("store_fetch", "event", offer.asset));
            app.runOnUiThread(() -> {
                if (app.isDestroyed()) return;
                JSONObject file = reply == null ? null : reply.optJSONObject("store");
                if (file == null) {
                    boolean refused = reply != null && "file_refused".equals(reply.optString("error"));
                    end(refused ? "Il file non corrisponde a quello firmato dall’autore: non installato."
                            : "File non scaricato. Riprova più tardi.");
                    return;
                }
                confirm(offer, file);
            });
        }, "watch-store-file").start();
    }

    private void confirm(Offer offer, JSONObject file) {
        StringBuilder text = new StringBuilder();
        JSONArray permissions = file.optJSONArray("permissions");
        if (permissions == null || permissions.length() == 0) {
            text.append("Non chiede permessi.");
        } else {
            text.append("Potrà:");
            for (int i = 0; i < permissions.length(); i++) text.append("\n• ").append(permission(permissions.optString(i)));
        }
        text.append("\n\nFirmata da ").append(shortKey(offer.author))
                .append(". La firma dice chi l’ha pubblicata, non che l’app faccia quello che promette: "
                        + "installa solo da autori di cui ti fidi.");
        byte[] bundle = Base64.decode(file.optString("bundle"), Base64.NO_WRAP);
        new AlertDialog.Builder(app).setTitle("Installare " + offer.name + "?").setMessage(text)
                .setNegativeButton("Annulla", (d, which) -> cancelled())
                .setOnCancelListener(d -> cancelled())
                .setPositiveButton("Installa", (d, which) -> send(offer, bundle)).show();
    }

    private void cancelled() {
        working = null;
        rebuild();
    }

    private void send(Offer offer, byte[] bundle) {
        say("Invio " + offer.name + " all’orologio…");
        CompanionForegroundService.installApp(bundle,
                percent -> say("Invio " + offer.name + " all’orologio: " + percent + "%"),
                error -> end(error == null ? offer.name + " è sull’orologio" : error));
    }

    private static String permission(String name) {
        return switch (name) {
            case "vibrate" -> "far vibrare l’orologio";
            case "stay_lit" -> "tenere acceso lo schermo";
            case "steps" -> "leggere i passi di oggi";
            case "heart_rate" -> "leggere l’ultimo battito";
            default -> name;
        };
    }

    private void askRemove(String id, String name) {
        new AlertDialog.Builder(app).setTitle("Rimuovere " + name + "?")
                .setMessage("L’app e i dati che ha salvato vengono cancellati dall’orologio.")
                .setNegativeButton("Annulla", null)
                .setPositiveButton("Rimuovi", (d, which) -> {
                    if (!begin(id, "Rimuovo " + name + "…")) return;
                    CompanionForegroundService.removeApp(id, done ->
                            end(done ? name + " rimossa dall’orologio" : "L’orologio non ha rimosso l’app."));
                }).show();
    }

    private void editRelays() {
        EditText field = new EditText(app);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE
                | InputType.TYPE_TEXT_VARIATION_URI | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        field.setMinLines(3);
        field.setText(String.join("\n", relays()));
        LinearLayout box = app.column();
        box.setPadding(app.dp(22), app.dp(6), app.dp(22), 0);
        box.addView(field);
        new AlertDialog.Builder(app).setTitle("Relay dello store")
                .setMessage("Da uno a cinque, uno per riga. Il telefono li contatta solo quando apri questa schermata.")
                .setView(box)
                .setNegativeButton("Annulla", null)
                .setNeutralButton("Predefiniti", (d, which) -> saveRelays(DEFAULT_RELAYS))
                .setPositiveButton("Salva", (d, which) -> saveRelays(field.getText().toString())).show();
    }

    private void saveRelays(String text) {
        List<String> clean = new ArrayList<>();
        for (String line : text.split("\\s+")) {
            if (line.isEmpty() || clean.contains(line)) continue;
            Uri uri = Uri.parse(line);
            if (!"wss".equals(uri.getScheme()) || uri.getHost() == null || uri.getHost().isEmpty()) {
                app.message("Indirizzo non valido: " + line);
                return;
            }
            clean.add(line);
        }
        if (clean.isEmpty() || clean.size() > 5) {
            app.message("Servono da uno a cinque relay.");
            return;
        }
        prefs().edit().putString(KEY_RELAYS, String.join("\n", clean)).apply();
        load();
        rebuild();
    }
}
