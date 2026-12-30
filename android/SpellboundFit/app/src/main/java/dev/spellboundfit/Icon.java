package dev.spellboundfit;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.view.View;

/** The app's line pictures, drawn on a 24-unit grid. Unknown kinds draw a chevron. */
final class Icon extends View {
    private final String kind;
    private final Paint ink = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path path = new Path();

    Icon(Context context, String kind, int color) {
        super(context);
        this.kind = kind;
        ink.setColor(color);
        ink.setStrokeWidth(1.7f);
        ink.setStrokeCap(Paint.Cap.ROUND);
        ink.setStrokeJoin(Paint.Join.ROUND);
        setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
    }

    private void line(Canvas canvas, float x, float y, float x2, float y2) {
        canvas.drawLine(x, y, x2, y2, ink);
    }

    private void poly(Canvas canvas, float... points) {
        path.rewind();
        path.moveTo(points[0], points[1]);
        for (int i = 2; i < points.length; i += 2) path.lineTo(points[i], points[i+1]);
        canvas.drawPath(path, ink);
    }

    @Override
    protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        float size = Math.min(getWidth(), getHeight()) * .82f;
        canvas.save();
        canvas.translate((getWidth() - size) / 2, (getHeight() - size) / 2);
        canvas.scale(size / 24, size / 24);
        ink.setStyle(Paint.Style.STROKE);
        switch (kind) {
            case "mark", "spark" -> {
                ink.setStyle(Paint.Style.FILL);
                poly(canvas, 14, 2, 5, 13, 11, 13, 9, 22, 20, 10, 13, 10, 14, 2);
            }
            case "watch" -> {
                canvas.drawCircle(12, 12, 6.7f, ink);
                poly(canvas, 8, 6, 9.5f, 2.5f, 14.5f, 2.5f, 16, 6);
                poly(canvas, 8, 18, 9.5f, 21.5f, 14.5f, 21.5f, 16, 18);
                poly(canvas, 12, 8.6f, 12, 12, 15, 13.6f);
                line(canvas, 20.6f, 10.1f, 20.6f, 13);
            }
            case "studio" -> {
                canvas.drawRoundRect(3, 3, 21, 21, 4, 4, ink);
                poly(canvas, 12, 6, 14.4f, 9.6f, 18, 12, 14.4f, 14.4f, 12, 18,
                        9.6f, 14.4f, 6, 12, 9.6f, 9.6f, 12, 6);
            }
            case "nostr" -> {
                canvas.drawCircle(12, 4, 2.3f, ink);
                canvas.drawCircle(5, 17.5f, 2.5f, ink);
                canvas.drawCircle(19, 17.5f, 2.5f, ink);
                line(canvas, 10.9f, 6.3f, 6, 15.1f);
                line(canvas, 13.1f, 6.3f, 18, 15.1f);
                line(canvas, 7.5f, 17.5f, 16.5f, 17.5f);
            }
            case "settings" -> {
                for (int i = 0; i < 3; i++) {
                    int y = 6 + i * 6;
                    int x = i == 1 ? 15 : i == 0 ? 8 : 10;
                    line(canvas, 3, y, x - 2, y);
                    line(canvas, x + 2, y, 21, y);
                    canvas.drawCircle(x, y, 2, ink);
                }
            }
            case "store" -> {
                poly(canvas, 4.6f, 8, 19.4f, 8, 20.4f, 20.5f, 3.6f, 20.5f, 4.6f, 8);
                canvas.drawArc(8, 3, 16, 12.6f, 180, 180, false, ink);
                line(canvas, 8, 7.8f, 8, 11);
                line(canvas, 16, 7.8f, 16, 11);
            }
            case "relay" -> {
                canvas.drawCircle(12, 10, 2, ink);
                line(canvas, 12, 12, 12, 21);
                canvas.drawArc(7, 5, 17, 15, -45, 90, false, ink);
                canvas.drawArc(7, 5, 17, 15, 135, 90, false, ink);
                canvas.drawArc(3, 1, 21, 19, -45, 90, false, ink);
                canvas.drawArc(3, 1, 21, 19, 135, 90, false, ink);
            }
            case "plus" -> {
                line(canvas, 12, 5, 12, 19);
                line(canvas, 5, 12, 19, 12);
            }
            case "apps" -> {
                for (int i = 0; i < 4; i++) {
                    float x = i % 2 == 0 ? 3.5f : 13.5f;
                    float y = i < 2 ? 3.5f : 13.5f;
                    canvas.drawRoundRect(x, y, x + 7, y + 7, 2, 2, ink);
                }
            }
            case "pulse" -> poly(canvas, 2, 12, 6, 12, 9, 6, 13, 18, 16, 10, 18, 12, 22, 12);
            case "bio" -> {
                path.rewind();
                path.moveTo(12, 20.5f);
                path.cubicTo(4, 15, 2.5f, 11, 2.5f, 8.2f);
                path.cubicTo(2.5f, 5.2f, 4.8f, 3.2f, 7.4f, 3.2f);
                path.cubicTo(9.4f, 3.2f, 11, 4.4f, 12, 6.1f);
                path.cubicTo(13, 4.4f, 14.6f, 3.2f, 16.6f, 3.2f);
                path.cubicTo(19.2f, 3.2f, 21.5f, 5.2f, 21.5f, 8.2f);
                path.cubicTo(21.5f, 11, 20, 15, 12, 20.5f);
                canvas.drawPath(path, ink);
                poly(canvas, 5.5f, 11, 9, 11, 10.5f, 8.2f, 13, 13.8f, 14.5f, 11, 18.5f, 11);
            }
            case "bell" -> {
                path.rewind();
                path.moveTo(4.5f, 17.5f);
                path.lineTo(6.2f, 15);
                path.lineTo(6.2f, 10.2f);
                path.cubicTo(6.2f, 6.6f, 8.8f, 4, 12, 4);
                path.cubicTo(15.2f, 4, 17.8f, 6.6f, 17.8f, 10.2f);
                path.lineTo(17.8f, 15);
                path.lineTo(19.5f, 17.5f);
                path.close();
                canvas.drawPath(path, ink);
                canvas.drawArc(9.6f, 17.5f, 14.4f, 21.6f, 15, 150, false, ink);
            }
            case "phone" -> {
                path.rewind();
                path.moveTo(6.6f, 3.5f);
                path.lineTo(9.4f, 3.5f);
                path.lineTo(10.8f, 7.6f);
                path.lineTo(8.8f, 9.3f);
                path.cubicTo(9.8f, 11.6f, 12.4f, 14.2f, 14.7f, 15.2f);
                path.lineTo(16.4f, 13.2f);
                path.lineTo(20.5f, 14.6f);
                path.lineTo(20.5f, 17.4f);
                path.cubicTo(20.5f, 19.2f, 19.2f, 20.5f, 17.4f, 20.5f);
                path.cubicTo(10, 20, 4, 14, 3.5f, 6.6f);
                path.cubicTo(3.5f, 4.8f, 4.8f, 3.5f, 6.6f, 3.5f);
                canvas.drawPath(path, ink);
            }
            case "palette" -> {
                canvas.drawCircle(12, 12, 9, ink);
                ink.setStyle(Paint.Style.FILL);
                canvas.drawCircle(8, 10, 1.5f, ink);
                canvas.drawCircle(12, 7.4f, 1.5f, ink);
                canvas.drawCircle(16, 10, 1.5f, ink);
                canvas.drawCircle(9.4f, 15, 1.5f, ink);
            }
            case "clock" -> {
                canvas.drawCircle(12, 12, 8.8f, ink);
                poly(canvas, 12, 6.8f, 12, 12, 15.6f, 14);
            }
            case "send" -> {
                poly(canvas, 3, 11, 21, 3, 13.4f, 21, 10.6f, 13.5f, 3, 11);
                line(canvas, 10.6f, 13.5f, 21, 3);
            }
            case "mic" -> {
                canvas.drawRoundRect(9, 2.8f, 15, 13.6f, 3, 3, ink);
                canvas.drawArc(5.6f, 4.6f, 18.4f, 17.4f, 0, 180, false, ink);
                line(canvas, 12, 17.4f, 12, 21);
            }
            case "person" -> {
                canvas.drawCircle(12, 8, 4, ink);
                canvas.drawArc(4.5f, 14.5f, 19.5f, 27.5f, 180, 180, false, ink);
            }
            case "trash" -> {
                line(canvas, 4, 6.5f, 20, 6.5f);
                poly(canvas, 9, 6.5f, 9.6f, 3.5f, 14.4f, 3.5f, 15, 6.5f);
                poly(canvas, 6, 6.5f, 7, 20.5f, 17, 20.5f, 18, 6.5f);
            }
            case "refresh" -> {
                canvas.drawArc(4, 4, 20, 20, -50, -290, false, ink);
                poly(canvas, 17.6f, 1.8f, 17.2f, 6, 13, 5.6f);
            }
            case "power" -> {
                canvas.drawArc(4, 4.6f, 20, 20.6f, -55, 290, false, ink);
                line(canvas, 12, 2.8f, 12, 11.5f);
            }
            case "key" -> {
                canvas.drawCircle(8, 15.5f, 4.3f, ink);
                line(canvas, 11, 12.4f, 20, 3.5f);
                poly(canvas, 16, 7.5f, 18.6f, 10.1f, 21, 7.7f);
            }
            case "steps" -> {
                ink.setStyle(Paint.Style.FILL);
                canvas.drawOval(4.5f, 4, 10, 12.6f, ink);
                canvas.drawOval(5.4f, 14, 9.6f, 18, ink);
                canvas.drawOval(14, 7, 19.5f, 15.6f, ink);
                canvas.drawOval(14.4f, 17, 18.6f, 21, ink);
            }
            case "check" -> poly(canvas, 5, 12.5f, 10, 17.5f, 19, 7);
            case "card" -> {
                canvas.drawRoundRect(2.8f, 5.5f, 21.2f, 18.5f, 2.4f, 2.4f, ink);
                line(canvas, 3, 9.6f, 21, 9.6f);
                line(canvas, 6, 15, 10, 15);
            }
            case "back" -> poly(canvas, 15, 5, 8, 12, 15, 19);
            default -> poly(canvas, 9, 6, 15, 12, 9, 18);
        }
        canvas.restore();
    }
}
