package dev.spellboundfit;

import android.app.AlertDialog;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import dev.spellboundfit.health.HealthStats;
import dev.spellboundfit.health.HealthStats.Period;
import dev.spellboundfit.health.HealthStore;
import dev.spellboundfit.service.CompanionForegroundService;
import java.time.LocalDate;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.Locale;

/** The Biostats tab: steps and heart rate from the watch, by day, week, month and year. */
final class BiostatsPanel {
    private static final Locale IT = Locale.ITALIAN;
    private static final String[] PERIOD_NAMES = {"Giorno", "Settimana", "Mese", "Anno"};
    private static final String[] WEEKDAYS = {"L", "M", "M", "G", "V", "S", "D"};
    private static final String[] MONTHS = {"G", "F", "M", "A", "M", "G", "L", "A", "S", "O", "N", "D"};
    private static final String[] ZONE_NAMES = {"Sotto 60 bpm", "60–99 bpm", "100–139 bpm", "140 bpm e oltre"};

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

        TextView headline = app.text("Biostats", 37, app.foreground, true);
        headline.setLetterSpacing(-.052f);
        panel.addView(headline);
        app.add(panel, app.text("Battito e passi dall’orologio · cifrati sul telefono", 14, app.muted, false), 3);

        app.add(panel, app.chips(PERIOD_NAMES, period.ordinal(), which -> {
            period = Period.values()[which];
            rebuild();
        }), 16);
        app.add(panel, navigator(stats, today), 10);

        if (store.error() != null) {
            app.add(panel, app.text(store.error(), 13, app.accent, false), 8);
        }
        if (data.size == 0) {
            LinearLayout empty = app.card(app.surface, 22);
            empty.addView(app.text("Ancora nessun dato", 17, app.foreground, true));
            app.add(empty, app.text("L’orologio registra i passi ogni quarto d’ora e il battito a riposo ogni "
                    + "5 minuti (solo le misure affidabili). Arrivano qui alla prossima sincronizzazione, con "
                    + "l’orologio collegato.", 14, app.muted, false), 6);
            app.add(panel, empty, 14);
            footer(store);
            return;
        }

        LinearLayout tiles = new LinearLayout(app);
        boolean multiDay = period != Period.DAY;
        tile(tiles, "Passi", stats.totalSteps > 0 ? number(stats.totalSteps) : "—",
                multiDay && stats.daysWithSteps > 0 ? number(stats.totalSteps / stats.daysWithSteps) + " al giorno" : null);
        tile(tiles, "Battito medio", stats.hrMeasurements > 0 ? Math.round(stats.hrMean) + " bpm" : "—",
                stats.hrMeasurements > 0 ? stats.hrMeasurements + " misure" : null);
        tile(tiles, "Min – max", stats.hrMeasurements > 0 ? stats.hrLow + "–" + stats.hrHigh : "—",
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
        back.setContentDescription("Periodo precedente");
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
        next.setContentDescription("Periodo successivo");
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
            case DAY -> start.equals(today) ? "Oggi"
                    : start.equals(today.minusDays(1)) ? "Ieri"
                    : start.format(DateTimeFormatter.ofPattern("EEEE d MMMM", IT));
            case WEEK -> {
                LocalDate end = start.plusDays(6);
                String from = start.getMonth() == end.getMonth()
                        ? String.valueOf(start.getDayOfMonth())
                        : start.format(DateTimeFormatter.ofPattern("d MMM", IT));
                yield from + " – " + end.format(DateTimeFormatter.ofPattern("d MMM yyyy", IT));
            }
            case MONTH -> capital(start.format(DateTimeFormatter.ofPattern("MMMM yyyy", IT)));
            case YEAR -> String.valueOf(start.getYear());
        };
    }

    private void stepsCard(HealthStats stats, ZoneId zone) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text("Passi", 17, app.foreground, true));
        String summary = period == Period.DAY ? "Totale " + number(stats.totalSteps) + " · per ora"
                : "Totale " + number(stats.totalSteps) + (period == Period.YEAR ? " · per mese" : " · per giorno");
        TextView caption = app.text(summary, 13, app.muted, false);
        caption.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        app.add(card, caption, 3);
        HealthChart chart = new HealthChart(app, HealthChart.Kind.BARS, app.accent, app.surface,
                gridColor(), app.muted);
        double[] values = new double[stats.buckets];
        for (int i = 0; i < values.length; i++) values[i] = stats.steps[i];
        chart.setBars(values, xLabels(stats));
        chart.setOnSelect(i -> caption.setText(bucketName(stats, i, zone) + ": " + number(stats.steps[i]) + " passi"));
        chart.setContentDescription("Grafico dei passi. " + summary);
        app.add(card, chart, 10);
        chart.getLayoutParams().height = app.dp(190);
        app.add(panel, card, 14);
    }

    private void heartCard(HealthStats stats, ZoneId zone) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text("Battito", 17, app.foreground, true));
        String summary = stats.hrMeasurements == 0 ? "Nessuna misura affidabile in questo periodo"
                : period == Period.DAY ? "Ogni misura a riposo · media " + Math.round(stats.hrMean) + " bpm"
                : "Minimo, massimo e media " + (period == Period.YEAR ? "di ogni mese" : "di ogni giorno");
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
                    caption.setText(String.format(Locale.ITALY, "%02d:%02d · %d bpm", minutes / 60, minutes % 60,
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
                        ? bucketName(stats, i, zone) + ": nessuna misura"
                        : bucketName(stats, i, zone) + ": " + stats.hrMin[i] + "–" + stats.hrMax[i]
                        + " bpm, media " + Math.round(stats.hrAvg[i])));
            }
            chart.setContentDescription("Grafico del battito. " + summary);
            app.add(card, chart, 10);
            chart.getLayoutParams().height = app.dp(190);
        }
        app.add(panel, card, 12);
    }

    /** Share of the readings in each band: a sequential ramp of the accent, low to high. */
    private void zonesCard(HealthStats stats) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text("Distribuzione del battito", 17, app.foreground, true));
        app.add(card, app.text("Quota delle misure per fascia", 13, app.muted, false), 3);
        float[] ramp = {.35f, .55f, .78f, 1f};
        for (int z = 0; z < stats.zones.length; z++) {
            int share = Math.round(100f * stats.zones[z] / stats.hrMeasurements);
            LinearLayout row = new LinearLayout(app);
            row.setGravity(Gravity.CENTER_VERTICAL);
            TextView name = app.text(ZONE_NAMES[z], 13, app.foreground, false);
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
            row.setContentDescription(ZONE_NAMES[z] + ": " + share + " per cento delle misure");
            app.add(card, row, 10);
        }
        app.add(panel, card, 12);
    }

    private void footer(HealthStore store) {
        LinearLayout card = app.card(app.surface, 22);
        card.addView(app.text("I tuoi dati", 17, app.foreground, true));
        app.add(card, app.text(number(store.size()) + " misure sul telefono, cifrate con AES‑256 e una chiave "
                + "custodita da Android Keystore. Non lasciano il telefono e non finiscono nei backup.",
                13, app.muted, false), 4);
        Button sync = app.button("Sincronizza ora", app.tint, app.accent);
        sync.setOnClickListener(v -> {
            CompanionForegroundService.requestHealthSync();
            app.message(CompanionForegroundService.currentState() == dev.spellboundfit.ble.BleWatchClient.State.READY
                    ? "Richiesta inviata all’orologio" : "Orologio non collegato");
        });
        app.add(card, sync, 12);
        Button wipe = app.button("Elimina i dati dal telefono", app.surface, app.foreground);
        wipe.setOnClickListener(v -> new AlertDialog.Builder(app).setTitle("Eliminare i dati biometrici?")
                .setMessage("Battito e passi salvati sul telefono verranno cancellati insieme alla loro chiave. "
                        + "L’orologio conserva il suo storico: alla prossima sincronizzazione tornerà qui.")
                .setNegativeButton("Annulla", null)
                .setPositiveButton("Elimina", (dialog, which) -> {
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
            case WEEK -> System.arraycopy(WEEKDAYS, 0, labels, 0, 7);
            case MONTH -> {
                for (int d = 0; d < stats.buckets; d += 7) labels[d] = String.valueOf(d + 1);
            }
            case YEAR -> System.arraycopy(MONTHS, 0, labels, 0, 12);
        }
        return labels;
    }

    private String bucketName(HealthStats stats, int i, ZoneId zone) {
        return switch (period) {
            case DAY -> String.format(Locale.ITALY, "%02d:00–%02d:00", i, (i + 1) % 24);
            case WEEK, MONTH -> capital(stats.bucketDay(i).format(DateTimeFormatter.ofPattern("EEE d MMM", IT)));
            case YEAR -> capital(stats.bucketStart(i, zone).format(DateTimeFormatter.ofPattern("MMMM", IT)));
        };
    }

    private int gridColor() {
        return AppTheme.mix(app.line, app.surface, .6f);
    }

    private static String number(long n) {
        return String.format(Locale.ITALY, "%,d", n);
    }

    private static String capital(String s) {
        return s.isEmpty() ? s : s.substring(0, 1).toUpperCase(IT) + s.substring(1);
    }
}
