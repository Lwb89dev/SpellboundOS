package dev.spellboundfit.runstr;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Collections;
import java.util.LinkedHashSet;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Local-first RUNSTR workout interoperability bridge (Android companion side).
 *
 * <p>Operates completely offline and works identically on AOSP / de-Googled Android
 * (Health Connect is strictly optional, never required). Uses stable workout UUIDs
 * and origin metadata to prevent duplicate imports, and keeps local import strictly
 * separate from Nostr publishing, GPS route uploads, competitions, and rewards.
 */
public final class RunstrImportBridge {
    public static final String SCHEMA_V1 = "spellbound.runstr.workout.v1";
    private static final Pattern UUID_PATTERN = Pattern.compile(
            "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$");

    private RunstrImportBridge() {
    }

    public static final class WorkoutRecord {
        public final String schema;
        public final String workoutUuid;
        public final String origin;
        public final String sensorProvenance;
        public final String exerciseType;
        public final String title;
        public final long startedAtSec;
        public final long movingSec;
        public final double distanceMeters;
        public final long totalSteps;
        public final int avgHrBpm;
        public final boolean hasGpsRoute;
        public final String contentSha256;

        public WorkoutRecord(
                String schema,
                String workoutUuid,
                String origin,
                String sensorProvenance,
                String exerciseType,
                String title,
                long startedAtSec,
                long movingSec,
                double distanceMeters,
                long totalSteps,
                int avgHrBpm,
                boolean hasGpsRoute,
                String contentSha256) {
            this.schema = schema == null ? "" : schema;
            this.workoutUuid = workoutUuid == null ? "" : workoutUuid.toLowerCase(Locale.ROOT);
            this.origin = origin == null ? "" : origin;
            this.sensorProvenance = sensorProvenance == null ? "" : sensorProvenance;
            this.exerciseType = exerciseType == null ? "other" : exerciseType.toLowerCase(Locale.ROOT);
            this.title = title == null ? "" : title;
            this.startedAtSec = startedAtSec;
            this.movingSec = Math.max(0L, movingSec);
            this.distanceMeters = Math.max(0.0, distanceMeters);
            this.totalSteps = Math.max(0L, totalSteps);
            this.avgHrBpm = Math.max(0, avgHrBpm);
            this.hasGpsRoute = hasGpsRoute;
            this.contentSha256 = contentSha256 == null ? "" : contentSha256.toLowerCase(Locale.ROOT);
        }

        public String expectedChecksum() {
            String canonical = String.format(Locale.US, "%s|%s|%s|%d|%d|%.2f|%d",
                    schema, workoutUuid, exerciseType, startedAtSec, movingSec, distanceMeters, totalSteps);
            try {
                byte[] digest = MessageDigest.getInstance("SHA-256")
                        .digest(canonical.getBytes(StandardCharsets.UTF_8));
                StringBuilder sb = new StringBuilder(64);
                for (byte b : digest) sb.append(String.format("%02x", b & 0xFF));
                return sb.toString();
            } catch (NoSuchAlgorithmException e) {
                throw new IllegalStateException(e);
            }
        }

        public boolean isValid() {
            if (!SCHEMA_V1.equals(schema)) return false;
            if (!UUID_PATTERN.matcher(workoutUuid).matches()) return false;
            if (origin.isEmpty() || startedAtSec <= 0L) return false;
            return contentSha256.equals(expectedChecksum());
        }
    }

    public enum ImportOutcome {
        IMPORTED_LOCAL,
        DUPLICATE_UUID_SKIPPED,
        REJECTED_INVALID
    }

    /**
     * Tracks already-imported watch workout UUIDs so re-syncing or re-opening a bundle
     * never creates duplicate workouts in RUNSTR or optional Health Connect.
     */
    public static final class ImportLedger {
        private final Set<String> importedUuids = new LinkedHashSet<>();

        public synchronized ImportOutcome registerForLocalImport(WorkoutRecord rec) {
            if (rec == null || !rec.isValid()) {
                return ImportOutcome.REJECTED_INVALID;
            }
            if (!importedUuids.add(rec.workoutUuid)) {
                return ImportOutcome.DUPLICATE_UUID_SKIPPED;
            }
            return ImportOutcome.IMPORTED_LOCAL;
        }

        public synchronized boolean contains(String uuid) {
            return uuid != null && importedUuids.contains(uuid.toLowerCase(Locale.ROOT));
        }

        public synchronized Set<String> allUuids() {
            return Collections.unmodifiableSet(new LinkedHashSet<>(importedUuids));
        }
    }

    /**
     * Builds an unsigned, unpublished local NIP-101e (kind 1301) draft JSON payload for
     * user-approved handoff to RUNSTR without transmitting anything over the network.
     */
    public static String buildLocalNip101eDraftJson(WorkoutRecord rec) {
        if (rec == null || !rec.isValid()) {
            throw new IllegalArgumentException("Invalid RUNSTR workout record");
        }
        String distKm = String.format(Locale.US, "%.2f", rec.distanceMeters / 1000.0);
        String dur = formatDurationHms(rec.movingSec);
        StringBuilder sb = new StringBuilder();
        sb.append("{\"kind\":1301,\"created_at\":").append(rec.startedAtSec)
                .append(",\"tags\":[")
                .append("[\"d\",\"").append(rec.workoutUuid).append("\"],")
                .append("[\"title\",\"").append(escapeJson(rec.title)).append("\"],")
                .append("[\"exercise\",\"").append(escapeJson(rec.exerciseType)).append("\"],")
                .append("[\"distance\",\"").append(distKm).append("\",\"km\"],")
                .append("[\"duration\",\"").append(dur).append("\"],")
                .append("[\"client\",\"").append(escapeJson(rec.origin)).append("\"]");
        if (rec.avgHrBpm > 0) {
            sb.append(",[\"avg_hr\",\"").append(rec.avgHrBpm).append("\"]");
        }
        sb.append("],\"content\":\"\",\"local_draft_only\":true}");
        return sb.toString();
    }

    private static String formatDurationHms(long sec) {
        long h = sec / 3600L;
        long m = (sec % 3600L) / 60L;
        long s = sec % 60L;
        return String.format(Locale.US, "%02d:%02d:%02d", h, m, s);
    }

    private static String escapeJson(String s) {
        return s.replace("\\", "\\\\").replace("\"", "\\\"").replace("\n", " ");
    }
}
