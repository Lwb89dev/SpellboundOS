package dev.spellboundfit.media;

import dev.spellboundfit.protocol.Protocol;
import java.util.List;
import java.util.Locale;

/**
 * Mode A smartphone media session selector and app-adapter registry.
 *
 * <p>Pure Java with zero Android dependencies so JVM self-tests verify:
 * <ul>
 *   <li>AUXIO ({@code org.oxycblt.auxio}) preferred default among idle music sessions.
 *   <li>Active podcast/audiobook sessions (Fountain, AntennaPod, Clio) are never interrupted.
 *   <li>Capabilities reflect only what the active MediaSession actually exposes.
 * </ul>
 */
public final class MediaSessionSelector {
    public static final String PKG_AUXIO = "org.oxycblt.auxio";
    public static final String PKG_FOUNTAIN = "fm.fountain.apps";
    public static final String PKG_ANTENNAPOD = "de.danoeh.antennapod";
    public static final String PKG_CLIO = "com.clio.audiobook";

    // Standard Android PlaybackState.ACTION_* bit values (stable since API 21).
    public static final long ACTION_PLAY = 1L << 2;
    public static final long ACTION_PAUSE = 1L << 1;
    public static final long ACTION_PLAY_PAUSE = 1L << 9;
    public static final long ACTION_SKIP_TO_NEXT = 1L << 5;
    public static final long ACTION_SKIP_TO_PREVIOUS = 1L << 4;
    public static final long ACTION_SEEK_TO = 1L << 8;
    public static final long ACTION_FAST_FORWARD = 1L << 6;
    public static final long ACTION_REWIND = 1L << 3;
    public static final long ACTION_SET_PLAYBACK_SPEED = 1L << 22;

    private MediaSessionSelector() {
    }

    public static final class AppProfile {
        public final String label;
        public final int mediaKind;
        public final int skipBackSec;
        public final int skipFwdSec;

        public AppProfile(String label, int mediaKind, int skipBackSec, int skipFwdSec) {
            this.label = label;
            this.mediaKind = mediaKind;
            this.skipBackSec = skipBackSec;
            this.skipFwdSec = skipFwdSec;
        }
    }

    public static final class SessionSnapshot {
        public final String packageName;
        public final int playbackState; // Protocol.MEDIA_STATE_*
        public final long actionsMask;
        public final long positionSec;
        public final long durationSec;
        public final int speedX100;
        public final String title;
        public final String artist;
        public final String album;
        public final long lastUpdatedMs;

        public SessionSnapshot(
                String packageName,
                int playbackState,
                long actionsMask,
                long positionSec,
                long durationSec,
                int speedX100,
                String title,
                String artist,
                String album,
                long lastUpdatedMs) {
            this.packageName = packageName == null ? "" : packageName;
            this.playbackState = playbackState;
            this.actionsMask = actionsMask;
            this.positionSec = Math.max(0L, positionSec);
            this.durationSec = Math.max(0L, durationSec);
            this.speedX100 = speedX100 <= 0 ? 100 : speedX100;
            this.title = title == null ? "" : title;
            this.artist = artist == null ? "" : artist;
            this.album = album == null ? "" : album;
            this.lastUpdatedMs = lastUpdatedMs;
        }
    }

    /** Identifies known music/podcast/audiobook apps without restricting generic players. */
    public static AppProfile profileForPackage(String pkg) {
        if (pkg == null || pkg.isEmpty()) {
            return new AppProfile("Media", Protocol.MEDIA_KIND_MUSIC, 15, 30);
        }
        String p = pkg.toLowerCase(Locale.ROOT);
        if (p.startsWith("org.oxycblt.auxio") || p.contains(".auxio")) {
            return new AppProfile("Auxio", Protocol.MEDIA_KIND_MUSIC, 10, 10);
        }
        if (p.startsWith("fm.fountain") || p.contains("fountain")) {
            return new AppProfile("Fountain", Protocol.MEDIA_KIND_PODCAST, 15, 30);
        }
        if (p.startsWith("de.danoeh.antennapod") || p.contains("antennapod")) {
            return new AppProfile("AntennaPod", Protocol.MEDIA_KIND_PODCAST, 15, 30);
        }
        if (p.contains("clio") || p.contains("audiobook") || p.contains("voice.audiobook")) {
            String name = p.contains("clio") ? "Clio" : shortName(pkg);
            return new AppProfile(name, Protocol.MEDIA_KIND_AUDIOBOOK, 15, 30);
        }
        if (p.contains("podcast") || p.contains("pocketcasts") || p.contains("overcast")) {
            return new AppProfile(shortName(pkg), Protocol.MEDIA_KIND_PODCAST, 15, 30);
        }
        return new AppProfile(shortName(pkg), Protocol.MEDIA_KIND_MUSIC, 10, 10);
    }

    /**
     * Selects the active session for the watch controller:
     * 1) Any actively PLAYING session always wins (never disrupts an active podcast/audiobook).
     * 2) Among non-playing music sessions, prefers {@code preferredMusicPkg} (default AUXIO).
     * 3) Otherwise picks the most recently updated paused/active session.
     */
    public static SessionSnapshot select(List<SessionSnapshot> sessions, String preferredMusicPkg) {
        if (sessions == null || sessions.isEmpty()) return null;
        String preferred = (preferredMusicPkg == null || preferredMusicPkg.isEmpty())
                ? PKG_AUXIO
                : preferredMusicPkg.toLowerCase(Locale.ROOT);

        // Rule 1: actively playing session always wins (podcast/audiobook or music).
        SessionSnapshot bestPlaying = null;
        for (SessionSnapshot s : sessions) {
            if (s == null) continue;
            if (s.playbackState == Protocol.MEDIA_STATE_PLAYING) {
                if (bestPlaying == null || s.lastUpdatedMs > bestPlaying.lastUpdatedMs) {
                    bestPlaying = s;
                }
            }
        }
        if (bestPlaying != null) return bestPlaying;

        // Rule 2: if a podcast/audiobook is paused and more recent, or AUXIO is present among idle music.
        SessionSnapshot best = null;
        int bestScore = Integer.MIN_VALUE;
        for (SessionSnapshot s : sessions) {
            if (s == null) continue;
            AppProfile prof = profileForPackage(s.packageName);
            int score = 0;
            if (s.playbackState == Protocol.MEDIA_STATE_PAUSED) score += 20;
            if (prof.mediaKind == Protocol.MEDIA_KIND_MUSIC
                    && s.packageName.toLowerCase(Locale.ROOT).startsWith(preferred)) {
                score += 15; // Prefer AUXIO among idle/paused music sessions.
            }
            if (best == null || score > bestScore
                    || (score == bestScore && s.lastUpdatedMs > best.lastUpdatedMs)) {
                best = s;
                bestScore = score;
            }
        }
        return best;
    }

    /** Maps Android PlaybackState actions strictly into Protocol MEDIA_CAP_* bits. */
    public static int mapCapabilities(long actionsMask, boolean volumeAdjustable) {
        int caps = 0;
        if ((actionsMask & (ACTION_PLAY | ACTION_PLAY_PAUSE)) != 0) caps |= Protocol.MEDIA_CAP_PLAY;
        if ((actionsMask & (ACTION_PAUSE | ACTION_PLAY_PAUSE)) != 0) caps |= Protocol.MEDIA_CAP_PAUSE;
        if ((actionsMask & ACTION_SKIP_TO_NEXT) != 0) caps |= Protocol.MEDIA_CAP_NEXT;
        if ((actionsMask & ACTION_SKIP_TO_PREVIOUS) != 0) caps |= Protocol.MEDIA_CAP_PREV;
        if ((actionsMask & ACTION_SEEK_TO) != 0) caps |= Protocol.MEDIA_CAP_SEEK;
        if ((actionsMask & (ACTION_FAST_FORWARD | ACTION_REWIND | ACTION_SEEK_TO)) != 0) {
            caps |= Protocol.MEDIA_CAP_SKIP;
        }
        if ((actionsMask & ACTION_SET_PLAYBACK_SPEED) != 0) caps |= Protocol.MEDIA_CAP_SPEED;
        if (volumeAdjustable) caps |= Protocol.MEDIA_CAP_VOLUME;
        return caps;
    }

    public static byte[] encodeSnapshot(int seq, SessionSnapshot s, boolean volumeAdjustable) {
        if (s == null) {
            return Protocol.encodeMediaState(seq, Protocol.MEDIA_STATE_STOPPED,
                    Protocol.MEDIA_KIND_MUSIC, 0, 0, 0, 100, "", "", "", "");
        }
        AppProfile prof = profileForPackage(s.packageName);
        int caps = mapCapabilities(s.actionsMask, volumeAdjustable);
        return Protocol.encodeMediaState(
                seq,
                s.playbackState,
                prof.mediaKind,
                caps,
                s.positionSec,
                s.durationSec,
                s.speedX100,
                prof.label,
                s.title,
                s.artist,
                s.album);
    }

    private static String shortName(String pkg) {
        int dot = pkg.lastIndexOf('.');
        String raw = dot >= 0 && dot + 1 < pkg.length() ? pkg.substring(dot + 1) : pkg;
        if (raw.isEmpty()) return "Media";
        return Character.toUpperCase(raw.charAt(0)) + raw.substring(1);
    }
}
