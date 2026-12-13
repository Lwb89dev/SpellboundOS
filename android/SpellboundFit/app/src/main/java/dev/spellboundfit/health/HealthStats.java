package dev.spellboundfit.health;

import dev.spellboundfit.protocol.Protocol;
import java.time.DayOfWeek;
import java.time.Instant;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.time.temporal.TemporalAdjusters;
import java.util.ArrayList;
import java.util.List;

/** Health records grouped for one day, week, month or year in the phone's time zone. */
public final class HealthStats {
    public enum Period { DAY, WEEK, MONTH, YEAR }

    /** Heart-rate zones, as shares of the accepted measurements. */
    public static final int[] ZONE_LIMITS = {60, 100, 140};

    public final Period period;
    public final LocalDate start;      // first day of the period
    public final int buckets;          // hours, days or months
    public final long[] steps;
    public final int[] hrMin;
    public final int[] hrMax;
    public final double[] hrAvg;
    public final int[] hrCount;
    /** Every heart-rate reading of a day view: position in the day (0..1) and bpm. */
    public final List<double[]> dayPoints = new ArrayList<>();
    public final int[] zones = new int[ZONE_LIMITS.length + 1];
    public long totalSteps;
    public int hrMeasurements;
    public int hrLow = Integer.MAX_VALUE;
    public int hrHigh;
    public double hrMean;
    /** Days of the period that have any record, for "per day" averages. */
    public int daysWithSteps;

    private HealthStats(Period period, LocalDate start, int buckets) {
        this.period = period;
        this.start = start;
        this.buckets = buckets;
        steps = new long[buckets];
        hrMin = new int[buckets];
        hrMax = new int[buckets];
        hrAvg = new double[buckets];
        hrCount = new int[buckets];
    }

    /** The first day of the period that holds the given day. */
    public static LocalDate periodStart(Period period, LocalDate day) {
        return switch (period) {
            case DAY -> day;
            case WEEK -> day.with(TemporalAdjusters.previousOrSame(DayOfWeek.MONDAY));
            case MONTH -> day.withDayOfMonth(1);
            case YEAR -> day.withDayOfYear(1);
        };
    }

    public static LocalDate shift(Period period, LocalDate start, int by) {
        return switch (period) {
            case DAY -> start.plusDays(by);
            case WEEK -> start.plusWeeks(by);
            case MONTH -> start.plusMonths(by);
            case YEAR -> start.plusYears(by);
        };
    }

    public static HealthStats compute(HealthStore.Snapshot data, Period period, LocalDate anchor, ZoneId zone) {
        LocalDate start = periodStart(period, anchor);
        LocalDate end = shift(period, start, 1);
        int buckets = switch (period) {
            case DAY -> 24;
            case WEEK -> 7;
            case MONTH -> start.lengthOfMonth();
            case YEAR -> 12;
        };
        HealthStats out = new HealthStats(period, start, buckets);
        long from = start.atStartOfDay(zone).toEpochSecond();
        long to = end.atStartOfDay(zone).toEpochSecond();
        long dayStart = from;
        double hrSum = 0;
        boolean[] stepDays = new boolean[367];
        for (int i = 0; i < data.size; i++) {
            long t = data.times[i];
            if (t < from || t >= to) continue;
            LocalDateTime local = LocalDateTime.ofInstant(Instant.ofEpochSecond(t), zone);
            int bucket = switch (period) {
                case DAY -> local.getHour();
                case WEEK -> local.getDayOfWeek().getValue() - 1;
                case MONTH -> local.getDayOfMonth() - 1;
                case YEAR -> local.getMonthValue() - 1;
            };
            if (bucket < 0 || bucket >= buckets) continue;
            int value = data.values[i];
            if (data.kinds[i] == Protocol.HEALTH_KIND_STEPS) {
                out.steps[bucket] += value;
                out.totalSteps += value;
                stepDays[Math.min(local.getDayOfYear(), 366)] = true;
            } else if (data.kinds[i] == Protocol.HEALTH_KIND_HEART_RATE) {
                if (out.hrCount[bucket] == 0 || value < out.hrMin[bucket]) out.hrMin[bucket] = value;
                if (value > out.hrMax[bucket]) out.hrMax[bucket] = value;
                out.hrAvg[bucket] += value;
                out.hrCount[bucket]++;
                out.hrMeasurements++;
                hrSum += value;
                out.hrLow = Math.min(out.hrLow, value);
                out.hrHigh = Math.max(out.hrHigh, value);
                int zoneIndex = 0;
                while (zoneIndex < ZONE_LIMITS.length && value >= ZONE_LIMITS[zoneIndex]) zoneIndex++;
                out.zones[zoneIndex]++;
                if (period == Period.DAY) {
                    out.dayPoints.add(new double[]{(t - dayStart) / 86400.0, value});
                }
            }
        }
        for (int b = 0; b < buckets; b++) {
            if (out.hrCount[b] > 0) out.hrAvg[b] /= out.hrCount[b];
        }
        for (boolean day : stepDays) if (day) out.daysWithSteps++;
        if (out.hrMeasurements > 0) out.hrMean = hrSum / out.hrMeasurements;
        else out.hrLow = 0;
        out.dayPoints.sort((a, b) -> Double.compare(a[0], b[0]));
        return out;
    }

    /** The day a bucket of a week or month view stands for. */
    public LocalDate bucketDay(int bucket) {
        return start.plusDays(bucket);
    }

    public ZonedDateTime bucketStart(int bucket, ZoneId zone) {
        return switch (period) {
            case DAY -> start.atStartOfDay(zone).plusHours(bucket);
            case WEEK, MONTH -> start.plusDays(bucket).atStartOfDay(zone);
            case YEAR -> start.plusMonths(bucket).atStartOfDay(zone);
        };
    }
}
