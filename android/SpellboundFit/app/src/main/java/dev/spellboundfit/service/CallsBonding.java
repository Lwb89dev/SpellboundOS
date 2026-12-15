package dev.spellboundfit.service;

import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothDevice;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.os.Build;
import android.os.Handler;

import java.util.function.Consumer;

/**
 * Bonds the phone with the watch over Bluetooth Classic, for calls on the
 * watch (the hands-free profile). The watch already talks to the app over
 * Bluetooth LE at the same address, and while that link is up Android would
 * pair over LE: so the app drops it, finds the watch by an inquiry (which
 * tells Android the watch also speaks Classic), bonds, then reconnects.
 * The watch has opened its pairing window for 3 minutes before this starts.
 * Both screens then show the same 6-digit number, to be confirmed on both.
 *
 * Main thread only.
 */
final class CallsBonding {
    private static final long TIMEOUT_MS = 90_000;

    private final Context context;
    private final Handler main;
    private final BluetoothAdapter adapter;
    private final String address;
    private final Consumer<String> status;
    private final Runnable done;
    private boolean found;
    private boolean bonding;
    private boolean finished;

    private final Runnable timeout = () -> finish("Tempo scaduto: l’orologio non è stato trovato");

    private final BroadcastReceiver receiver = new BroadcastReceiver() {
        @Override
        public void onReceive(Context c, Intent intent) {
            BluetoothDevice device = intent.getParcelableExtra(BluetoothDevice.EXTRA_DEVICE);
            String action = intent.getAction();
            try {
                if (BluetoothAdapter.ACTION_DISCOVERY_FINISHED.equals(action)) {
                    if (!found && !finished) finish("Orologio non trovato: è acceso e con «Chiamate sul watch» attivo?");
                    return;
                }
                if (device == null || !address.equalsIgnoreCase(device.getAddress())) return;
                if (BluetoothDevice.ACTION_FOUND.equals(action) && !found) {
                    found = true;
                    adapter.cancelDiscovery();
                    status.accept("Orologio trovato: conferma lo stesso numero su telefono e orologio");
                    bonding = device.createBond();
                    if (!bonding) finish("Il telefono non ha avviato l’associazione");
                } else if (BluetoothDevice.ACTION_BOND_STATE_CHANGED.equals(action)) {
                    int state = intent.getIntExtra(BluetoothDevice.EXTRA_BOND_STATE, BluetoothDevice.BOND_NONE);
                    if (state == BluetoothDevice.BOND_BONDED) {
                        finish("Associato per le chiamate");
                    } else if (state == BluetoothDevice.BOND_NONE && bonding) {
                        finish("Associazione per le chiamate non riuscita");
                    }
                }
            } catch (SecurityException error) {
                finish("Autorizzazione Bluetooth mancante");
            }
        }
    };

    CallsBonding(Context context, Handler main, BluetoothAdapter adapter, String address,
                 Consumer<String> status, Runnable done) {
        this.context = context;
        this.main = main;
        this.adapter = adapter;
        this.address = address;
        this.status = status;
        this.done = done;
    }

    void start() {
        try {
            BluetoothDevice device = adapter.getRemoteDevice(address);
            if (device.getBondState() == BluetoothDevice.BOND_BONDED) {
                finished = true;
                status.accept("Già associato per le chiamate");
                done.run();
                return;
            }
            IntentFilter filter = new IntentFilter();
            filter.addAction(BluetoothDevice.ACTION_FOUND);
            filter.addAction(BluetoothDevice.ACTION_BOND_STATE_CHANGED);
            filter.addAction(BluetoothAdapter.ACTION_DISCOVERY_FINISHED);
            if (Build.VERSION.SDK_INT >= 33) {
                context.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED);
            } else {
                context.registerReceiver(receiver, filter);
            }
            main.postDelayed(timeout, TIMEOUT_MS);
            status.accept("Cerco l’orologio…");
            if (!adapter.startDiscovery()) finish("La ricerca Bluetooth non è partita");
        } catch (SecurityException | IllegalArgumentException error) {
            finish("Autorizzazione Bluetooth mancante");
        }
    }

    void cancel() {
        finish(null);
    }

    private void finish(String message) {
        if (finished) return;
        finished = true;
        main.removeCallbacks(timeout);
        try {
            adapter.cancelDiscovery();
        } catch (SecurityException ignored) {
            // nothing to stop
        }
        try {
            context.unregisterReceiver(receiver);
        } catch (IllegalArgumentException ignored) {
            // never registered
        }
        if (message != null) status.accept(message);
        done.run();
    }
}
