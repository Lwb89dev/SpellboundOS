package dev.spellboundfit;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RadialGradient;
import android.graphics.RectF;
import android.graphics.Shader;
import android.view.MotionEvent;
import android.view.View;
import java.io.DataInputStream;
import java.io.IOException;

final class FaceCanvas extends View {
    interface Gestures {
        void select(int layer);
        void beginMove();
        void endMove();
    }

    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path clip = new Path();
    private final Path polygon = new Path();
    private final RectF rect = new RectF();
    private final byte[] glyphs = new byte[95 * 7];
    private final Gestures gestures;
    FaceDesign design;
    int selected = -1;
    boolean snap = true;
    boolean smaller;
    boolean editing = true;
    private float left, top, side;
    private float downX, downY;
    private int originalX, originalY;
    private boolean moving;

    FaceCanvas(Context context, Gestures gestures) {
        super(context);
        this.gestures = gestures;
        setContentDescription("Anteprima circolare. Usa i controlli Livelli e Posizione per modificare.");
        if (gestures != null) setClickable(true);
        try (DataInputStream font = new DataInputStream(context.getAssets().open("face/font.bin"))) {
            font.readFully(glyphs);
        } catch (IOException error) {
            throw new IllegalStateException("Missing watch face font", error);
        }
    }

    private static int opaque(int rgb) { return 0xFF000000 | rgb; }

    private static int mix(int a, int b, float t) {
        int r = Math.round(((a >> 16) & 255) * (1 - t) + ((b >> 16) & 255) * t);
        int g = Math.round(((a >> 8) & 255) * (1 - t) + ((b >> 8) & 255) * t);
        int z = Math.round((a & 255) * (1 - t) + (b & 255) * t);
        return 0xFF000000 | r << 16 | g << 8 | z;
    }

    @Override
    protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        if (design == null) return;
        side = Math.min(getWidth(), getHeight()) * (smaller ? 0.79f : 0.88f);
        left = (getWidth() - side) / 2f;
        top = (getHeight() - side) / 2f;
        canvas.save();
        canvas.translate(left, top);
        canvas.scale(side / 1000, side / 1000);
        paint.setStyle(Paint.Style.FILL);
        paint.setColor(0xFF303238);
        canvas.drawCircle(500, 500, 532, paint);
        paint.setColor(0xFF53565E);
        paint.setStrokeWidth(3);
        paint.setStyle(Paint.Style.STROKE);
        canvas.drawCircle(500, 500, 529, paint);
        paint.setStyle(Paint.Style.FILL);
        paint.setColor(0xFF16181B);
        canvas.drawRoundRect(1023, 405, 1049, 510, 13, 13, paint);
        clip.rewind();
        clip.addCircle(500, 500, 500, Path.Direction.CW);
        canvas.clipPath(clip);
        background(canvas);
        for (FaceDesign.Layer layer : design.layers) {
            canvas.save();
            canvas.translate(layer.x, layer.y);
            canvas.rotate(layer.angle);
            float stroke = Math.max(2.5f, layer.size * 0.045f);
            String value = layer.value(true);
            if ("shadow".equals(layer.style)) {
                canvas.save();
                canvas.translate(7, 10);
                layer(canvas, layer, value, stroke, mix(design.background, layer.color, .28f));
                canvas.restore();
            } else if ("glow".equals(layer.style)) {
                for (int i = 0; i < 4; i++) {
                    canvas.save();
                    canvas.translate(i < 2 ? (i == 0 ? -5 : 5) : 0, i < 2 ? 0 : (i == 2 ? -5 : 5));
                    layer(canvas, layer, value, stroke, mix(design.background, layer.color, .44f));
                    canvas.restore();
                }
            }
            layer(canvas, layer, value, stroke, opaque(layer.color));
            canvas.restore();
        }
        if (editing && selected >= 0 && selected < design.layers.size()) {
            FaceDesign.Layer item = design.layers.get(selected);
            canvas.save();
            canvas.translate(item.x, item.y);
            canvas.rotate(item.angle);
            float w = item.size / 2f + 13;
            float h = hitHeight(item) + 10;
            paint.setColor(0xCCFF6238);
            paint.setStrokeWidth(3);
            paint.setStyle(Paint.Style.STROKE);
            canvas.drawRect(-w, -h, w, h, paint);
            paint.setStyle(Paint.Style.FILL);
            canvas.drawCircle(-w, -h, 8, paint);
            canvas.drawCircle(w, h, 8, paint);
            canvas.restore();
        }
        canvas.restore();
    }

    private void background(Canvas canvas) {
        paint.setColor(opaque(design.background));
        if ("halo".equals(design.effect)) {
            paint.setShader(new RadialGradient(500, 500, 500,
                    new int[]{mix(design.background, design.accent, .20f),
                            mix(design.background, design.accent, .15f), opaque(design.background)},
                    new float[]{0f, .5f, 1f}, Shader.TileMode.CLAMP));
        }
        canvas.drawRect(0, 0, 1000, 1000, paint);
        paint.setShader(null);
        if ("grid".equals(design.effect)) {
            paint.setColor(mix(design.background, design.accent, .20f));
            for (int i = 0; i < 1000; i += 100) {
                canvas.drawRect(i, 0, i + 4, 1000, paint);
                canvas.drawRect(0, i, 1000, i + 4, paint);
            }
        } else if ("orbit".equals(design.effect)) {
            paint.setColor(mix(design.background, design.accent, .35f));
            paint.setStyle(Paint.Style.STROKE);
            paint.setStrokeWidth(5);
            canvas.drawCircle(500, 500, 390, paint);
            canvas.drawCircle(500, 500, 456, paint);
            paint.setStyle(Paint.Style.FILL);
        }
    }

    private void layer(Canvas canvas, FaceDesign.Layer item, String value, float stroke, int color) {
        paint.setColor(color);
        float r = item.size / 2f;
        switch (item.kind) {
            case "circle" -> canvas.drawCircle(0, 0, r, paint);
            case "ring" -> ring(canvas, r, stroke);
            case "line" -> canvas.drawRect(-r, -stroke / 2, r, stroke / 2, paint);
            case "pill" -> {
                float h = r * .32f;
                canvas.drawRoundRect(-r, -h, r, h, h, h, paint);
            }
            case "diamond" -> {
                polygon.rewind();
                polygon.moveTo(0, -r);
                polygon.lineTo(r, 0);
                polygon.lineTo(0, r);
                polygon.lineTo(-r, 0);
                polygon.close();
                canvas.drawPath(polygon, paint);
            }
            case "analog" -> {
                ring(canvas, r, stroke / 2);
                hand(canvas, 304, r * .56f, stroke * 1.5f);
                hand(canvas, 48, r * .80f, stroke * .9f);
                canvas.drawCircle(0, 0, stroke, paint);
            }
            default -> drawGlyphs(canvas, value, item.size);
        }
    }

    private void ring(Canvas canvas, float radius, float stroke) {
        paint.setStrokeWidth(stroke);
        paint.setStyle(Paint.Style.STROKE);
        canvas.drawCircle(0, 0, radius - stroke / 2, paint);
        paint.setStyle(Paint.Style.FILL);
    }

    private void hand(Canvas canvas, int angle, float length, float stroke) {
        canvas.save();
        canvas.rotate(angle);
        canvas.drawRect(-stroke / 2, -length, stroke / 2, 0, paint);
        canvas.restore();
    }

    private void drawGlyphs(Canvas canvas, String text, float width) {
        if (text.isEmpty()) return;
        float unit = width / (text.length() * 6 - 1);
        for (int i = 0; i < text.length(); i++) {
            int offset = (text.charAt(i) - 32) * 7;
            if (offset < 0 || offset + 6 >= glyphs.length) continue;
            for (int j = 0; j < 7; j++) {
                for (int bit = 0; bit < 5; bit++) {
                    if ((glyphs[offset + j] & (1 << (4 - bit))) == 0) continue;
                    float x = (i * 6 + bit) * unit - width / 2;
                    float y = (j - 3.5f) * unit;
                    rect.set(x, y, x + unit, y + unit);
                    canvas.drawRect(rect, paint);
                }
            }
        }
    }

    private static float hitHeight(FaceDesign.Layer layer) {
        return switch (layer.kind) {
            case "line" -> 14;
            case "pill" -> layer.size * .16f;
            case "analog", "circle", "ring", "diamond" -> layer.size / 2f;
            default -> 3.5f * layer.size / Math.max(5, layer.value(true).length() * 6 - 1);
        };
    }

    private int pick(float x, float y) {
        for (int i = design.layers.size() - 1; i >= 0; i--) {
            FaceDesign.Layer l = design.layers.get(i);
            float dx = x - l.x, dy = y - l.y;
            double angle = Math.toRadians(l.angle);
            double u = dx * Math.cos(angle) + dy * Math.sin(angle);
            double v = -dx * Math.sin(angle) + dy * Math.cos(angle);
            if (Math.abs(u) > l.size / 2f + 25 || Math.abs(v) > hitHeight(l) + 25) continue;
            if ("ring".equals(l.kind) && Math.hypot(u, v) < l.size * 0.40) continue;
            return i;
        }
        return -1;
    }

    @Override
    public boolean onTouchEvent(MotionEvent event) {
        if (!editing || gestures == null || design == null || side <= 0) return super.onTouchEvent(event);
        float x = (event.getX() - left) * 1000 / side;
        float y = (event.getY() - top) * 1000 / side;
        switch (event.getActionMasked()) {
            case MotionEvent.ACTION_DOWN:
                if (Math.hypot(x - 500, y - 500) > 500) return false;
                int index = pick(x, y);
                if (index < 0) return false;
                gestures.select(index);
                downX = x;
                downY = y;
                originalX = design.layers.get(index).x;
                originalY = design.layers.get(index).y;
                moving = false;
                getParent().requestDisallowInterceptTouchEvent(true);
                return true;
            case MotionEvent.ACTION_MOVE:
                if (selected < 0) return false;
                if (!moving && Math.hypot(x - downX, y - downY) > 10) {
                    gestures.beginMove();
                    moving = true;
                }
                if (moving) {
                    FaceDesign.Layer l = design.layers.get(selected);
                    l.x = coordinate(originalX + x - downX);
                    l.y = coordinate(originalY + y - downY);
                    invalidate();
                }
                return true;
            case MotionEvent.ACTION_UP:
            case MotionEvent.ACTION_CANCEL:
                getParent().requestDisallowInterceptTouchEvent(false);
                if (moving) gestures.endMove();
                else if (event.getActionMasked() == MotionEvent.ACTION_UP) performClick();
                moving = false;
                return true;
            default:
                return true;
        }
    }

    private int coordinate(float value) {
        int step = snap ? 25 : 1;
        return Math.max(0, Math.min(1000, Math.round(value / step) * step));
    }

    @Override
    public boolean performClick() {
        super.performClick();
        return true;
    }
}
