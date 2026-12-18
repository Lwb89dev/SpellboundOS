package dev.spellboundfit;

import android.annotation.SuppressLint;
import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RectF;
import android.view.MotionEvent;
import android.view.View;
import java.util.List;
import java.util.function.IntConsumer;

/**
 * One single-series chart of the Biostats screen: bars (steps), ranges with a mean
 * (heart rate per day or month) or a day of readings (heart rate). Thin marks in the
 * accent, rounded ends on the free side, recessive grid; touching a mark selects it
 * and the screen prints its value.
 */
final class HealthChart extends View {
    enum Kind { BARS, RANGES, POINTS }

    private final Kind kind;
    private final float density;
    private final int accent, surface, grid, labelColor;
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint text = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final RectF rect = new RectF();
    private final Path path = new Path();

    private double[] values = new double[0];   // BARS: value; RANGES: mean
    private double[] low = new double[0];
    private double[] high = new double[0];
    private boolean[] present = new boolean[0];
    private List<double[]> points;             // POINTS: {x 0..1, value}
    private String[] xLabels = new String[0];  // one per bucket, null where none is drawn
    private double yMin, yMax, yStep;
    private int selected = -1;
    private IntConsumer onSelect;

    HealthChart(Context context, Kind kind, int accent, int surface, int grid, int labelColor) {
        super(context);
        this.kind = kind;
        this.accent = accent;
        this.surface = surface;
        this.grid = grid;
        this.labelColor = labelColor;
        density = context.getResources().getDisplayMetrics().density;
        text.setColor(labelColor);
        text.setTextSize(11 * context.getResources().getDisplayMetrics().scaledDensity);
        setMinimumHeight(Math.round(dp(180)));
    }

    private float dp(float v) { return v * density; }

    void setOnSelect(IntConsumer onSelect) { this.onSelect = onSelect; }

    void setBars(double[] values, String[] xLabels) {
        this.values = values;
        this.xLabels = xLabels;
        double max = 0;
        for (double v : values) max = Math.max(max, v);
        scale(0, max);
        invalidate();
    }

    void setRanges(double[] low, double[] high, double[] mean, boolean[] present, String[] xLabels) {
        this.low = low;
        this.high = high;
        this.values = mean;
        this.present = present;
        this.xLabels = xLabels;
        double lo = Double.MAX_VALUE, hi = 0;
        for (int i = 0; i < present.length; i++) {
            if (!present[i]) continue;
            lo = Math.min(lo, low[i]);
            hi = Math.max(hi, high[i]);
        }
        if (hi == 0) {
            lo = 50;
            hi = 100;
        }
        scale(Math.max(0, Math.floor((lo - 5) / 10) * 10), hi + 5);
        invalidate();
    }

    void setPoints(List<double[]> points, String[] xLabels) {
        this.points = points;
        this.xLabels = xLabels;
        double lo = Double.MAX_VALUE, hi = 0;
        for (double[] p : points) {
            lo = Math.min(lo, p[1]);
            hi = Math.max(hi, p[1]);
        }
        if (points.isEmpty()) {
            lo = 50;
            hi = 100;
        }
        scale(Math.max(0, Math.floor((lo - 5) / 10) * 10), hi + 5);
        invalidate();
    }

    /** Three or four gridlines at round values. */
    private void scale(double min, double max) {
        if (max <= min) max = min + 1;
        double raw = (max - min) / 3;
        double magnitude = Math.pow(10, Math.floor(Math.log10(raw)));
        double step = magnitude;
        for (double m : new double[]{1, 2, 2.5, 5, 10}) {
            if (m * magnitude >= raw) {
                step = m * magnitude;
                break;
            }
        }
        yStep = step;
        yMin = Math.floor(min / step) * step;
        yMax = Math.ceil(max / step) * step;
        if (yMax <= yMin) yMax = yMin + step;
    }

    private int count() {
        return kind == Kind.POINTS ? (points == null ? 0 : points.size()) : values.length;
    }

    private float left() { return dp(36); }
    private float right() { return getWidth() - dp(4); }
    private float top() { return dp(8); }
    private float bottom() { return getHeight() - dp(22); }

    private float y(double v) {
        return (float) (bottom() - (v - yMin) / (yMax - yMin) * (bottom() - top()));
    }

    private float slotX(int i, int n) {
        float w = (right() - left()) / n;
        return left() + w * (i + .5f);
    }

    private static String tick(double v) {
        if (v >= 10000) return Math.round(v / 1000) + "k";
        if (v >= 1000 && v % 1000 != 0) return String.format(java.util.Locale.getDefault(), "%.1fk", v / 1000);
        if (v >= 1000) return Math.round(v / 1000) + "k";
        return String.valueOf(Math.round(v));
    }

    @Override
    protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        // Grid and y labels.
        paint.setStyle(Paint.Style.STROKE);
        paint.setStrokeWidth(dp(1));
        paint.setColor(grid);
        text.setTextAlign(Paint.Align.RIGHT);
        for (double v = yMin; v <= yMax + yStep / 2; v += yStep) {
            float gy = y(v);
            canvas.drawLine(left(), gy, right(), gy, paint);
            canvas.drawText(tick(v), left() - dp(6), gy + dp(4), text);
        }
        int n = kind == Kind.POINTS ? xLabels.length : values.length;
        text.setTextAlign(Paint.Align.CENTER);
        for (int i = 0; i < xLabels.length; i++) {
            if (xLabels[i] == null) continue;
            float lx = kind == Kind.POINTS ? left() + (right() - left()) * i / (float) xLabels.length
                    : slotX(i, n);
            if (kind == Kind.POINTS) text.setTextAlign(Paint.Align.LEFT);
            canvas.drawText(xLabels[i], lx, getHeight() - dp(5), text);
        }
        switch (kind) {
            case BARS -> drawBars(canvas);
            case RANGES -> drawRanges(canvas);
            case POINTS -> drawPoints(canvas);
        }
    }

    private void drawBars(Canvas canvas) {
        int n = values.length;
        if (n == 0) return;
        float slot = (right() - left()) / n;
        float width = Math.max(dp(2), Math.min(dp(18), slot - dp(2)));
        float radius = Math.min(dp(4), width / 2);
        paint.setStyle(Paint.Style.FILL);
        for (int i = 0; i < n; i++) {
            if (values[i] <= 0) continue;
            float cx = slotX(i, n);
            float topY = Math.min(y(values[i]), bottom() - dp(2));
            paint.setColor(selected >= 0 && selected != i ? withAlpha(accent, 0.45f) : accent);
            rect.set(cx - width / 2, topY, cx + width / 2, bottom());
            // Rounded at the free end, square on the baseline.
            path.rewind();
            path.addRoundRect(rect, new float[]{radius, radius, radius, radius, 0, 0, 0, 0}, Path.Direction.CW);
            canvas.drawPath(path, paint);
        }
    }

    private void drawRanges(Canvas canvas) {
        int n = values.length;
        if (n == 0) return;
        float slot = (right() - left()) / n;
        float width = Math.max(dp(3), Math.min(dp(8), slot * .45f));
        for (int i = 0; i < n; i++) {
            if (!present[i]) continue;
            float cx = slotX(i, n);
            boolean dim = selected >= 0 && selected != i;
            paint.setStyle(Paint.Style.FILL);
            paint.setColor(withAlpha(accent, dim ? 0.18f : 0.38f));
            float y0 = y(high[i]), y1 = Math.max(y(low[i]), y0 + width);
            rect.set(cx - width / 2, y0, cx + width / 2, y1);
            canvas.drawRoundRect(rect, width / 2, width / 2, paint);
            // The mean: a dot with a ring of the surface colour.
            float my = y(values[i]);
            paint.setColor(surface);
            canvas.drawCircle(cx, my, dp(5), paint);
            paint.setColor(dim ? withAlpha(accent, 0.5f) : accent);
            canvas.drawCircle(cx, my, dp(3.5f), paint);
        }
    }

    private void drawPoints(Canvas canvas) {
        if (points == null || points.isEmpty()) return;
        float w = right() - left();
        paint.setStyle(Paint.Style.STROKE);
        paint.setStrokeWidth(dp(2));
        paint.setStrokeJoin(Paint.Join.ROUND);
        paint.setColor(withAlpha(accent, 0.55f));
        // Readings more than 20 minutes apart are not joined: the gap is real.
        path.rewind();
        double[] prev = null;
        for (double[] p : points) {
            float px = left() + (float) p[0] * w, py = y(p[1]);
            if (prev == null || p[0] - prev[0] > 20 / 1440.0) path.moveTo(px, py);
            else path.lineTo(px, py);
            prev = p;
        }
        canvas.drawPath(path, paint);
        paint.setStyle(Paint.Style.FILL);
        for (int i = 0; i < points.size(); i++) {
            double[] p = points.get(i);
            float px = left() + (float) p[0] * w, py = y(p[1]);
            boolean on = i == selected;
            paint.setColor(surface);
            canvas.drawCircle(px, py, dp(on ? 6 : 4.5f), paint);
            paint.setColor(accent);
            canvas.drawCircle(px, py, dp(on ? 4.5f : 3), paint);
        }
    }

    private static int withAlpha(int color, float alpha) {
        return (Math.round(alpha * 255) << 24) | (color & 0xFFFFFF);
    }

    @SuppressLint("ClickableViewAccessibility")
    @Override
    public boolean onTouchEvent(MotionEvent event) {
        int n = count();
        if (n == 0) return false;
        if (event.getAction() == MotionEvent.ACTION_DOWN || event.getAction() == MotionEvent.ACTION_MOVE) {
            getParent().requestDisallowInterceptTouchEvent(true);
            float x = event.getX();
            int index;
            if (kind == Kind.POINTS) {
                float w = right() - left();
                index = 0;
                float best = Float.MAX_VALUE;
                for (int i = 0; i < points.size(); i++) {
                    float d = Math.abs(left() + (float) points.get(i)[0] * w - x);
                    if (d < best) {
                        best = d;
                        index = i;
                    }
                }
            } else {
                index = (int) ((x - left()) / ((right() - left()) / n));
                index = Math.max(0, Math.min(n - 1, index));
            }
            if (index != selected) {
                selected = index;
                invalidate();
                if (onSelect != null) onSelect.accept(index);
            }
            return true;
        }
        if (event.getAction() == MotionEvent.ACTION_UP || event.getAction() == MotionEvent.ACTION_CANCEL) {
            getParent().requestDisallowInterceptTouchEvent(false);
            return true;
        }
        return super.onTouchEvent(event);
    }
}
