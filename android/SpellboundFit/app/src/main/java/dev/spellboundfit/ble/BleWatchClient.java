package dev.spellboundfit.ble;

import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothGatt;
import android.bluetooth.BluetoothGattCallback;
import android.bluetooth.BluetoothGattCharacteristic;
import android.bluetooth.BluetoothGattDescriptor;
import android.bluetooth.BluetoothGattService;
import android.bluetooth.BluetoothProfile;
import android.bluetooth.BluetoothStatusCodes;
import android.content.Context;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import dev.spellboundfit.protocol.PairingHandshake;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.protocol.Records;
import dev.spellboundfit.protocol.SecureLink;
import java.util.ArrayDeque;
import java.util.Arrays;
import java.util.Collections;
import java.util.Deque;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicInteger;

/** App-level link over the Spellbound GATT service and the legacy UART service. */
public final class BleWatchClient {
    public static final UUID SERVICE_UUID = UUID.fromString("8d53a401-52c0-4b71-9e2f-aee7cfde4800");
    private static final UUID WRITE_UUID = UUID.fromString("8d53a402-52c0-4b71-9e2f-aee7cfde4800");
    private static final UUID NOTIFY_UUID = UUID.fromString("8d53a403-52c0-4b71-9e2f-aee7cfde4800");
    private static final UUID LEGACY_SERVICE = UUID.fromString("6e400001-b5a3-f393-e0a9-e50e24dcca9e");
    private static final UUID LEGACY_WRITE = UUID.fromString("6e400002-b5a3-f393-e0a9-e50e24dcca9e");
    private static final UUID LEGACY_NOTIFY = UUID.fromString("6e400003-b5a3-f393-e0a9-e50e24dcca9e");
    private static final UUID CCCD = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb");
    private static final int MAX_CHUNKS = 128;

    public enum State { IDLE, CONNECTING, AUTHENTICATING, READY, FAILED }

    public interface Listener {
        void onConnectionChanged(State state);
        void onTelemetry(Protocol.Telemetry telemetry);
        void onDeviceStatus(int seq, Protocol.DeviceStatus status);
        void onReply(int seq, boolean accepted);
        void onChunkAck(int seq, Protocol.ChunkAck ack);
        void onNotifyAction(Protocol.NotifyActionEvent event);
        default void onMediaCommand(Protocol.MediaCommandEvent event) {}
        default void onHealthRecords(int seq, Protocol.HealthBatch batch) {}
        default void onAppEntry(int seq, Protocol.AppEntry entry) {}
        default void onNavMapWant(Protocol.NavMapWant want) {}
        default void onWorkoutStatsWant(boolean on) {}
        default void onWorkoutCmd(int cmd) {}
        default void onVoiceStart(Protocol.VoiceStart start) {}
        default void onVoiceData(Protocol.VoiceData data) {}
        default void onVoiceEnd(long session, int reason) {}
        default void onCardInfo(int seq, Protocol.CardInfo info) {}
        default void onUpdateInfo(int seq, Protocol.UpdateInfo info) {}
        default void onUpdateAck(int seq, long next) {}
    }

    /** What the pairing screen needs to hear. Callbacks arrive on a Bluetooth or main-looper thread. */
    public interface PairingListener {
        /** Both screens must now show this number; call confirmPairing() or rejectPairing(). */
        void onPairingCode(String code);

        /** The watch and the phone made this 32-byte key together. The caller owns the array. */
        void onPaired(byte[] psk);

        /** The attempt ended without a key: one of PairingHandshake.ABORT_* or FAILED_LINK. */
        void onPairingFailed(int reason);
    }

    /** The Bluetooth link dropped, or the watch could not be reached, during pairing. */
    public static final int FAILED_LINK = 100;
    private static final long PAIRING_TIMEOUT_MS = 135_000L;

    private final SecureLink secureLink;
    private final Records records = new Records();
    private final Handler timer = new Handler(Looper.getMainLooper());
    /** One write to the characteristic; a quick one is not answered by the watch, only by the radio. */
    private record Write(byte[] bytes, boolean quick) {}

    private final Deque<Write> writes = new ArrayDeque<>();
    private final AtomicInteger seqCounter = new AtomicInteger();
    private Listener listener;
    private PairingListener pairingListener;
    private PairingHandshake handshake;
    private boolean pairing;
    private BluetoothGatt gatt;
    private BluetoothGattCharacteristic output;
    private UUID input;
    private boolean legacy;
    private boolean writing;
    /** The services were asked for: Android may report one MTU change twice. */
    private boolean discovering;
    private int chunkSize = 20;
    private int handshakePing = -1;
    private State state = State.IDLE;

    private final Runnable connectionTimeout = this::fail;
    private final Runnable writeTimeout = this::fail;
    private final Runnable pairingTimeout = () -> endPairing(PairingHandshake.ABORT_TIMEOUT, true);

    public BleWatchClient(byte[] psk) {
        secureLink = new SecureLink(psk);
    }

    /**
     * A client that does not talk to a paired watch but pairs with one: the watch shows a six-digit
     * number, the phone shows the same, and the owner confirms. No key is needed beforehand.
     */
    public static BleWatchClient forPairing(PairingListener listener) {
        BleWatchClient client = new BleWatchClient(new byte[32]);
        client.pairing = true;
        client.pairingListener = listener;
        client.handshake = new PairingHandshake();
        return client;
    }

    /** The owner says the number on the watch is the same: the phone proves it and waits for the watch. */
    public synchronized boolean confirmPairing() {
        if (!pairing || handshake == null) return false;
        try {
            return enqueue(handshake.confirm());
        } catch (IllegalStateException error) {
            endPairing(PairingHandshake.ABORT_INVALID, true);
            return false;
        }
    }

    /** The owner says the numbers differ, or gives up. */
    public synchronized void rejectPairing() {
        endPairing(PairingHandshake.ABORT_REJECTED, true);
    }

    private void endPairing(int reason, boolean tellWatch) {
        synchronized (this) {
            if (!pairing || handshake == null) return;
            PairingListener to = pairingListener;
            if (tellWatch) enqueue(PairingHandshake.abort(reason == FAILED_LINK ? PairingHandshake.ABORT_TIMEOUT : reason));
            handshake.wipe();
            handshake = null;
            timer.removeCallbacks(pairingTimeout);
            if (to != null) to.onPairingFailed(reason);
        }
    }

    private void onPairingPacket(byte[] packet) {
        timer.removeCallbacks(connectionTimeout); // the watch answered: the link is alive, the pairing timer takes over
        int abort = PairingHandshake.abortReason(packet);
        if (abort != 0) {
            endPairing(abort, false);
            return;
        }
        if (handshake == null) return;
        try {
            switch (packet[0]) {
                case PairingHandshake.MSG_COMMIT:
                    if (!enqueue(handshake.onCommit(packet))) endPairing(FAILED_LINK, false);
                    break;
                case PairingHandshake.MSG_REVEAL:
                    handshake.onReveal(packet);
                    if (pairingListener != null) pairingListener.onPairingCode(handshake.code());
                    break;
                case PairingHandshake.MSG_DONE: {
                    byte[] psk = handshake.onDone(packet);
                    handshake.wipe();
                    handshake = null;
                    timer.removeCallbacks(pairingTimeout);
                    if (pairingListener != null) pairingListener.onPaired(psk);
                    break;
                }
                default:
                    endPairing(PairingHandshake.ABORT_INVALID, true);
            }
        } catch (IllegalArgumentException | IllegalStateException | SecurityException error) {
            endPairing(PairingHandshake.ABORT_INVALID, true);
        }
    }

    public synchronized void setListener(Listener listener) {
        this.listener = listener;
        if (listener != null) listener.onConnectionChanged(state);
    }

    public int nextSeq() {
        return seqCounter.incrementAndGet() & 0xFFFF;
    }

    public synchronized int getProtocolVersion() {
        return secureLink.getProtocolVersion();
    }

    public synchronized void connect(Context context, BluetoothDevice device) {
        clear();
        setState(State.CONNECTING);
        try {
            gatt = device.connectGatt(context.getApplicationContext(), false, callbacks, BluetoothDevice.TRANSPORT_LE);
            if (gatt == null) {
                fail();
            } else {
                timer.postDelayed(connectionTimeout, 20000);
                if (pairing) timer.postDelayed(pairingTimeout, PAIRING_TIMEOUT_MS);
            }
        } catch (IllegalArgumentException | SecurityException error) {
            fail();
        }
    }

    public synchronized void disconnect() {
        if (pairing && handshake != null) {
            handshake.wipe();
            handshake = null;
        }
        timer.removeCallbacks(pairingTimeout);
        clear();
        setState(State.IDLE);
    }

    public synchronized boolean sendFrame(byte[] frame) {
        if (state != State.READY || frame.length > Protocol.HEADER_LEN + Protocol.MAX_PAYLOAD + Protocol.CRC_LEN) {
            return false;
        }
        return enqueue(secureLink.encrypt(frame));
    }

    /**
     * Sends a frame without waiting for the watch's answer to each write: several fit in one radio exchange.
     * For long transfers, which check by themselves what arrived.
     */
    public synchronized boolean sendQuick(byte[] frame) {
        if (state != State.READY || output == null) return false;
        boolean can = !legacy && (output.getProperties() & BluetoothGattCharacteristic.PROPERTY_WRITE_NO_RESPONSE) != 0;
        return enqueue(secureLink.encrypt(frame), can);
    }

    /** How many more writes the queue takes. */
    public synchronized int room() {
        return MAX_CHUNKS - writes.size();
    }

    /** A fast link costs both batteries: only while something long is being sent. */
    public synchronized void setFast(boolean fast) {
        if (gatt == null) return;
        try {
            gatt.requestConnectionPriority(fast ? BluetoothGatt.CONNECTION_PRIORITY_HIGH
                    : BluetoothGatt.CONNECTION_PRIORITY_BALANCED);
            if (fast) {
                gatt.setPreferredPhy(BluetoothDevice.PHY_LE_2M_MASK, BluetoothDevice.PHY_LE_2M_MASK,
                        BluetoothDevice.PHY_OPTION_NO_PREFERRED);
            }
        } catch (SecurityException ignored) {
            // Without the permission the link is about to close anyway.
        }
    }

    private synchronized void fail() {
        clear();
        setState(State.FAILED);
        if (pairing && handshake != null) endPairing(FAILED_LINK, false);
    }

    private void clear() {
        timer.removeCallbacks(connectionTimeout);
        timer.removeCallbacks(writeTimeout);
        if (gatt != null) {
            BluetoothGatt closing = gatt;
            gatt = null;
            try {
                closing.close();
            } catch (SecurityException ignored) {
                // Permission can be revoked while the channel is in use.
            }
        }
        output = null;
        input = null;
        legacy = false;
        chunkSize = 20;
        handshakePing = -1;
        writing = false;
        discovering = false;
        writes.clear();
        records.reset();
        secureLink.reset();
    }

    private void setState(State newState) {
        state = newState;
        if (listener != null) listener.onConnectionChanged(state);
    }

    private boolean enqueue(byte[] packet) {
        return enqueue(packet, false);
    }

    private boolean enqueue(byte[] packet, boolean quick) {
        if (output == null) return false;
        byte[] wire = legacy ? packet : Records.encode(packet);
        if (legacy && wire.length > chunkSize) return false;
        int chunks = (wire.length + chunkSize - 1) / chunkSize;
        if (writes.size() + chunks > MAX_CHUNKS) return false;
        for (int i = 0; i < wire.length; i += chunkSize) {
            writes.add(new Write(Arrays.copyOfRange(wire, i, Math.min(i + chunkSize, wire.length)), quick));
        }
        return startWrite();
    }

    private boolean startWrite() {
        if (writing || writes.isEmpty()) return true;
        byte[] chunk = writes.peek().bytes;
        int type = writes.peek().quick ? BluetoothGattCharacteristic.WRITE_TYPE_NO_RESPONSE
                : BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT;
        try {
            boolean accepted;
            if (Build.VERSION.SDK_INT >= 33) {
                accepted = gatt.writeCharacteristic(output, chunk, type)
                        == BluetoothStatusCodes.SUCCESS;
            } else {
                output.setWriteType(type);
                accepted = output.setValue(chunk) && gatt.writeCharacteristic(output);
            }
            if (accepted) {
                writing = true;
                timer.postDelayed(writeTimeout, 8000);
                return true;
            }
        } catch (SecurityException ignored) {
            // The connection must be reopened after a permission change.
        }
        fail();
        return false;
    }

    private synchronized void receive(BluetoothGatt source, UUID characteristic, byte[] bytes) {
        if (gatt != source || !characteristic.equals(input) || bytes == null || bytes.length == 0) return;
        try {
            for (byte[] packet : legacy ? Collections.singletonList(bytes) : records.feed(bytes)) {
                if (pairing) {
                    onPairingPacket(packet);
                    continue;
                }
                if (!secureLink.isEstablished()) {
                    secureLink.finishHandshake(packet);
                    handshakePing = nextSeq();
                    if (!enqueue(secureLink.encrypt(Protocol.encodePing(handshakePing)))) {
                        fail();
                        return;
                    }
                    continue;
                }
                byte[] plain = secureLink.decrypt(packet);
                List<Protocol.Frame> frames = new Protocol.StreamDecoder().feed(plain);
                if (frames.size() != 1 || plain.length != Protocol.HEADER_LEN + frames.get(0).payload.length + Protocol.CRC_LEN) {
                    fail();
                    return;
                }
                Protocol.Frame frame = frames.get(0);
                if (state == State.AUTHENTICATING) {
                    if (frame.type != Protocol.MSG_PONG || frame.seq != handshakePing || frame.payload.length != 0) {
                        fail();
                        return;
                    }
                    timer.removeCallbacks(connectionTimeout);
                    setState(State.READY);
                } else if (listener != null) {
                    switch (frame.type) {
                        case Protocol.MSG_TELEMETRY:
                            listener.onTelemetry(Protocol.decodeTelemetry(frame.payload));
                            break;
                        case Protocol.MSG_DEVICE_STATUS:
                            listener.onDeviceStatus(frame.seq, Protocol.decodeDeviceStatus(frame.payload));
                            break;
                        case Protocol.MSG_ACK:
                        case Protocol.MSG_NACK:
                            listener.onReply(frame.seq, frame.type == Protocol.MSG_ACK);
                            if (frame.type == Protocol.MSG_NACK && frame.payload.length == 14) {
                                listener.onDeviceStatus(frame.seq, Protocol.decodeDeviceStatus(frame.payload));
                            }
                            break;
                        case Protocol.MSG_CHUNK_ACK:
                            listener.onChunkAck(frame.seq, Protocol.decodeChunkAck(frame.payload));
                            break;
                        case Protocol.MSG_NOTIFY_ACTION:
                            listener.onNotifyAction(Protocol.decodeNotifyAction(frame.payload));
                            break;
                        case Protocol.MSG_NOTIFY_REPLY:
                            listener.onNotifyAction(Protocol.decodeNotifyReply(frame.payload));
                            break;
                        case Protocol.MSG_MEDIA_CMD:
                            listener.onMediaCommand(Protocol.decodeMediaCommand(frame.payload));
                            break;
                        case Protocol.MSG_HEALTH_RECORDS:
                            listener.onHealthRecords(frame.seq, Protocol.decodeHealthRecords(frame.payload));
                            break;
                        case Protocol.MSG_APPS_ENTRY:
                            listener.onAppEntry(frame.seq, Protocol.decodeAppEntry(frame.payload));
                            break;
                        case Protocol.MSG_CARD_INFO:
                            listener.onCardInfo(frame.seq, Protocol.decodeCardInfo(frame.payload));
                            break;
                        case Protocol.MSG_UPDATE_INFO:
                            listener.onUpdateInfo(frame.seq, Protocol.decodeUpdateInfo(frame.payload));
                            break;
                        case Protocol.MSG_UPDATE_ACK:
                            listener.onUpdateAck(frame.seq, Protocol.decodeUpdateAck(frame.payload));
                            break;
                        case Protocol.MSG_NAV_MAP_WANT:
                            listener.onNavMapWant(Protocol.decodeNavMapWant(frame.payload));
                            break;
                        case Protocol.MSG_WORKOUT_STATS_WANT:
                            listener.onWorkoutStatsWant(Protocol.decodeWorkoutStatsWant(frame.payload));
                            break;
                        case Protocol.MSG_WORKOUT_CMD:
                            listener.onWorkoutCmd(Protocol.decodeWorkoutCmd(frame.payload));
                            break;
                        case Protocol.MSG_VOICE_START:
                            listener.onVoiceStart(Protocol.decodeVoiceStart(frame.payload));
                            break;
                        case Protocol.MSG_VOICE_DATA:
                            listener.onVoiceData(Protocol.decodeVoiceData(frame.payload));
                            break;
                        case Protocol.MSG_VOICE_END: {
                            long[] end = Protocol.decodeVoiceEnd(frame.payload);
                            listener.onVoiceEnd(end[0], (int) end[1]);
                            break;
                        }
                        default:
                            break;
                    }
                }
            }
        } catch (IllegalArgumentException | SecurityException error) {
            fail();
        }
    }

    private boolean subscribe(BluetoothGatt source) {
        BluetoothGattService service = source.getService(SERVICE_UUID);
        legacy = service == null;
        if (legacy) service = source.getService(LEGACY_SERVICE);
        if (service == null || (legacy && chunkSize < 49)) return false;
        output = service.getCharacteristic(legacy ? LEGACY_WRITE : WRITE_UUID);
        input = legacy ? LEGACY_NOTIFY : NOTIFY_UUID;
        BluetoothGattCharacteristic receive = service.getCharacteristic(input);
        if (output == null || receive == null || !source.setCharacteristicNotification(receive, true)) return false;
        BluetoothGattDescriptor descriptor = receive.getDescriptor(CCCD);
        if (descriptor == null) return false;
        byte[] enable = BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE;
        if (Build.VERSION.SDK_INT >= 33) {
            return source.writeDescriptor(descriptor, enable) == BluetoothStatusCodes.SUCCESS;
        }
        return descriptor.setValue(enable) && source.writeDescriptor(descriptor);
    }

    private final BluetoothGattCallback callbacks = new BluetoothGattCallback() {
        @Override
        public void onConnectionStateChange(BluetoothGatt source, int status, int newState) {
            synchronized (BleWatchClient.this) {
                if (gatt != source) return;
                if (status != BluetoothGatt.GATT_SUCCESS || newState == BluetoothProfile.STATE_DISCONNECTED) {
                    fail();
                } else if (newState == BluetoothProfile.STATE_CONNECTED) {
                    setState(State.AUTHENTICATING);
                    try {
                        if (!source.requestMtu(247) && !source.discoverServices()) fail();
                    } catch (SecurityException error) {
                        fail();
                    }
                }
            }
        }

        @Override
        public void onMtuChanged(BluetoothGatt source, int mtu, int status) {
            synchronized (BleWatchClient.this) {
                if (gatt != source || state != State.AUTHENTICATING || discovering) return;
                discovering = true;
                if (status == BluetoothGatt.GATT_SUCCESS) chunkSize = Math.max(20, Math.min(512, mtu - 3));
                try {
                    if (!source.discoverServices()) fail();
                } catch (SecurityException error) {
                    fail();
                }
            }
        }

        @Override
        public void onServicesDiscovered(BluetoothGatt source, int status) {
            synchronized (BleWatchClient.this) {
                if (gatt != source) return;
                try {
                    if (status != BluetoothGatt.GATT_SUCCESS || !subscribe(source)) fail();
                } catch (SecurityException error) {
                    fail();
                }
            }
        }

        @Override
        public void onDescriptorWrite(BluetoothGatt source, BluetoothGattDescriptor descriptor, int status) {
            synchronized (BleWatchClient.this) {
                if (gatt != source || !CCCD.equals(descriptor.getUuid())) return;
                if (pairing) {
                    // The pairing messages only exist on the Spellbound service, not on the legacy UART.
                    if (legacy || status != BluetoothGatt.GATT_SUCCESS || handshake == null
                            || !enqueue(handshake.request())) fail();
                    return;
                }
                byte[] hello = legacy ? secureLink.buildHello(null) : secureLink.buildHelloV3(null);
                if (status != BluetoothGatt.GATT_SUCCESS || !enqueue(hello)) fail();
            }
        }

        @Override
        public void onCharacteristicWrite(BluetoothGatt source, BluetoothGattCharacteristic characteristic, int status) {
            synchronized (BleWatchClient.this) {
                if (gatt != source || !writing || !characteristic.getUuid().equals(output.getUuid())) return;
                timer.removeCallbacks(writeTimeout);
                if (status != BluetoothGatt.GATT_SUCCESS) {
                    fail();
                    return;
                }
                writes.remove();
                writing = false;
                startWrite();
            }
        }

        @Override
        public void onCharacteristicChanged(BluetoothGatt source, BluetoothGattCharacteristic characteristic) {
            receive(source, characteristic.getUuid(), characteristic.getValue());
        }

        @Override
        public void onCharacteristicChanged(BluetoothGatt source, BluetoothGattCharacteristic characteristic, byte[] value) {
            receive(source, characteristic.getUuid(), value);
        }
    };
}
