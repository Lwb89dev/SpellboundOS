package dev.spellboundfit;

import android.app.AlertDialog;
import android.text.format.DateFormat;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import dev.spellboundfit.health.HealthStats;
import dev.spellboundfit.health.HealthStats.Period;
import dev.spellboundfit.health.HealthStore;
import dev.spellboundfit.service.CompanionForegroundService;
import java.time.DayOfWeek;
import java.time.LocalDate;
import java.time.Month;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.time.format.TextStyle;
import java.util.Locale;

/** The Biostats tab: steps and heart rate from the watch, by day, week, month and year. */
final class BiostatsPanel {
    final LinearLayout panel;
    private final MainActivity app;
    private Period period = Period.DAY;
    private LocalDate anchor = LocalDate.now();

    BiostatsPanel(MainActivity app) {
        this.app = app;
        panel = app.column();
        CompanionForegroundService.setHealthObserver(() -> {
            if (panel.getParent() != null) rebuild();
        });
    }

    /** The tab was opened: draw it and ask the watch for records newer than the last sync. */
    void show() {
        CompanionForegroundService.requestHealthSync();
        rebuild();
    }

    /** Draws the panel again from the stored records. */
    void rebuild() {
        panel.removeAllViews();
        ZoneId zone = ZoneId.systemDefault();
        HealthStore store = HealthStore.get(app);
        HealthStore.Snapshot data = store.snapshot();
        LocalDate today = LocalDate.now(zone);
        if (anchor.isAfter(today)) anchor = today;
        HealthStats stats = HealthStats.compute(data, period, anchor, zone);

        app.add(panel, app.chips(new String[]{app.getString(R.string.bio_day), app.getString(R.string.bio_week), app.getString(R.string.bio_month), app.getString(R.string.bio_year)}, period.ordinal(), which -> {
            period = Period.values()[which];
            rebuild();
        }), 4);
        app.add(panel, navigator(stats, today), 10);

        if (store.error() != HealthStore.ERROR_NONE) {
            int text = store.error() == HealthStore.ERROR_SAVE ? R.string.bio_save_failed : R.string.bio_unreadable;
            app.add(panel, app.text(app.getString(text), 13, app.accent, false), 8);
        }
        if (data.size == 0) {
            LinearLayout empty = app.card(app.surface, 22);
            empty.addView(app.text(app.getString(R.string.bio_empty), 17, app.foreground, true));
            app.add(empty, app.text(app.getString(R.string.bio_empty_text), 14, app.muted, false), 6);
            app.add(panel, empty, 14);
            footer(store);
            return;
        }

        LinearLayout tiles = new LinearLayout(app);
        boolean multiDay = period != Period.DAY;
        tile(tiles, app.getString(R.string.steps), stats.totalSteps > 0 ? number(stats.totalSteps) : "—",
                multiDay && stats.daysWithSteps > 0 ? app.getString(R.string.bio_per_day, number(stats.totalSteps / stats.daysWithSteps)) : null);
        tile(tiles, app.getString(R.string.bio_mean), stats.hrMeasurements > 0 ? Math.round(stats.hrMean) + " bpm" : "—",
                stats.hrMeasurements > 0 ? app.getString(R.string.bio_readings, number(stats.hrMeasurements)) : null);
        tile(tiles, app.getString(R.string.bio_minmax), stats.hrMeasurements > 0 ? stats.hrLow + "–" + stats.hrHigh : "—",
                stats.hrMeasurements > 0 ? "bpm" : null);
        app.add(panel, tiles, 14);

        stepsCard(stats, zone);
        heartCard(stats, zone);
        if (stats.hrMeasurements > 0) zonesCard(stats);
        footer(store);
    }

    private LinearLayout navigator(HealthStats stats, LocalDate today) {
        LinearLayout row = new LinearLayout(app);
        row.setGravity(Gravity.CENTER_VERTICAL);
        Button back = app.button("‹", app.tint, app.accent);
        back.setContentDescription(app.getString(R.string.bio_prev));
        back.setOnClickListener(v -> {
            anchor = HealthStats.shift(period, stats.start, -1);
            rebuild();
        });
        row.addView(back, new LinearLayout.LayoutParams(app.dp(52), app.dp(44)));
        TextView label = app.text(periodLabel(stats, today), 16, app.foreground, true);
        label.setGravity(Gravity.CENTER);
        label.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        row.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        Button next = app.button("›", app.tint, app.accent);
        next.setContentDescription(app.getString(R.string.bio_next));
        LocalDate following = HealthStats.shift(period, stats.start, 1);
        next.setEnabled(!following.isAfter(today));
        next.setOnClickListener(v -> {
            anchor = following;
            rebuild();
        });
        row.addView(next, new LinearLayout.LayoutParams(app.dp(52), app.dp(44)));
        return row;
    }

    private String periodLabel(HealthStats stats, LocalDate today) {
        LocalDate start = stats.start;
        return switch (period) {
            case DAY -> start.equals(today) ? app.getString(R.string.bio_today)
                    : start.equals(today.minusDays(1)) ? app.getString(R.string.bio_yesterday)
                    : date(start, "EEEEdMMMM");
            case WEEK -> {
                yield date(start, "dMMM") + " – " + date(start.plusDays(6), "dMMMyyyy");
            }
            case MONTH -> capital(date(start, "MMMMyyyy"));
            case YEAR -> String.valueOf(start.getYear());
        };
    }

    private void stepsCard(HealthStats stats, ZoneId zone) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text(app.getString(R.string.steps), 17, app.foreground, true));
        String summary = app.getString(period == Period.DAY ? R.string.bio_by_hour
                : period == Period.YEAR ? R.string.bio_by_month : R.string.bio_by_day, number(stats.totalSteps));
        TextView caption = app.text(summary, 13, app.muted, false);
        caption.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        app.add(card, caption, 3);
        HealthChart chart = new HealthChart(app, HealthChart.Kind.BARS, app.accent, app.surface,
                gridColor(), app.muted);
        double[] values = new double[stats.buckets];
        for (int i = 0; i < values.length; i++) values[i] = stats.steps[i];
        chart.setBars(values, xLabels(stats));
        chart.setOnSelect(i -> caption.setText(app.getString(R.string.bio_bucket_steps, bucketName(stats, i, zone), number(stats.steps[i]))));
        chart.setContentDescription(app.getString(R.string.bio_steps_chart, summary));
        app.add(card, chart, 10);
        chart.getLayoutParams().height = app.dp(190);
        app.add(panel, card, 14);
    }

    private void heartCard(HealthStats stats, ZoneId zone) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text(app.getString(R.string.heartbeat), 17, app.foreground, true));
        String summary = stats.hrMeasurements == 0 ? app.getString(R.string.bio_heart_none)
                : period == Period.DAY ? app.getString(R.string.bio_heart_day, Math.round(stats.hrMean))
                : app.getString(period == Period.YEAR ? R.string.bio_heart_months : R.string.bio_heart_days);
        TextView caption = app.text(summary, 13, app.muted, false);
        caption.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        app.add(card, caption, 3);
        if (stats.hrMeasurements > 0) {
            HealthChart chart;
            if (period == Period.DAY) {
                chart = new HealthChart(app, HealthChart.Kind.POINTS, app.accent, app.surface, gridColor(), app.muted);
                chart.setPoints(stats.dayPoints, xLabels(stats));
                chart.setOnSelect(i -> {
                    double[] p = stats.dayPoints.get(i);
                    long minutes = Math.round(p[0] * 1440);
                    caption.setText(String.format(Locale.ROOT, "%02d:%02d · %d bpm", minutes / 60, minutes % 60,
                            Math.round(p[1])));
                });
            } else {
                chart = new HealthChart(app, HealthChart.Kind.RANGES, app.accent, app.surface, gridColor(), app.muted);
                double[] low = new double[stats.buckets], high = new double[stats.buckets];
                boolean[] present = new boolean[stats.buckets];
                for (int i = 0; i < stats.buckets; i++) {
                    present[i] = stats.hrCount[i] > 0;
                    low[i] = stats.hrMin[i];
                    high[i] = stats.hrMax[i];
                }
                chart.setRanges(low, high, stats.hrAvg, present, xLabels(stats));
                chart.setOnSelect(i -> caption.setText(stats.hrCount[i] == 0
                        ? app.getString(R.string.bio_bucket_none, bucketName(stats, i, zone))
                        : app.getString(R.string.bio_bucket_heart, bucketName(stats, i, zone), Math.round(stats.hrMin[i]),
                                Math.round(stats.hrMax[i]), Math.round(stats.hrAvg[i]))));
            }
            chart.setContentDescription(app.getString(R.string.bio_heart_chart, summary));
            app.add(card, chart, 10);
            chart.getLayoutParams().height = app.dp(190);
        }
        app.add(panel, card, 12);
    }

    /** Share of the readings in each band: a sequential ramp of the accent, low to high. */
    private void zonesCard(HealthStats stats) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text(app.getString(R.string.bio_zones), 17, app.foreground, true));
        app.add(card, app.text(app.getString(R.string.bio_zones_sub), 13, app.muted, false), 3);
        String[] zones = {app.getString(R.string.bio_zone_low), "60–99 bpm", "100–139 bpm", app.getString(R.string.bio_zone_high)};
        float[] ramp = {.35f, .55f, .78f, 1f};
        for (int z = 0; z < stats.zones.length; z++) {
            int share = Math.round(100f * stats.zones[z] / stats.hrMeasurements);
            LinearLayout row = new LinearLayout(app);
            row.setGravity(Gravity.CENTER_VERTICAL);
            TextView name = app.text(zones[z], 13, app.foreground, false);
            row.addView(name, new LinearLayout.LayoutParams(app.dp(112), -2));
            LinearLayout track = new LinearLayout(app);
            View bar = new View(app);
            android.graphics.drawable.GradientDrawable fill = new android.graphics.drawable.GradientDrawable();
            fill.setColor(AppTheme.mix(app.accent, app.surface, ramp[z]));
            fill.setCornerRadius(app.dp(4));
            bar.setBackground(fill);
            track.addView(bar, new LinearLayout.LayoutParams(0, app.dp(12), Math.max(share, 0.5f)));
            track.addView(new View(app), new LinearLayout.LayoutParams(0, app.dp(12), Math.max(100 - share, 0.01f)));
            row.addView(track, new LinearLayout.LayoutParams(0, -2, 1));
            TextView value = app.text(share + "%", 13, app.foreground, true);
            value.setGravity(Gravity.END);
            row.addView(value, new LinearLayout.LayoutParams(app.dp(44), -2));
            row.setContentDescription(app.getString(R.string.bio_zone_share, zones[z], share));
            app.add(card, row, 10);
        }
        app.add(panel, card, 12);
    }

    private void footer(HealthStore store) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text(app.getString(R.string.bio_data), 17, app.foreground, true));
        app.add(card, app.text(app.getString(R.string.bio_data_text, number(store.size())),
                13, app.muted, false), 4);
        Button sync = app.button(app.getString(R.string.bio_sync), app.tint, app.accent);
        sync.setOnClickListener(v -> {
            CompanionForegroundService.requestHealthSync();
            app.message(CompanionForegroundService.currentState() == dev.spellboundfit.ble.BleWatchClient.State.READY
                    ? app.getString(R.string.bio_sync_sent) : app.getString(R.string.watch_not_connected));
        });
        app.add(card, sync, 12);
        Button wipe = app.button(app.getString(R.string.bio_wipe), app.surface, app.foreground);
        wipe.setOnClickListener(v -> new AlertDialog.Builder(app).setTitle(app.getString(R.string.bio_wipe_title))
                .setMessage(app.getString(R.string.bio_wipe_text))
                .setNegativeButton(app.getString(R.string.cancel), null)
                .setPositiveButton(app.getString(R.string.delete), (dialog, which) -> {
                    HealthStore.get(app).wipe();
                    rebuild();
                }).show());
        app.add(card, wipe, 6);
        app.add(panel, card, 12);
    }

    private void tile(LinearLayout parent, String label, String value, String detail) {
        LinearLayout tile = app.card(app.surface, 20);
        tile.setPadding(app.dp(10), app.dp(12), app.dp(10), app.dp(12));
        tile.addView(app.text(label, 12, app.muted, false));
        app.add(tile, app.text(value, 17, app.foreground, true), 5);
        if (detail != null) app.add(tile, app.text(detail, 11, app.muted, false), 2);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, -1, 1);
        params.setMarginEnd(app.dp(parent.getChildCount() == 2 ? 0 : 8));
        parent.addView(tile, params);
    }

    private String[] xLabels(HealthStats stats) {
        String[] labels = new String[stats.buckets];
        switch (period) {
            case DAY -> {
                for (int h = 0; h < 24; h += 6) labels[h] = h + ":00";
            }
            case WEEK -> {
                for (int d = 0; d < 7; d++) labels[d] = DayOfWeek.of(d + 1).getDisplayName(TextStyle.NARROW_STANDALONE, app.locale());
            }
            case MONTH -> {
                for (int d = 0; d < stats.buckets; d += 7) labels[d] = String.valueOf(d + 1);
            }
            case YEAR -> {
                for (int m = 0; m < 12; m++) labels[m] = Month.of(m + 1).getDisplayName(TextStyle.NARROW_STANDALONE, app.locale());
            }
        }
        return labels;
    }

    private String bucketName(HealthStats stats, int i, ZoneId zone) {
        return switch (period) {
            case DAY -> String.format(Locale.ROOT, "%02d:00–%02d:00", i, (i + 1) % 24);
            case WEEK, MONTH -> capital(date(stats.bucketDay(i), "EEEdMMM"));
            case YEAR -> capital(date(stats.bucketStart(i, zone), "LLLL"));
        };
    }

    private int gridColor() {
        return AppTheme.mix(app.line, app.surface, .6f);
    }

    private String number(long n) {
        return String.format(app.locale(), "%,d", n);
    }

    /** A date with the parts of the skeleton, in the order and with the words of the language. */
    private String date(java.time.temporal.TemporalAccessor day, String skeleton) {
        Locale locale = app.locale();
        return DateTimeFormatter.ofPattern(DateFormat.getBestDateTimePattern(locale, skeleton), locale).format(day);
    }

    private String capital(String s) {
        return s.isEmpty() ? s : s.substring(0, 1).toUpperCase(app.locale()) + s.substring(1);
    }
}
