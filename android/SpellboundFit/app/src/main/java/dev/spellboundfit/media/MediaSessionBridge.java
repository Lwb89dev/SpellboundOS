package dev.spellboundfit.media;

import android.content.ComponentName;
import android.content.Context;
import android.media.AudioManager;
import android.media.MediaMetadata;
import android.media.session.MediaController;
import android.media.session.MediaSessionManager;
import android.media.session.PlaybackState;
import android.os.Build;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.service.WatchNotificationListener;
import java.util.ArrayList;
import java.util.List;

/**
 * Android MediaSessionManager bridge (Mode A: smartphone media controller).
 *
 * <p>Uses standard AOSP MediaSession APIs with zero Google Play Services dependencies.
 * Never fabricates controls unsupported by the active session and never initiates
 * Lightning/Bitcoin payments from watch commands.
 */
public final class MediaSessionBridge {
    private MediaSessionBridge() {
    }

    public static MediaSessionSelector.SessionSnapshot queryActiveSnapshot(
            Context context, String preferredMusicPkg) {
        List<MediaController> controllers = activeControllers(context);
        if (controllers.isEmpty()) return null;
        List<MediaSessionSelector.SessionSnapshot> snaps = new ArrayList<>(controllers.size());
        for (MediaController ctrl : controllers) {
            snaps.add(toSnapshot(ctrl));
        }
        return MediaSessionSelector.select(snaps, preferredMusicPkg);
    }

    public static boolean dispatchCommand(
            Context context, Protocol.MediaCommandEvent cmd, String preferredMusicPkg) {
        if (context == null || cmd == null) return false;
        if (cmd.command == Protocol.MEDIA_CMD_VOL_UP || cmd.command == Protocol.MEDIA_CMD_VOL_DOWN) {
            AudioManager am = context.getSystemService(AudioManager.class);
            if (am == null) return false;
            int dir = cmd.command == Protocol.MEDIA_CMD_VOL_UP
                    ? AudioManager.ADJUST_RAISE : AudioManager.ADJUST_LOWER;
            am.adjustStreamVolume(AudioManager.STREAM_MUSIC, dir, 0);
            return true;
        }
        List<MediaController> controllers = activeControllers(context);
        if (controllers.isEmpty()) return false;
        List<MediaSessionSelector.SessionSnapshot> snaps = new ArrayList<>(controllers.size());
        for (MediaController ctrl : controllers) {
            snaps.add(toSnapshot(ctrl));
        }
        MediaSessionSelector.SessionSnapshot chosen = MediaSessionSelector.select(snaps, preferredMusicPkg);
        if (chosen == null) return false;
        MediaController target = null;
        for (int i = 0; i < snaps.size(); i++) {
            if (snaps.get(i) == chosen) {
                target = controllers.get(i);
                break;
            }
        }
        if (target == null) return false;
        MediaController.TransportControls tc = target.getTransportControls();
        MediaSessionSelector.AppProfile prof = MediaSessionSelector.profileForPackage(chosen.packageName);
        switch (cmd.command) {
            case Protocol.MEDIA_CMD_PLAY:
                tc.play();
                return true;
            case Protocol.MEDIA_CMD_PAUSE:
                tc.pause();
                return true;
            case Protocol.MEDIA_CMD_TOGGLE:
                if (chosen.playbackState == Protocol.MEDIA_STATE_PLAYING) tc.pause();
                else tc.play();
                return true;
            case Protocol.MEDIA_CMD_NEXT:
                tc.skipToNext();
                return true;
            case Protocol.MEDIA_CMD_PREV:
                tc.skipToPrevious();
                return true;
            case Protocol.MEDIA_CMD_SKIP_BACK: {
                long delta = cmd.arg > 0 ? cmd.arg : prof.skipBackSec;
                long nextMs = Math.max(0L, (chosen.positionSec - delta) * 1000L);
                tc.seekTo(nextMs);
                return true;
            }
            case Protocol.MEDIA_CMD_SKIP_FWD: {
                long delta = cmd.arg > 0 ? cmd.arg : prof.skipFwdSec;
                long nextMs = (chosen.positionSec + delta) * 1000L;
                if (chosen.durationSec > 0) {
                    nextMs = Math.min(nextMs, chosen.durationSec * 1000L);
                }
                tc.seekTo(nextMs);
                return true;
            }
            case Protocol.MEDIA_CMD_SEEK_TO:
                if (cmd.arg >= 0) {
                    tc.seekTo(cmd.arg * 1000L);
                    return true;
                }
                return false;
            default:
                return false;
        }
    }

    private static List<MediaController> activeControllers(Context context) {
        if (context == null) return new ArrayList<>();
        MediaSessionManager mgr = context.getSystemService(MediaSessionManager.class);
        if (mgr == null) return new ArrayList<>();
        try {
            ComponentName listener = new ComponentName(context, WatchNotificationListener.class);
            List<MediaController> list = mgr.getActiveSessions(listener);
            return list == null ? new ArrayList<>() : list;
        } catch (SecurityException ignored) {
            return new ArrayList<>();
        }
    }

    private static MediaSessionSelector.SessionSnapshot toSnapshot(MediaController ctrl) {
        PlaybackState ps = ctrl.getPlaybackState();
        MediaMetadata mm = ctrl.getMetadata();
        int state = Protocol.MEDIA_STATE_STOPPED;
        long actions = 0L;
        long posSec = 0L;
        int speedX100 = 100;
        long updatedMs = 0L;
        if (ps != null) {
            int s = ps.getState();
            if (s == PlaybackState.STATE_PLAYING || s == PlaybackState.STATE_BUFFERING) {
                state = Protocol.MEDIA_STATE_PLAYING;
            } else if (s == PlaybackState.STATE_PAUSED) {
                state = Protocol.MEDIA_STATE_PAUSED;
            }
            actions = ps.getActions();
            posSec = Math.max(0L, ps.getPosition() / 1000L);
            float spd = ps.getPlaybackSpeed();
            if (spd > 0.2f && spd <= 4.0f) speedX100 = Math.round(spd * 100f);
            updatedMs = ps.getLastPositionUpdateTime();
        }
        long durSec = 0L;
        String title = "";
        String artist = "";
        String album = "";
        if (mm != null) {
            long durMs = mm.getLong(MediaMetadata.METADATA_KEY_DURATION);
            if (durMs > 0) durSec = durMs / 1000L;
            String t = mm.getString(MediaMetadata.METADATA_KEY_TITLE);
            String a = mm.getString(MediaMetadata.METADATA_KEY_ARTIST);
            String al = mm.getString(MediaMetadata.METADATA_KEY_ALBUM);
            if (t != null) title = t;
            if (a != null) artist = a;
            if (al != null) album = al;
        }
        if (Build.VERSION.SDK_INT >= 29 && speedX100 <= 0) {
            speedX100 = 100;
        }
        return new MediaSessionSelector.SessionSnapshot(
                ctrl.getPackageName(), state, actions, posSec, durSec, speedX100,
                title, artist, album, updatedMs);
    }
}
