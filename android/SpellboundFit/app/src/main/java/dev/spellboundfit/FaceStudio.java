package dev.spellboundfit;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.graphics.Color;
import android.net.Uri;
import android.text.InputFilter;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.SeekBar;
import android.widget.TextView;
import dev.spellboundfit.service.CompanionForegroundService;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Deque;
import java.util.List;
import java.util.Locale;
import java.util.function.IntConsumer;
import java.util.function.Consumer;
import org.json.JSONException;

final class FaceStudio implements FaceCanvas.Gestures {
    private static final int IMPORT = 1201;
    private static final int EXPORT = 1202;
    private static final int MAX_HISTORY = 40;
    private static final String SAVED = "saved/";
    private final MainActivity app;
    private final SharedPreferences store;
    private final Deque<String> undo = new ArrayDeque<>();
    private final Deque<String> redo = new ArrayDeque<>();
    final LinearLayout panel;
    private final FaceCanvas canvas;
    private final LinearLayout inspector;
    private final TextView name;
    private final TextView connection;
    private final Button install;
    private final Button undoButton;
    private final Button redoButton;
    private final Button modeButton;
    private FaceDesign face;
    private int selected;
    private int tool;
    private boolean sending;
    private String before;
    private byte[] pendingExport;

    FaceStudio(MainActivity app, byte[] restoredExport) {
        this.app = app;
        pendingExport = restoredExport;
        store = app.getSharedPreferences("face_studio", Context.MODE_PRIVATE);
        face = open(store.getString("draft", ""));
        if (face == null) face = FaceDesign.template(0);
        selected = Math.min(1, face.layers.size() - 1);

        panel = app.column();
        LinearLayout workbench = app.card(app.surface, 24);
        LinearLayout header = row();
        LinearLayout identity = app.column();
        name = app.text(face.name, 24, app.foreground, true);
        identity.addView(name);
        TextView tag = app.text(app.getString(R.string.st_preview_tag), 10, app.muted, true);
        tag.setLetterSpacing(.10f);
        app.add(identity, tag, 3);
        header.addView(identity, new LinearLayout.LayoutParams(0, -2, 1));
        Button templates = action(app.getString(R.string.st_templates), this::templates);
        header.addView(templates);
        workbench.addView(header);
        canvas = new FaceCanvas(app, this);
        canvas.design = face;
        canvas.selected = selected;
        canvas.smaller = store.getBoolean("size41", false);
        canvas.snap = store.getBoolean("snap", true);
        int available = app.getResources().getConfiguration().screenWidthDp;
        workbench.addView(canvas, new LinearLayout.LayoutParams(-1, app.dp(Math.max(200, Math.min(330, available - 67)))));
        LinearLayout toolbar = row();
        undoButton = action(app.getString(R.string.st_undo), () -> history(undo, redo));
        redoButton = action(app.getString(R.string.st_redo), () -> history(redo, undo));
        modeButton = action(app.getString(R.string.preview), () -> {
            canvas.editing = !canvas.editing;
            modeButtonLabel();
            canvas.invalidate();
        });
        weighted(toolbar, undoButton);
        weighted(toolbar, redoButton);
        weighted(toolbar, modeButton);
        workbench.addView(toolbar);
        panel.addView(workbench);

        LinearLayout tools = row();
        String[] toolsNames = {app.getString(R.string.st_layers), app.getString(R.string.st_canvas), app.getString(R.string.st_files)};
        for (int i = 0; i < toolsNames.length; i++) {
            final int index = i;
            Button button = action(toolsNames[i], () -> {
                tool = index;
                styleTools(tools);
                buildInspector();
            });
            weighted(tools, button);
        }
        styleTools(tools);
        app.add(panel, tools, 8);
        inspector = app.card(app.surface, 22);
        app.add(panel, inspector, 8);
        LinearLayout destination = app.card(app.surface, 22);
        connection = app.text("", 14, app.muted, false);
        connection.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        destination.addView(connection);
        install = app.primary(app.getString(R.string.st_activate), this::confirmInstall);
        app.add(destination, install, 10);
        app.add(panel, destination, 14);
        buildInspector();
        refreshControls();
        updateLink();
    }

    private void styleTools(LinearLayout tools) {
        for (int i = 0; i < tools.getChildCount(); i++) {
            Button button = (Button) tools.getChildAt(i);
            button.setSelected(i == tool);
            app.styleButton(button, i == tool ? app.tint : app.surface,
                    i == tool ? app.accent : app.foreground);
        }
    }

    private void modeButtonLabel() {
        modeButton.setText(canvas.editing ? app.getString(R.string.preview) : app.getString(R.string.st_edit));
    }

    private void buildInspector() {
        inspector.removeAllViews();
        switch (tool) {
            case 1 -> buildCanvasTools();
            case 2 -> buildFiles();
            default -> buildLayers();
        }
    }

    private void buildLayers() {
        LinearLayout header = row();
        Button layers = action(app.getString(R.string.st_layers_n, face.layers.size()), this::chooseLayer);
        weighted(header, layers);
        Button add = app.primary(app.getString(R.string.st_add), this::addLayer);
        add.setEnabled(face.layers.size() < FaceDesign.MAX_LAYERS);
        weighted(header, add);
        inspector.addView(header);

        FaceDesign.Layer item = face.layers.get(selected);
        app.add(inspector, app.text(label(item), 20, app.foreground, true), 14);
        if ("label".equals(item.kind)) {
            app.add(inspector, action(app.getString(R.string.st_text_is, item.text), () ->
                    editText(app.getString(R.string.st_text), item.text, 24, value -> change(() -> item.text = value))), 5);
        }
        LinearLayout paint = row();
        weighted(paint, action(app.getString(R.string.st_color), () -> colorPicker(app.getString(R.string.st_color_title), item.color,
                color -> change(() -> item.color = color))));
        weighted(paint, action(switch (item.style) {
            case "glow" -> app.getString(R.string.st_style_glow);
            case "shadow" -> app.getString(R.string.st_style_shadow);
            default -> app.getString(R.string.st_style);
        }, () -> choose(app.getString(R.string.st_style_title), new String[]{app.getString(R.string.st_style_clean), app.getString(R.string.st_style_glow), app.getString(R.string.st_style_shadow)},
                i -> change(() -> item.style = FaceDesign.STYLES[i]))));
        app.add(inspector, paint, 6);
        slider(app.getString(R.string.st_size), item.size, 25, 900, value -> item.size = value);
        slider(app.getString(R.string.st_rotation), item.angle, -180, 180, value -> item.angle = value);
        app.add(inspector, action(app.getString(R.string.st_position), () -> placement(item)), 3);

        LinearLayout order = row();
        Button lower = action(app.getString(R.string.st_lower), () -> moveLayer(-1));
        lower.setEnabled(selected > 0);
        weighted(order, lower);
        Button raise = action(app.getString(R.string.st_raise), () -> moveLayer(1));
        raise.setEnabled(selected < face.layers.size() - 1);
        weighted(order, raise);
        app.add(inspector, order, 5);
        LinearLayout changes = row();
        Button duplicate = action(app.getString(R.string.st_duplicate), () -> change(() -> {
            FaceDesign.Layer copy = item.copy();
            copy.x = Math.min(1000, copy.x + 25);
            copy.y = Math.min(1000, copy.y + 25);
            face.layers.add(++selected, copy);
        }));
        duplicate.setEnabled(face.layers.size() < FaceDesign.MAX_LAYERS);
        weighted(changes, duplicate);
        Button delete = action(app.getString(R.string.delete), () -> change(() -> {
            face.layers.remove(selected);
            selected = Math.min(selected, face.layers.size() - 1);
        }));
        delete.setEnabled(face.layers.size() > 1);
        weighted(changes, delete);
        app.add(inspector, changes, 4);
    }

    private void buildCanvasTools() {
        inspector.addView(app.text(app.getString(R.string.st_look), 19, app.foreground, true));
        LinearLayout colors = row();
        weighted(colors, action(app.getString(R.string.st_background), () -> colorPicker(app.getString(R.string.st_background), face.background,
                color -> change(() -> face.background = color))));
        weighted(colors, action(app.getString(R.string.st_accent), () -> colorPicker(app.getString(R.string.st_accent), face.accent,
                color -> change(() -> face.accent = color))));
        app.add(inspector, colors, 9);
        app.add(inspector, action(app.getString(R.string.st_effect_is, effectName()), () -> choose(app.getString(R.string.st_effect_title),
                new String[]{app.getString(R.string.st_fx_solid), app.getString(R.string.st_fx_halo), app.getString(R.string.st_fx_grid), app.getString(R.string.st_fx_orbit)},
                i -> change(() -> face.effect = FaceDesign.EFFECTS[i]))), 6);
        app.add(inspector, action(app.getString(R.string.st_size_switch, canvas.smaller ? 41 : 45, canvas.smaller ? 45 : 41), () -> {
            canvas.smaller = !canvas.smaller;
            store.edit().putBoolean("size41", canvas.smaller).apply();
            canvas.invalidate();
            buildInspector();
        }), 6);
        app.add(inspector, action(canvas.snap ? app.getString(R.string.st_snap_on) : app.getString(R.string.st_snap_off), () -> {
            canvas.snap = !canvas.snap;
            store.edit().putBoolean("snap", canvas.snap).apply();
            buildInspector();
        }), 6);
    }

    /** The kinds of layer in the order of {@link FaceDesign#KINDS}. */
    private String[] labels() {
        return new String[]{app.getString(R.string.w_time), app.getString(R.string.w_analog), app.getString(R.string.w_date), app.getString(R.string.w_battery), app.getString(R.string.steps), app.getString(R.string.heartbeat), app.getString(R.string.page_notifications),
                app.getString(R.string.w_label), app.getString(R.string.w_circle), app.getString(R.string.w_ring), app.getString(R.string.w_diamond), app.getString(R.string.w_line), app.getString(R.string.w_pill)};
    }

    private String label(FaceDesign.Layer layer) {
        int index = java.util.Arrays.asList(FaceDesign.KINDS).indexOf(layer.kind);
        return index < 0 ? layer.kind : labels()[index];
    }

    private String effectName() {
        return switch (face.effect) {
            case "halo" -> app.getString(R.string.st_fx_halo);
            case "grid" -> app.getString(R.string.st_fx_grid);
            case "orbit" -> app.getString(R.string.st_fx_orbit);
            default -> app.getString(R.string.st_fx_solid);
        };
    }

    private void buildFiles() {
        inspector.addView(app.text(app.getString(R.string.st_library), 19, app.foreground, true));
        app.add(inspector, app.text(app.getString(R.string.st_library_text), 14, app.muted, false), 4);
        app.add(inspector, action(app.getString(R.string.st_rename), () -> editText(app.getString(R.string.st_name), face.name, 40,
                value -> change(() -> face.name = value))), 10);
        app.add(inspector, action(app.getString(R.string.st_save_copy), this::saveCopy), 5);
        app.add(inspector, action(app.getString(R.string.st_open_saved), this::openLibrary), 5);
        LinearLayout files = row();
        weighted(files, action(app.getString(R.string.st_import), this::importFace));
        weighted(files, action(app.getString(R.string.st_export), this::exportFace));
        app.add(inspector, files, 5);
    }

    private void templates() {
        choose(app.getString(R.string.st_from_template), FaceDesign.TEMPLATES, index -> change(() -> {
            face = FaceDesign.template(index);
            selected = Math.min(1, face.layers.size() - 1);
        }));
    }

    private void chooseLayer() {
        String[] labels = new String[face.layers.size()];
        for (int i = 0; i < labels.length; i++) {
            FaceDesign.Layer layer = face.layers.get(i);
            labels[i] = (i == selected ? "✓  " : "") + label(layer)
                    + (layer.text.isEmpty() ? "" : " · " + layer.text);
        }
        choose(app.getString(R.string.st_layers_title), labels, this::select);
    }

    private void addLayer() {
        choose(app.getString(R.string.st_add_title), labels(), index -> change(() -> {
            face.layers.add(FaceDesign.newLayer(FaceDesign.KINDS[index], face.accent));
            selected = face.layers.size() - 1;
        }));
    }

    private void moveLayer(int direction) {
        int position = selected + direction;
        if (position < 0 || position >= face.layers.size()) return;
        change(() -> {
            Collections.swap(face.layers, selected, position);
            selected = position;
        });
    }

    private void placement(FaceDesign.Layer layer) {
        LinearLayout controls = app.column();
        controls.setPadding(app.dp(22), app.dp(9), app.dp(22), 0);
        SeekBar horizontal = configSlider(controls, app.getString(R.string.st_horizontal), layer.x, 0, 1000, value -> { });
        SeekBar vertical = configSlider(controls, app.getString(R.string.st_vertical), layer.y, 0, 1000, value -> { });
        Button center = action(app.getString(R.string.st_center), () -> {
            horizontal.setProgress(500);
            vertical.setProgress(500);
        });
        controls.addView(center);
        new AlertDialog.Builder(app).setTitle(app.getString(R.string.st_position_title)).setView(controls)
                .setNegativeButton(app.getString(R.string.cancel), null).setPositiveButton(app.getString(R.string.apply), (dialog, which) -> change(() -> {
                    layer.x = horizontal.getProgress();
                    layer.y = vertical.getProgress();
                })).show();
    }

    private void slider(String label, int value, int min, int max, IntConsumer changed) {
        SeekBar bar = configSlider(inspector, label, value, min, max, next -> { });
        bar.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
            private boolean dragging;

            @Override
            public void onStartTrackingTouch(SeekBar slider) {
                dragging = true;
                slider.removeCallbacks(endSlider);
                beginMove();
            }
            @Override
            public void onStopTrackingTouch(SeekBar slider) {
                dragging = false;
                finishChange(false);
            }
            @Override
            public void onProgressChanged(SeekBar slider, int progress, boolean fromUser) {
                String description = label + " · " + (progress + min);
                ((TextView) inspector.getChildAt(inspector.indexOfChild(slider) - 1)).setText(description);
                if (fromUser) {
                    if (before == null) beginMove();
                    changed.accept(progress + min);
                    canvas.invalidate();
                    if (!dragging) {
                        slider.removeCallbacks(endSlider);
                        slider.postDelayed(endSlider, 180);
                    }
                }
            }
        });
    }

    private final Runnable endSlider = () -> finishChange(false);

    private SeekBar configSlider(LinearLayout root, String label, int value, int min, int max, IntConsumer listener) {
        TextView title = app.text(label + " · " + value, 13, app.muted, true);
        app.add(root, title, 8);
        SeekBar slider = new SeekBar(app);
        slider.setContentDescription(label);
        slider.setMax(max - min);
        slider.setProgress(value - min);
        slider.setMinHeight(app.dp(36));
        slider.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
            @Override
            public void onStartTrackingTouch(SeekBar seek) { }
            @Override
            public void onStopTrackingTouch(SeekBar seek) { }
            @Override
            public void onProgressChanged(SeekBar seek, int progress, boolean fromUser) {
                title.setText(label + " · " + (progress + min));
                listener.accept(progress + min);
            }
        });
        root.addView(slider, new LinearLayout.LayoutParams(-1, app.dp(39)));
        return slider;
    }

    private void colorPicker(String title, int initial, IntConsumer callback) {
        LinearLayout controls = app.column();
        controls.setPadding(app.dp(22), app.dp(8), app.dp(22), app.dp(4));
        TextView sample = app.text("", 16, Color.WHITE, true);
        sample.setGravity(Gravity.CENTER);
        controls.addView(sample, new LinearLayout.LayoutParams(-1, app.dp(46)));
        int[] rgb = {initial >> 16 & 255, initial >> 8 & 255, initial & 255};
        Runnable refresh = () -> {
            int color = Color.rgb(rgb[0], rgb[1], rgb[2]);
            sample.setBackground(app.shape(color, 10));
            sample.setTextColor(rgb[0] * 299 + rgb[1] * 587 + rgb[2] * 114 > 137000 ? Color.BLACK : Color.WHITE);
            sample.setText(String.format(Locale.ROOT, "#%06X", color & 0xFFFFFF));
        };
        SeekBar red = configSlider(controls, app.getString(R.string.red), rgb[0], 0, 255, v -> { rgb[0] = v; refresh.run(); });
        SeekBar green = configSlider(controls, app.getString(R.string.green), rgb[1], 0, 255, v -> { rgb[1] = v; refresh.run(); });
        SeekBar blue = configSlider(controls, app.getString(R.string.blue), rgb[2], 0, 255, v -> { rgb[2] = v; refresh.run(); });
        LinearLayout swatches = row();
        int[] starters = {0xFF6238, 0xFFB33B, 0x8FF0AC, 0x76E4E6, 0xF2F2F2, 0};
        String[] names = {app.getString(R.string.sw_orange), app.getString(R.string.color_1), app.getString(R.string.sw_mint), app.getString(R.string.sw_cyan), app.getString(R.string.sw_white), app.getString(R.string.sw_black)};
        for (int i = 0; i < starters.length; i++) {
            int color = starters[i];
            Button swatch = app.button("", color | 0xFF000000, app.foreground);
            swatch.setContentDescription(names[i]);
            swatch.setOnClickListener(v -> {
                red.setProgress(color >> 16 & 255);
                green.setProgress(color >> 8 & 255);
                blue.setProgress(color & 255);
            });
            weighted(swatches, swatch);
        }
        refresh.run();
        app.add(controls, swatches, 8);
        new AlertDialog.Builder(app).setTitle(title).setView(controls).setNegativeButton(app.getString(R.string.cancel), null)
                .setPositiveButton(app.getString(R.string.apply), (dialog, which) -> callback.accept(
                        Color.rgb(rgb[0], rgb[1], rgb[2]) & 0xFFFFFF)).show();
    }

    private void editText(String title, String value, int max, Consumer<String> callback) {
        EditText field = app.field(title, android.text.InputType.TYPE_CLASS_TEXT);
        field.setText(value);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(max)});
        LinearLayout layout = app.column();
        layout.setPadding(app.dp(21), app.dp(4), app.dp(21), 0);
        layout.addView(field);
        AlertDialog dialog = new AlertDialog.Builder(app).setTitle(title).setView(layout)
                .setNegativeButton(app.getString(R.string.cancel), null).setPositiveButton(app.getString(R.string.save), null).create();
        dialog.setOnShowListener(v -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(button -> {
            String result = field.getText().toString().trim();
            if (result.isEmpty() || !FaceDesign.isText(result, max)) {
                field.setError(app.getString(R.string.st_ascii));
                return;
            }
            callback.accept(result);
            dialog.dismiss();
        }));
        dialog.show();
    }

    private void saveCopy() {
        String key = SAVED + face.name;
        if (store.contains(key)) {
            new AlertDialog.Builder(app).setTitle(app.getString(R.string.st_replace_title, face.name))
                    .setNegativeButton(app.getString(R.string.cancel), null).setPositiveButton(app.getString(R.string.st_replace), (d, w) -> writeCopy(key)).show();
        } else if (library().size() == 24) {
            app.message(app.getString(R.string.st_library_full));
        } else {
            writeCopy(key);
        }
    }

    private void writeCopy(String key) {
        store.edit().putString(key, face.json()).apply();
        app.message(app.getString(R.string.st_saved));
    }

    private List<String> library() {
        List<String> names = new ArrayList<>();
        for (String key : store.getAll().keySet()) if (key.startsWith(SAVED)) names.add(key.substring(SAVED.length()));
        Collections.sort(names, String.CASE_INSENSITIVE_ORDER);
        return names;
    }

    private void openLibrary() {
        List<String> names = library();
        if (names.isEmpty()) {
            app.message(app.getString(R.string.st_library_empty));
            return;
        }
        choose(app.getString(R.string.st_library), names.toArray(new String[0]), index -> {
            String label = names.get(index);
            String key = SAVED + label;
            new AlertDialog.Builder(app).setTitle(label)
                    .setNegativeButton(app.getString(R.string.cancel), null)
                    .setNeutralButton(app.getString(R.string.delete), (dialog, which) -> new AlertDialog.Builder(app)
                            .setTitle(app.getString(R.string.st_delete_title, label)).setNegativeButton(app.getString(R.string.cancel), null)
                            .setPositiveButton(app.getString(R.string.delete), (confirm, action) -> store.edit().remove(key).apply()).show())
                    .setPositiveButton(app.getString(R.string.open), (dialog, which) -> useDesign(open(store.getString(key, "")))).show();
        });
    }

    private void importFace() {
        Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*").addCategory(Intent.CATEGORY_OPENABLE);
        openDocument(intent, IMPORT);
    }

    private void exportFace() {
        pendingExport = face.encode();
        Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT).setType("application/octet-stream")
                .addCategory(Intent.CATEGORY_OPENABLE)
                .putExtra(Intent.EXTRA_TITLE, face.name.replaceAll("[^A-Za-z0-9._ -]", "_") + ".spellface");
        openDocument(intent, EXPORT);
    }

    private void openDocument(Intent intent, int code) {
        try {
            app.startActivityForResult(intent, code);
        } catch (android.content.ActivityNotFoundException error) {
            app.message(app.getString(R.string.st_no_picker));
        }
    }

    byte[] pendingExport() { return pendingExport; }

    static boolean handlesRequest(int code) { return code == IMPORT || code == EXPORT; }

    void onActivityResult(int requestCode, int resultCode, Intent data) {
        byte[] export = pendingExport;
        if (requestCode == EXPORT) pendingExport = null;
        if (resultCode != Activity.RESULT_OK || data == null || data.getData() == null) return;
        Uri uri = data.getData();
        if (requestCode == IMPORT) {
            new Thread(() -> readFace(uri), "spellface-import").start();
        } else if (requestCode == EXPORT && export != null) {
            new Thread(() -> writeFace(uri, export), "spellface-export").start();
        }
    }

    private void readFace(Uri uri) {
        try (InputStream input = app.getContentResolver().openInputStream(uri)) {
            if (input == null) throw new java.io.IOException();
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            byte[] buffer = new byte[1024];
            int n;
            while ((n = input.read(buffer)) != -1) {
                if (bytes.size() + n > FaceDesign.MAX_BYTES) throw new java.io.IOException();
                bytes.write(buffer, 0, n);
            }
            FaceDesign design = FaceDesign.parse(bytes.toString(StandardCharsets.UTF_8.name()));
            app.runOnUiThread(() -> {
                if (app.isDestroyed()) return;
                useDesign(design);
                app.message(app.getString(R.string.st_imported));
            });
        } catch (Exception error) {
            fileMessage(app.getString(R.string.st_import_bad));
        }
    }

    private void writeFace(Uri uri, byte[] export) {
        try (OutputStream output = app.getContentResolver().openOutputStream(uri, "wt")) {
            if (output == null) throw new java.io.IOException();
            output.write(export);
        } catch (Exception error) {
            fileMessage(app.getString(R.string.st_export_failed));
            return;
        }
        fileMessage(app.getString(R.string.st_exported));
    }

    private void fileMessage(String text) {
        app.runOnUiThread(() -> {
            if (!app.isDestroyed()) app.message(text);
        });
    }

    private void confirmInstall() {
        byte[] packageBytes = face.encode();
        new AlertDialog.Builder(app).setTitle(app.getString(R.string.st_activate_title, face.name))
                .setMessage(app.getString(R.string.st_activate_text))
                .setNegativeButton(app.getString(R.string.cancel), null).setPositiveButton(app.getString(R.string.st_activate_yes), (dialog, which) -> {
                    sending = true;
                    updateLink();
                    CompanionForegroundService.installFace(packageBytes, error -> {
                        sending = false;
                        if (app.isDestroyed()) return;
                        updateLink();
                        app.message(app.getString(error == 0 ? R.string.st_activated : error));
                    });
                }).show();
    }

    void updateLink() {
        boolean ready = CompanionForegroundService.canInstallFace();
        install.setEnabled(ready && !sending);
        connection.setText(sending ? app.getString(R.string.st_sending)
                : ready ? app.getString(R.string.st_ready)
                : CompanionForegroundService.currentState() == dev.spellboundfit.ble.BleWatchClient.State.READY
                        ? app.getString(R.string.st_old_watch)
                        : app.getString(R.string.st_connect));
    }

    private void choose(String title, String[] items, IntConsumer selectedItem) {
        new AlertDialog.Builder(app).setTitle(title).setItems(items, (dialog, which) -> selectedItem.accept(which)).show();
    }

    private LinearLayout row() {
        LinearLayout layout = new LinearLayout(app);
        layout.setGravity(Gravity.CENTER_VERTICAL);
        return layout;
    }

    private Button action(String title, Runnable action) {
        Button button = app.button(title, app.tint, app.foreground);
        button.setOnClickListener(v -> action.run());
        return button;
    }

    private void weighted(LinearLayout row, View view) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, -2, 1);
        if (row.getChildCount() != 0) params.setMarginStart(app.dp(5));
        row.addView(view, params);
    }

    private static FaceDesign open(String json) {
        try {
            return FaceDesign.parse(json);
        } catch (JSONException error) {
            return null;
        }
    }

    private void useDesign(FaceDesign replacement) {
        if (replacement == null) {
            app.message(app.getString(R.string.st_invalid));
            return;
        }
        change(() -> {
            face = replacement;
            selected = 0;
        });
    }

    private void change(Runnable mutation) {
        beginMove();
        mutation.run();
        endMove();
    }

    @Override
    public void select(int layer) {
        selected = layer;
        canvas.selected = layer;
        canvas.invalidate();
        if (tool == 0) buildInspector();
    }

    @Override
    public void beginMove() {
        if (before == null) before = face.json();
    }

    @Override
    public void endMove() { finishChange(true); }

    private void finishChange(boolean rebuild) {
        if (before != null) {
            String state = face.json();
            if (!state.equals(before)) {
                push(undo, before);
                redo.clear();
                store.edit().putString("draft", state).apply();
            }
            before = null;
        }
        refreshControls();
        if (rebuild) buildInspector();
    }

    private void history(Deque<String> from, Deque<String> to) {
        if (from.isEmpty()) return;
        FaceDesign restored = open(from.removeLast());
        if (restored == null) return;
        push(to, face.json());
        face = restored;
        selected = Math.min(selected, face.layers.size() - 1);
        store.edit().putString("draft", face.json()).apply();
        refreshControls();
        buildInspector();
    }

    private static void push(Deque<String> stack, String state) {
        if (stack.size() == MAX_HISTORY) stack.removeFirst();
        stack.addLast(state);
    }

    private void refreshControls() {
        canvas.design = face;
        canvas.selected = selected;
        canvas.invalidate();
        name.setText(face.name);
        undoButton.setEnabled(!undo.isEmpty());
        redoButton.setEnabled(!redo.isEmpty());
    }
}
