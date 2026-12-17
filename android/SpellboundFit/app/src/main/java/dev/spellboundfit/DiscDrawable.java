package dev.spellboundfit;

import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.ColorFilter;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.PixelFormat;
import android.graphics.RadialGradient;
import android.graphics.Rect;
import android.graphics.Shader;
import android.graphics.drawable.Drawable;

/**
 * The round seat of an icon, as on the watch (pixel-watch3/ui_grid.go): grey on top that turns into
 * the accent below, lit from above, with a soft reflection and a bright rim.
 */
final class DiscDrawable extends Drawable {
    private static final int TOP = 0xFF62626A;
    private static final int DEEP = 0xFF1C1C20;

    private final Paint body = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint shine = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint rim = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final int accent;

    DiscDrawable(int accent, float density) {
        this.accent = accent;
        rim.setStyle(Paint.Style.STROKE);
        rim.setStrokeWidth(Math.max(1, 1.4f * density));
    }

    /** The lower tone: as much accent as a white picture can stand on (3.2:1). */
    static int low(int accent) {
        float part = .82f;
        while (part > .1f && 1.05f / (luminance(AppTheme.mix(accent, DEEP, part)) + .05f) < 3.2f) part -= .02f;
        return AppTheme.mix(accent, DEEP, part);
    }

    static float luminance(int color) {
        float[] weight = {.2126f, .7152f, .0722f};
        float sum = 0;
        for (int i = 0; i < 3; i++) {
            double c = ((color >> (16 - 8 * i)) & 0xFF) / 255.0;
            sum += weight[i] * (float) (c <= .04045 ? c / 12.92 : Math.pow((c + .055) / 1.055, 2.4));
        }
        return sum;
    }

    @Override
    protected void onBoundsChange(Rect b) {
        float r = Math.min(b.width(), b.height()) / 2f, cx = b.exactCenterX(), cy = b.exactCenterY();
        if (r <= 0) return;
        int low = low(accent);
        body.setShader(new LinearGradient(cx - .3f * r, cy - r, cx + .3f * r, cy + r,
                new int[]{TOP, AppTheme.mix(low, TOP, .34f), low}, new float[]{0, .5f, 1}, Shader.TileMode.CLAMP));
        shine.setShader(new RadialGradient(cx - .2f * r, cy - .72f * r, .85f * r,
                0x40FFFFFF, Color.TRANSPARENT, Shader.TileMode.CLAMP));
        rim.setShader(new LinearGradient(cx, cy - r, cx, cy + r,
                new int[]{0x70FFFFFF, 0x00FFFFFF, (accent & 0xFFFFFF) | 0x90000000}, new float[]{0, .5f, 1}, Shader.TileMode.CLAMP));
    }

    @Override
    public void draw(Canvas canvas) {
        Rect b = getBounds();
        float r = Math.min(b.width(), b.height()) / 2f, cx = b.exactCenterX(), cy = b.exactCenterY();
        canvas.drawCircle(cx, cy, r, body);
        canvas.drawCircle(cx, cy, r, shine);
        canvas.drawCircle(cx, cy, r - rim.getStrokeWidth() / 2, rim);
    }

    @Override public void setAlpha(int alpha) {}
    @Override public void setColorFilter(ColorFilter filter) {}
    @Override public int getOpacity() { return PixelFormat.TRANSLUCENT; }
}
