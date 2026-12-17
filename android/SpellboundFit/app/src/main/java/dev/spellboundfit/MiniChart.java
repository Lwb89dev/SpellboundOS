package dev.spellboundfit;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.view.View;
import java.util.List;

/** Today at a glance, without axes: steps by hour as bars, heart readings as points. */
final class MiniChart extends View {
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final double[] bars;
    private final List<double[]> points;
    private final int ink, rest;

    private MiniChart(Context context, double[] bars, List<double[]> points, int ink, int rest) {
        super(context);
        this.bars = bars;
        this.points = points;
        this.ink = ink;
        this.rest = rest;
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
    }

    static MiniChart bars(Context context, double[] values, int ink, int rest) {
        return new MiniChart(context, values, null, ink, rest);
    }

    /** Points are {part of the day 0..1, value}. */
    static MiniChart points(Context context, List<double[]> points, int ink, int rest) {
        return new MiniChart(context, null, points, ink, rest);
    }

    @Override
    protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        float w = getWidth(), h = getHeight(), unit = getResources().getDisplayMetrics().density;
        if (bars != null) {
            double top = 1;
            for (double v : bars) top = Math.max(top, v);
            float step = w / bars.length, wide = step * .62f;
            for (int i = 0; i < bars.length; i++) {
                float tall = bars[i] <= 0 ? 3 * unit : Math.max(5 * unit, (float) (h * bars[i] / top));
                paint.setColor(bars[i] <= 0 ? rest : ink);
                canvas.drawRoundRect(i * step, h - tall, i * step + wide, h, wide / 2, wide / 2, paint);
            }
            return;
        }
        paint.setColor(rest);
        canvas.drawRoundRect(0, h - 3 * unit, w, h, 1.5f * unit, 1.5f * unit, paint);
        if (points.isEmpty()) return;
        double low = Double.MAX_VALUE, high = 0;
        for (double[] p : points) {
            low = Math.min(low, p[1]);
            high = Math.max(high, p[1]);
        }
        double span = Math.max(12, high - low);
        float r = 2.6f * unit, room = h - 8 * unit - 2 * r;
        paint.setColor(ink);
        for (double[] p : points) {
            canvas.drawCircle((float) (r + p[0] * (w - 2 * r)), (float) (r + (1 - (p[1] - low) / span) * room), r, paint);
        }
    }
}
