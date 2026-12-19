package dev.spellboundfit.workout;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.os.Bundle;
import dev.spellboundfit.PairingStore;
import dev.spellboundfit.ble.BleWatchClient;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.service.CompanionForegroundService;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Set;

/**
 * Local IPC bridge allowing Kratos and RUNSTR on the same phone to check
 * SpellboundFit's watch connection status, trigger reconnect, and stream live
 * workout stats (avg speed, distance, calories) over the encrypted BLE link.
 *
 * Security & privacy boundary:
 * - Strict calling-package allowlist (Kratos + RUNSTR + SpellboundFit).
 * - Never exposes pairing keys, Bluetooth addresses, Nostr identity, or stored health logs.
 * - Never writes pushed workout telemetry to disk or network.
 */
public final class WatchLinkProvider extends ContentProvider {
    private static final Set<String> ALLOWED_CALLERS = new HashSet<>(Arrays.asList(
            "dev.spellboundfit",
            "dev.spellboundfit.kratos",
            "com.runstr",
            "app.runstr",
            "com.runstr.app",
            "com.anonymous.runstr"
    ));

    @Override
    public boolean onCreate() {
        return true;
    }

    private boolean isCallerAllowed() {
        String caller = getCallingPackage();
        return caller != null && ALLOWED_CALLERS.contains(caller);
    }

    @Override
    public Bundle call(String method, String arg, Bundle extras) {
        if (!isCallerAllowed() || method == null) {
            return null;
        }
        Context ctx = getContext();
        if (ctx == null) return null;

        switch (method) {
            case "status":
                return buildStatus(ctx);
            case "connect": {
                PairingStore store = new PairingStore(ctx);
                if (store.hasPairing() && CompanionForegroundService.currentState() != BleWatchClient.State.READY) {
                    CompanionForegroundService.startConnection(ctx);
                }
                return buildStatus(ctx);
            }
            case "push_stats": {
                Protocol.WorkoutStats stats = WorkoutTelemetryLink.parseBundle(extras, getCallingPackage());
                Bundle out = new Bundle();
                if (stats != null) {
                    CompanionForegroundService.pushExternalWorkoutStats(stats);
                    out.putBoolean("ok", true);
                    out.putBoolean("connected", CompanionForegroundService.currentState() == BleWatchClient.State.READY);
                } else {
                    out.putBoolean("ok", false);
                }
                return out;
            }
            case "clear_stats": {
                CompanionForegroundService.clearExternalWorkoutStats();
                Bundle out = new Bundle();
                out.putBoolean("ok", true);
                return out;
            }
            default:
                return null;
        }
    }

    private static Bundle buildStatus(Context ctx) {
        PairingStore store = new PairingStore(ctx);
        BleWatchClient.State state = CompanionForegroundService.currentState();
        Protocol.Telemetry telemetry = CompanionForegroundService.currentTelemetry();
        Bundle b = new Bundle();
        b.putBoolean("installed", true);
        b.putBoolean("paired", store.hasPairing());
        b.putBoolean("connected", state == BleWatchClient.State.READY);
        b.putString("state", state.name().toLowerCase(java.util.Locale.ROOT));
        b.putInt("protocol_version", CompanionForegroundService.protocolVersion());
        b.putInt("watch_battery", telemetry != null && telemetry.batteryPct <= 100 ? telemetry.batteryPct : -1);
        b.putInt("watch_hr", telemetry != null && telemetry.hrBpm > 0 && telemetry.hrBpm < 300 ? telemetry.hrBpm : -1);
        b.putBoolean("watch_app_active", CompanionForegroundService.isWorkoutWatchAppActive());
        return b;
    }

    @Override public Cursor query(Uri u, String[] p, String s, String[] a, String o) { return null; }
    @Override public String getType(Uri u) { return null; }
    @Override public Uri insert(Uri u, ContentValues v) { return null; }
    @Override public int delete(Uri u, String s, String[] a) { return 0; }
    @Override public int update(Uri u, ContentValues v, String s, String[] a) { return 0; }
}
