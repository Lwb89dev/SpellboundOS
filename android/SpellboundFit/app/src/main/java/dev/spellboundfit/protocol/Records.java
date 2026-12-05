package dev.spellboundfit.protocol;

import java.util.ArrayList;
import java.util.List;

/** Length-delimited secure packets over arbitrarily sized GATT fragments. */
public final class Records {
    public static final int MAX_PACKET = Protocol.HEADER_LEN + Protocol.MAX_PAYLOAD + Protocol.CRC_LEN + 25;

    private final byte[] pending = new byte[2 + MAX_PACKET];
    private int used;
    private int length;

    public static byte[] encode(byte[] packet) {
        checkLength(packet.length);
        byte[] out = new byte[2 + packet.length];
        out[0] = (byte) packet.length;
        out[1] = (byte) (packet.length >>> 8);
        System.arraycopy(packet, 0, out, 2, packet.length);
        return out;
    }

    public List<byte[]> feed(byte[] fragment) {
        List<byte[]> packets = new ArrayList<>();
        for (byte value : fragment) {
            pending[used++] = value;
            if (used == 2) {
                length = (pending[0] & 0xFF) | ((pending[1] & 0xFF) << 8);
                checkLength(length);
            } else if (used > 2 && used == length + 2) {
                byte[] packet = new byte[length];
                System.arraycopy(pending, 2, packet, 0, length);
                packets.add(packet);
                reset();
            }
        }
        return packets;
    }

    public void reset() {
        used = length = 0;
    }

    private static void checkLength(int length) {
        if (length < 1 || length > MAX_PACKET) {
            throw new IllegalArgumentException("Invalid BLE packet length");
        }
    }
}
