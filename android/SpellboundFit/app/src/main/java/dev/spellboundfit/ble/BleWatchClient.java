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
    }

    private final SecureLink secureLink;
    private final Records records = new Records();
    private final Handler timer = new Handler(Looper.getMainLooper());
    private final Deque<byte[]> writes = new ArrayDeque<>();
    private final AtomicInteger seqCounter = new AtomicInteger();
    private Listener listener;
    private BluetoothGatt gatt;
    private BluetoothGattCharacteristic output;
    private UUID input;
    private boolean legacy;
    private boolean writing;
    private int chunkSize = 20;
    private int handshakePing = -1;
    private State state = State.IDLE;

    private final Runnable connectionTimeout = this::fail;
    private final Runnable writeTimeout = this::fail;

    public BleWatchClient(byte[] psk) {
        secureLink = new SecureLink(psk);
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
            }
        } catch (IllegalArgumentException | SecurityException error) {
            fail();
        }
    }

    public synchronized void disconnect() {
        clear();
        setState(State.IDLE);
    }

    public synchronized boolean sendFrame(byte[] frame) {
        if (state != State.READY || frame.length > Protocol.HEADER_LEN + Protocol.MAX_PAYLOAD + Protocol.CRC_LEN) {
            return false;
        }
        return enqueue(secureLink.encrypt(frame));
    }

    private synchronized void fail() {
        clear();
        setState(State.FAILED);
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
        writes.clear();
        records.reset();
        secureLink.reset();
    }

    private void setState(State newState) {
        state = newState;
        if (listener != null) listener.onConnectionChanged(state);
    }

    private boolean enqueue(byte[] packet) {
        if (output == null) return false;
        byte[] wire = legacy ? packet : Records.encode(packet);
        if (legacy && wire.length > chunkSize) return false;
        int chunks = (wire.length + chunkSize - 1) / chunkSize;
        if (writes.size() + chunks > MAX_CHUNKS) return false;
        for (int i = 0; i < wire.length; i += chunkSize) {
            writes.add(Arrays.copyOfRange(wire, i, Math.min(i + chunkSize, wire.length)));
        }
        return startWrite();
    }

    private boolean startWrite() {
        if (writing || writes.isEmpty()) return true;
        byte[] chunk = writes.peek();
        try {
            boolean accepted;
            if (Build.VERSION.SDK_INT >= 33) {
                accepted = gatt.writeCharacteristic(output, chunk, BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT)
                        == BluetoothStatusCodes.SUCCESS;
            } else {
                output.setWriteType(BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT);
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
                        case Protocol.MSG_MEDIA_CMD:
                            listener.onMediaCommand(Protocol.decodeMediaCommand(frame.payload));
                            break;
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
                if (gatt != source || state != State.AUTHENTICATING || output != null) return;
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
                byte[] hello = legacy ? secureLink.buildHello(null) : secureLink.buildHelloV2(null, null);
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
