package dev.spellboundfit;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;
import org.json.JSONTokener;

final class FaceDesign {
    static final int MAX_BYTES = 8192;
    static final int MAX_LAYERS = 24;
    static final int WHITE = 0xF2F2F2;
    static final int ORANGE = 0xFF6238;
    static final int MUTE = 0xA2A5AD;
    static final String[] KINDS = {"time", "analog", "date", "battery", "steps", "heart", "alerts",
            "label", "circle", "ring", "diamond", "line", "pill"};
    static final String[] LABELS = {"Ora digitale", "Ora analogica", "Data", "Batteria", "Passi",
            "Battito", "Notifiche", "Testo", "Cerchio", "Anello", "Rombo", "Linea", "Capsula"};
    static final String[] STYLES = {"clean", "glow", "shadow"};
    static final String[] EFFECTS = {"solid", "halo", "grid", "orbit"};
    static final String[] TEMPLATES = {"Ember", "Orbit", "Field", "Terminal", "Voltage", "Monolith"};

    String name = "Ember";
    int background = 0x080809;
    int accent = ORANGE;
    String effect = "halo";
    final List<Layer> layers = new ArrayList<>();

    static final class Layer {
        final String kind;
        int x;
        int y;
        int size;
        int angle;
        int color;
        String style = "clean";
        String text = "";

        Layer(String kind, int x, int y, int size, int color) {
            this.kind = kind;
            this.x = x;
            this.y = y;
            this.size = size;
            this.color = color;
        }

        Layer copy() {
            Layer result = new Layer(kind, x, y, size, color);
            result.angle = angle;
            result.style = style;
            result.text = text;
            return result;
        }

        String label() {
            int index = Arrays.asList(KINDS).indexOf(kind);
            return index < 0 ? kind : LABELS[index];
        }

        String value(boolean sample) {
            return switch (kind) {
                case "time" -> sample ? "10:08" : new java.text.SimpleDateFormat("HH:mm", Locale.US)
                        .format(new java.util.Date());
                case "date" -> sample ? "FRI 06 NOV" : new java.text.SimpleDateFormat("EEE dd MMM", Locale.US)
                        .format(new java.util.Date()).toUpperCase(Locale.ROOT);
                case "battery" -> sample ? "82%" : "--";
                case "steps" -> sample ? "4321 STEPS" : "--";
                case "heart" -> sample ? "68 BPM" : "--";
                case "alerts" -> sample ? "3 ALERTS" : "0 ALERTS";
                case "label" -> text.toUpperCase(Locale.ROOT);
                default -> "";
            };
        }

        boolean isShape() { return switch (kind) {
            case "analog", "circle", "ring", "diamond", "line", "pill" -> true;
            default -> false;
        }; }
    }

    static Layer newLayer(String kind, int color) {
        Layer layer = new Layer(kind, 500, 500, "analog".equals(kind) ? 560 : 350, color);
        if ("label".equals(kind)) layer.text = "SPELLBOUND";
        return layer;
    }

    static FaceDesign template(int index) {
        FaceDesign face = new FaceDesign();
        face.name = TEMPLATES[index];
        switch (index) {
            case 1 -> {
                face.effect = "orbit";
                face.accent = 0x76E4E6;
                face.add("analog", 500, 464, 560, WHITE);
                face.add("label", 500, 260, 185, face.accent).text = "ORBIT";
                face.add("date", 500, 806, 321, face.accent);
            }
            case 2 -> {
                face.effect = "solid";
                face.background = 0x121913;
                face.accent = 0xBBDC86;
                face.add("ring", 500, 500, 850, 0x374D37);
                face.add("analog", 500, 461, 610, face.accent);
                face.add("battery", 500, 779, 147, WHITE);
            }
            case 3 -> {
                face.effect = "grid";
                face.accent = 0x79F0A6;
                face.add("label", 500, 295, 308, face.accent).text = "> LOCAL";
                face.add("time", 500, 474, 635, face.accent).style = "glow";
                face.add("steps", 500, 665, 294, WHITE);
                face.add("battery", 500, 761, 130, face.accent);
            }
            case 4 -> {
                face.effect = "halo";
                face.accent = 0xFFB33B;
                face.add("diamond", 500, 485, 710, 0x482516);
                face.add("label", 500, 334, 255, face.accent).text = "VOLTAGE";
                face.add("time", 500, 485, 580, WHITE).style = "glow";
                face.add("alerts", 500, 661, 255, face.accent);
            }
            case 5 -> {
                face.effect = "solid";
                face.background = 0;
                face.accent = 0x8B8F99;
                face.add("time", 500, 490, 695, WHITE);
                face.add("line", 500, 635, 370, face.accent);
                face.add("date", 500, 714, 305, face.accent);
            }
            default -> {
                face.add("ring", 500, 500, 847, 0x49221A);
                face.add("label", 500, 296, 260, face.accent).text = "EMBER";
                face.add("time", 500, 482, 615, WHITE);
                face.add("pill", 500, 696, 260, 0x3D1D16);
                face.add("battery", 500, 696, 125, face.accent);
            }
        }
        return face;
    }

    private Layer add(String kind, int x, int y, int size, int color) {
        Layer layer = new Layer(kind, x, y, size, color);
        layers.add(layer);
        return layer;
    }

    byte[] encode() {
        return json().getBytes(StandardCharsets.UTF_8);
    }

    String json() {
        try {
            JSONArray stack = new JSONArray();
            for (Layer l : layers) {
                stack.put(new JSONObject().put("kind", l.kind).put("x", l.x).put("y", l.y)
                        .put("size", l.size).put("angle", l.angle).put("color", l.color)
                        .put("style", l.style).put("text", l.text));
            }
            return new JSONObject().put("version", 1).put("name", name).put("background", background)
                    .put("accent", accent).put("effect", effect).put("layers", stack).toString();
        } catch (JSONException error) {
            throw new IllegalStateException(error);
        }
    }

    static FaceDesign parse(String raw) throws JSONException {
        if (raw.getBytes(StandardCharsets.UTF_8).length > MAX_BYTES) throw invalid();
        // Android's parser is lenient. Bound nesting before parsing and canonicalize
        // all accepted values through json() before storing or transferring.
        int depth = 0;
        char quote = 0;
        boolean escape = false;
        for (int i = 0; i < raw.length(); i++) {
            char item = raw.charAt(i);
            if (quote != 0) {
                if (escape) escape = false;
                else if (item == '\\') escape = true;
                else if (item == quote) quote = 0;
            } else if (item == '"') {
                quote = item;
            } else if (item == '/' || item == '#' || item == '\'') {
                throw invalid();
            } else if (item == '{' || item == '[') {
                if (++depth > 4) throw invalid();
            } else if (item == '}' || item == ']') {
                if (--depth < 0) throw invalid();
            }
        }
        if (depth != 0 || quote != 0) throw invalid();
        JSONTokener input = new JSONTokener(raw);
        if (!(input.nextValue() instanceof JSONObject root) || input.nextClean() != 0
                || number(root, "version", 1, 1) != 1
                || !onlyFields(root, "version", "name", "background", "accent", "effect", "layers")) {
            throw invalid();
        }
        FaceDesign face = new FaceDesign();
        face.name = string(root, "name");
        face.background = number(root, "background", 0, 0xFFFFFF);
        face.accent = number(root, "accent", 0, 0xFFFFFF);
        face.effect = string(root, "effect");
        JSONArray layers = root.getJSONArray("layers");
        if (!isText(face.name, 40) || face.name.trim().isEmpty() || !Arrays.asList(EFFECTS).contains(face.effect)
                || layers.length() < 1 || layers.length() > MAX_LAYERS) throw invalid();
        for (int i = 0; i < layers.length(); i++) {
            JSONObject item = layers.getJSONObject(i);
            if (!onlyFields(item, "kind", "x", "y", "size", "angle", "color", "style", "text")) throw invalid();
            String kind = string(item, "kind");
            String style = string(item, "style");
            String label = item.has("text") ? string(item, "text") : "";
            if (!Arrays.asList(KINDS).contains(kind) || !Arrays.asList(STYLES).contains(style) || !isText(label, 24)) {
                throw invalid();
            }
            Layer layer = new Layer(kind, number(item, "x", 0, 1000), number(item, "y", 0, 1000),
                    number(item, "size", 25, 900), number(item, "color", 0, 0xFFFFFF));
            layer.angle = number(item, "angle", -180, 180);
            layer.style = style;
            layer.text = label;
            face.layers.add(layer);
        }
        return face;
    }

    private static boolean onlyFields(JSONObject object, String... allowed) {
        var fields = object.keys();
        while (fields.hasNext()) if (!Arrays.asList(allowed).contains(fields.next())) return false;
        return true;
    }

    private static String string(JSONObject object, String key) throws JSONException {
        if (object.get(key) instanceof String value) return value;
        throw invalid();
    }

    private static int number(JSONObject object, String key, int min, int max) throws JSONException {
        if (!(object.get(key) instanceof Integer value) || value < min || value > max) throw invalid();
        return value;
    }

    static boolean isText(String text, int limit) {
        if (text.length() > limit) return false;
        for (int i = 0; i < text.length(); i++) if (text.charAt(i) < 32 || text.charAt(i) > 126) return false;
        return true;
    }

    private static JSONException invalid() { return new JSONException("Invalid Spellface v1"); }
}
