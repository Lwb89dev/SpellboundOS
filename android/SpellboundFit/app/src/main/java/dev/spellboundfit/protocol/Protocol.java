package dev.spellboundfit.protocol;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.zip.CRC32;

/**
 * SpellboundFit v1 binary framed link protocol (Android companion side).
 * Wire-compatible byte-for-byte with kernel/proto.c and companion/protocol.py.
 */
public final class Protocol {
    public static final byte MAGIC_0 = 0x53; // 'S'
    public static final byte MAGIC_1 = 0x42; // 'B'
    public static final int VERSION = 1;
    public static final int HEADER_LEN = 8;
    public static final int CRC_LEN = 4;
    public static final int MAX_PAYLOAD = 256;

    public static final int MSG_PING = 0x01;
    public static final int MSG_PONG = 0x02;
    public static final int MSG_ACK = 0x03;
    public static final int MSG_NACK = 0x04;
    public static final int MSG_TIME_SYNC = 0x10;
    public static final int MSG_NOTIFY_POST = 0x20;

    /** Nostr notification categories; mirror kernel/notify.h enum notify_category. */
    public static final int NOTIFY_CAT_GENERIC = 0;
    public static final int NOTIFY_CAT_COMMENT = 1;
    public static final int NOTIFY_CAT_LIKE = 2;
    public static final int NOTIFY_CAT_ZAP = 3;
    public static final int MSG_NOTIFY_DISMISS = 0x21;
    public static final int MSG_NOTIFY_ACTION = 0x22;
    public static final int MSG_NAV_UPDATE = 0x30;
    public static final int MSG_NAV_CLEAR = 0x31;
    public static final int MSG_CALL_STATE = 0x40;
    public static final int MSG_TELEMETRY = 0x50;
    public static final int MSG_MEDIA_STATE = 0x52;
    public static final int MSG_MEDIA_CMD = 0x53;
    /** Phone asks for health records from a number on; the watch answers MSG_HEALTH_RECORDS. */
    public static final int MSG_HEALTH_QUERY = 0x54;
    public static final int MSG_HEALTH_RECORDS = 0x55;
    public static final int HEALTH_KIND_HEART_RATE = 1;
    public static final int HEALTH_KIND_STEPS = 2;
    public static final int MSG_DEVICE_QUERY = 0x60;
    public static final int MSG_DEVICE_SET = 0x61;
    public static final int MSG_DEVICE_STATUS = 0x62;
    public static final int MSG_CHUNK = 0x70;
    public static final int MSG_CHUNK_ACK = 0x71;
    public static final int CHUNK_HEADER_LEN = 11;
    public static final int MAX_CHUNK_DATA = MAX_PAYLOAD - CHUNK_HEADER_LEN;
    public static final int FEATURE_HEART_RATE = 1;
    public static final int FEATURE_STEPS = 2;
    public static final int FEATURE_GNSS = 4;
    public static final int FEATURE_AUTO_BRIGHTNESS = 8;
    public static final int CAPABILITY_WATCH_FACE = 16;
    public static final int FEATURE_IMU = 32;
    public static final int FEATURE_BAROMETER = 64;
    public static final int FEATURE_MAGNETOMETER = 128;
    public static final int CHUNK_KIND_WATCH_FACE = 0x20;
    public static final int CHUNK_KIND_MEDIA = 0x21;
    public static final int CHUNK_KIND_WORKOUT = 0x22;
    public static final int CHUNK_KIND_MAP = 0x23;

    public static final int MEDIA_STATE_STOPPED = 0;
    public static final int MEDIA_STATE_PLAYING = 1;
    public static final int MEDIA_STATE_PAUSED = 2;

    public static final int MEDIA_KIND_MUSIC = 0;
    public static final int MEDIA_KIND_PODCAST = 1;
    public static final int MEDIA_KIND_AUDIOBOOK = 2;

    public static final int MEDIA_CAP_PLAY = 1;
    public static final int MEDIA_CAP_PAUSE = 2;
    public static final int MEDIA_CAP_NEXT = 4;
    public static final int MEDIA_CAP_PREV = 8;
    public static final int MEDIA_CAP_SEEK = 16;
    public static final int MEDIA_CAP_SKIP = 32;
    public static final int MEDIA_CAP_SPEED = 64;
    public static final int MEDIA_CAP_VOLUME = 128;

    public static final int MEDIA_CMD_PLAY = 1;
    public static final int MEDIA_CMD_PAUSE = 2;
    public static final int MEDIA_CMD_TOGGLE = 3;
    public static final int MEDIA_CMD_NEXT = 4;
    public static final int MEDIA_CMD_PREV = 5;
    public static final int MEDIA_CMD_SKIP_BACK = 6;
    public static final int MEDIA_CMD_SKIP_FWD = 7;
    public static final int MEDIA_CMD_SEEK_TO = 8;
    public static final int MEDIA_CMD_VOL_UP = 9;
    public static final int MEDIA_CMD_VOL_DOWN = 10;

    public static final int NAV_NONE = 0;
    public static final int NAV_STRAIGHT = 1;
    public static final int NAV_SLIGHT_LEFT = 2;
    public static final int NAV_LEFT = 3;
    public static final int NAV_SHARP_LEFT = 4;
    public static final int NAV_SLIGHT_RIGHT = 5;
    public static final int NAV_RIGHT = 6;
    public static final int NAV_SHARP_RIGHT = 7;
    public static final int NAV_UTURN = 8;
    public static final int NAV_ROUNDABOUT = 9;
    public static final int NAV_ARRIVE = 10;

    public static final int CALL_IDLE = 0;
    public static final int CALL_RINGING = 1;
    public static final int CALL_ACTIVE = 2;

    private Protocol() {}

    public static final class Frame {
        public final int version;
        public final int type;
        public final int seq;
        public final byte[] payload;

        public Frame(int version, int type, int seq, byte[] payload) {
            this.version = version;
            this.type = type;
            this.seq = seq;
            this.payload = payload;
        }
    }

    public static final class Telemetry {
        public final int batteryPct;
        public final boolean charging;
        public final long steps;
        public final int hrBpm;
        public final long uptimeSec;

        public Telemetry(int batteryPct, boolean charging, long steps, int hrBpm, long uptimeSec) {
            this.batteryPct = batteryPct;
            this.charging = charging;
            this.steps = steps;
            this.hrBpm = hrBpm;
            this.uptimeSec = uptimeSec;
        }
    }

    public static final class NotifyActionEvent {
        public final long notifId;
        public final int actionIndex;

        public NotifyActionEvent(long notifId, int actionIndex) {
            this.notifId = notifId;
            this.actionIndex = actionIndex;
        }
    }

    public static final class DeviceStatus {
        public final int supported;
        public final int enabled;
        public final Telemetry telemetry;

        private DeviceStatus(int supported, int enabled, Telemetry telemetry) {
            this.supported = supported;
            this.enabled = enabled & supported;
            this.telemetry = telemetry;
        }
    }

    /** One reply to MSG_HEALTH_QUERY. Record numbers count from the watch's first record ever. */
    public static final class HealthBatch {
        public final boolean more;
        public final long first;
        public final long total;
        public final long[] times;   // unix seconds
        public final int[] kinds;
        public final int[] values;

        HealthBatch(boolean more, long first, long total, long[] times, int[] kinds, int[] values) {
            this.more = more;
            this.first = first;
            this.total = total;
            this.times = times;
            this.kinds = kinds;
            this.values = values;
        }

        public int count() { return times.length; }
    }

    public static byte[] encodeHealthQuery(int seq, long next) {
        ByteBuffer buf = ByteBuffer.allocate(4).order(ByteOrder.LITTLE_ENDIAN);
        buf.putInt((int) next);
        return encodeFrame(MSG_HEALTH_QUERY, seq, buf.array());
    }

    public static HealthBatch decodeHealthRecords(byte[] payload) {
        if (payload == null || payload.length < 10) throw new IllegalArgumentException("Short health reply");
        ByteBuffer buf = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        int count = buf.get() & 0xFF;
        boolean more = (buf.get() & 1) != 0;
        long first = buf.getInt() & 0xFFFFFFFFL;
        long total = buf.getInt() & 0xFFFFFFFFL;
        if (payload.length != 10 + count * 8 || first + count > total) {
            throw new IllegalArgumentException("Malformed health reply");
        }
        long[] times = new long[count];
        int[] kinds = new int[count];
        int[] values = new int[count];
        for (int i = 0; i < count; i++) {
            times[i] = buf.getInt() & 0xFFFFFFFFL;
            kinds[i] = buf.get() & 0xFF;
            buf.get();
            values[i] = buf.getShort() & 0xFFFF;
        }
        return new HealthBatch(more, first, total, times, kinds, values);
    }

    public static long crc32(byte[] data, int off, int len) {
        CRC32 c = new CRC32();
        c.update(data, off, len);
        return c.getValue() & 0xFFFFFFFFL;
    }

    public static byte[] encodeFrame(int type, int seq, byte[] payload) {
        int plen = payload == null ? 0 : payload.length;
        if (plen > MAX_PAYLOAD) {
            throw new IllegalArgumentException("Payload too large: " + plen);
        }
        ByteBuffer buf = ByteBuffer.allocate(HEADER_LEN + plen + CRC_LEN)
                .order(ByteOrder.LITTLE_ENDIAN);
        buf.put(MAGIC_0);
        buf.put(MAGIC_1);
        buf.put((byte) VERSION);
        buf.put((byte) (type & 0xFF));
        buf.putShort((short) (seq & 0xFFFF));
        buf.putShort((short) plen);
        if (plen > 0) {
            buf.put(payload);
        }
        byte[] raw = buf.array();
        long crc = crc32(raw, 0, HEADER_LEN + plen);
        buf.putInt((int) crc);
        return raw;
    }

    private static void writeLenStr(ByteArrayOutputStream out, String s, int maxBytes) {
        byte[] utf = (s == null ? "" : s).getBytes(StandardCharsets.UTF_8);
        int len = Math.min(utf.length, maxBytes);
        while (len < utf.length && (utf[len] & 0xC0) == 0x80) len--;
        out.write(len & 0xFF);
        out.write(utf, 0, len);
    }

    public static byte[] encodePing(int seq) {
        return encodeFrame(MSG_PING, seq, null);
    }

    public static byte[] encodeDeviceQuery(int seq) {
        return encodeFrame(MSG_DEVICE_QUERY, seq, null);
    }

    public static byte[] encodeDeviceSet(int seq, int feature, boolean enabled) {
        return encodeFrame(MSG_DEVICE_SET, seq, new byte[]{(byte) feature, (byte) (enabled ? 1 : 0)});
    }

    public static DeviceStatus decodeDeviceStatus(byte[] payload) {
        if (payload.length != 14) throw new IllegalArgumentException("Invalid device status");
        return new DeviceStatus(payload[0] & 0xFF, payload[1] & 0xFF,
                decodeTelemetry(java.util.Arrays.copyOfRange(payload, 2, payload.length)));
    }

    public static byte[] encodeTimeSync(int seq, long unixSec, int tzOffsetMin) {
        ByteBuffer p = ByteBuffer.allocate(10).order(ByteOrder.LITTLE_ENDIAN);
        p.putLong(unixSec);
        p.putShort((short) tzOffsetMin);
        return encodeFrame(MSG_TIME_SYNC, seq, p.array());
    }

    public static byte[] encodeNotifyPost(int seq, long notifId, long timestampSec,
                                          String app, String title, String body,
                                          List<String> actions) {
        return encodeNotifyPost(seq, notifId, timestampSec, app, title, body, actions,
                NOTIFY_CAT_GENERIC, 0L);
    }

    /**
     * Notification with the optional Nostr trailer (category byte + u32 satoshi amount),
     * which the watch uses to pick the like / comment / zap animation. A generic
     * notification with no amount omits the trailer and is byte-identical to the
     * original encoding, so older firmware keeps working.
     */
    public static byte[] encodeNotifyPost(int seq, long notifId, long timestampSec,
                                          String app, String title, String body,
                                          List<String> actions, int category, long amountSats) {
        boolean trailer = category != NOTIFY_CAT_GENERIC || amountSats != 0L;
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        ByteBuffer hdr = ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN);
        hdr.putInt((int) (notifId & 0xFFFFFFFFL));
        hdr.putInt((int) (timestampSec & 0xFFFFFFFFL));
        out.write(hdr.array(), 0, 8);
        writeLenStr(out, app, 23);
        writeLenStr(out, title, 47);
        int actCount = actions == null ? 0 : Math.min(actions.size(), 4);
        ByteArrayOutputStream labels = new ByteArrayOutputStream();
        for (int i = 0; i < actCount; i++) {
            writeLenStr(labels, actions.get(i), 19);
        }
        writeLenStr(out, body, Math.min(127,
                MAX_PAYLOAD - out.size() - labels.size() - 2 - (trailer ? 5 : 0)));
        out.write(actCount);
        byte[] actionBytes = labels.toByteArray();
        out.write(actionBytes, 0, actionBytes.length);
        if (trailer) {
            ByteBuffer tail = ByteBuffer.allocate(5).order(ByteOrder.LITTLE_ENDIAN);
            tail.put((byte) (category & 0xFF));
            tail.putInt((int) (Math.min(Math.max(amountSats, 0L), 0xFFFFFFFFL) & 0xFFFFFFFFL));
            out.write(tail.array(), 0, 5);
        }
        return encodeFrame(MSG_NOTIFY_POST, seq, out.toByteArray());
    }

    public static byte[] encodeNotifyDismiss(int seq, long notifId) {
        ByteBuffer p = ByteBuffer.allocate(4).order(ByteOrder.LITTLE_ENDIAN);
        p.putInt((int) (notifId & 0xFFFFFFFFL));
        return encodeFrame(MSG_NOTIFY_DISMISS, seq, p.array());
    }

    public static byte[] encodeNavUpdate(int seq, int maneuver, int roundaboutExit,
                                         long distanceMeters, int etaMin,
                                         String street, String nextStreet) {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        ByteBuffer hdr = ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN);
        hdr.put((byte) (maneuver & 0xFF));
        hdr.put((byte) (roundaboutExit & 0xFF));
        hdr.putInt((int) (distanceMeters & 0xFFFFFFFFL));
        hdr.putShort((short) (etaMin & 0xFFFF));
        out.write(hdr.array(), 0, 8);
        writeLenStr(out, street, 63);
        writeLenStr(out, nextStreet, 47);
        return encodeFrame(MSG_NAV_UPDATE, seq, out.toByteArray());
    }

    public static byte[] encodeNavClear(int seq) {
        return encodeFrame(MSG_NAV_CLEAR, seq, null);
    }

    public static byte[] encodeCallState(int seq, int callState, String caller, String number) {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        out.write(callState & 0xFF);
        writeLenStr(out, caller, 47);
        writeLenStr(out, number, 23);
        return encodeFrame(MSG_CALL_STATE, seq, out.toByteArray());
    }

    public static Telemetry decodeTelemetry(byte[] payload) {
        if (payload == null || payload.length < 12) {
            throw new IllegalArgumentException("Telemetry payload too short");
        }
        ByteBuffer b = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        int bat = b.get() & 0xFF;
        boolean chg = b.get() == 1;
        long steps = b.getInt() & 0xFFFFFFFFL;
        int hr = b.getShort() & 0xFFFF;
        long up = b.getInt() & 0xFFFFFFFFL;
        return new Telemetry(bat, chg, steps, hr, up);
    }

    public static NotifyActionEvent decodeNotifyAction(byte[] payload) {
        if (payload == null || payload.length < 5) {
            throw new IllegalArgumentException("NotifyAction payload too short");
        }
        ByteBuffer b = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        long id = b.getInt() & 0xFFFFFFFFL;
        int idx = b.get() & 0xFF;
        return new NotifyActionEvent(id, idx);
    }

    public static final class ChunkAck {
        public final int transferId;
        public final int nextExpected;
        public final boolean complete;

        public ChunkAck(int transferId, int nextExpected, boolean complete) {
            this.transferId = transferId;
            this.nextExpected = nextExpected;
            this.complete = complete;
        }
    }

    public static List<byte[]> encodeChunkFrames(int startSeq, int transferId, int kind, byte[] data) {
        List<byte[]> payloads = chunkPayloads(transferId, kind, data);
        List<byte[]> frames = new ArrayList<>(payloads.size());
        for (int i = 0; i < payloads.size(); i++) {
            frames.add(encodeFrame(MSG_CHUNK, (startSeq + i) & 0xFFFF, payloads.get(i)));
        }
        return frames;
    }

    public static List<byte[]> chunkPayloads(int transferId, int kind, byte[] data) {
        if (data == null || data.length == 0 || data.length > 256 * 1024) {
            throw new IllegalArgumentException("Chunk transfer data must be 1..262144 bytes");
        }
        long dataCrc = crc32(data, 0, data.length);
        int total = (data.length + MAX_CHUNK_DATA - 1) / MAX_CHUNK_DATA;
        List<byte[]> frames = new ArrayList<>(total);
        for (int idx = 0; idx < total; idx++) {
            int off = idx * MAX_CHUNK_DATA;
            int len = Math.min(MAX_CHUNK_DATA, data.length - off);
            ByteBuffer bb = ByteBuffer.allocate(CHUNK_HEADER_LEN + len).order(ByteOrder.LITTLE_ENDIAN);
            bb.putShort((short) (transferId & 0xFFFF));
            bb.put((byte) (kind & 0xFF));
            bb.putShort((short) (idx & 0xFFFF));
            bb.putShort((short) (total & 0xFFFF));
            bb.putInt((int) (dataCrc & 0xFFFFFFFFL));
            bb.put(data, off, len);
            frames.add(bb.array());
        }
        return frames;
    }

    public static final class MediaCommandEvent {
        public final int command;
        public final int arg;

        public MediaCommandEvent(int command, int arg) {
            this.command = command;
            this.arg = arg;
        }
    }

    public static byte[] encodeMediaState(
            int seq,
            int playbackState,
            int mediaKind,
            int capabilities,
            long positionSec,
            long durationSec,
            int speedX100,
            String app,
            String title,
            String artist,
            String album) {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        out.write(playbackState & 0xFF);
        out.write(mediaKind & 0xFF);
        out.write(capabilities & 0xFF);
        out.write((capabilities >> 8) & 0xFF);
        long pos = Math.max(0L, Math.min(positionSec, 0xFFFFFFFFL));
        long dur = Math.max(0L, Math.min(durationSec, 0xFFFFFFFFL));
        out.write((int) (pos & 0xFF));
        out.write((int) ((pos >> 8) & 0xFF));
        out.write((int) ((pos >> 16) & 0xFF));
        out.write((int) ((pos >> 24) & 0xFF));
        out.write((int) (dur & 0xFF));
        out.write((int) ((dur >> 8) & 0xFF));
        out.write((int) ((dur >> 16) & 0xFF));
        out.write((int) ((dur >> 24) & 0xFF));
        int sp = Math.max(25, Math.min(speedX100, 400));
        out.write(sp & 0xFF);
        out.write((sp >> 8) & 0xFF);
        writeLenStr(out, app == null ? "" : app, 24);
        writeLenStr(out, title == null ? "" : title, 64);
        writeLenStr(out, artist == null ? "" : artist, 48);
        writeLenStr(out, album == null ? "" : album, 48);
        return encodeFrame(MSG_MEDIA_STATE, seq, out.toByteArray());
    }

    public static byte[] encodeMediaCommand(int seq, int command, int arg) {
        ByteBuffer bb = ByteBuffer.allocate(5).order(ByteOrder.LITTLE_ENDIAN);
        bb.put((byte) (command & 0xFF));
        bb.putInt(arg);
        return encodeFrame(MSG_MEDIA_CMD, seq, bb.array());
    }

    public static MediaCommandEvent decodeMediaCommand(byte[] payload) {
        if (payload == null || payload.length < 5) {
            throw new IllegalArgumentException("MediaCommand payload too short");
        }
        ByteBuffer bb = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        int cmd = bb.get() & 0xFF;
        int arg = bb.getInt();
        return new MediaCommandEvent(cmd, arg);
    }

    public static ChunkAck decodeChunkAck(byte[] payload) {
        if (payload == null || payload.length < 5) {
            throw new IllegalArgumentException("ChunkAck payload too short");
        }
        ByteBuffer bb = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        int tid = bb.getShort() & 0xFFFF;
        int next = bb.getShort() & 0xFFFF;
        boolean done = bb.get() != 0;
        return new ChunkAck(tid, next, done);
    }

    public static final class StreamDecoder {
        private final ByteArrayOutputStream buf = new ByteArrayOutputStream();
        public int crcErrors = 0;
        public int framingErrors = 0;

        public List<Frame> feed(byte[] data) {
            List<Frame> frames = new ArrayList<>();
            if (data != null && data.length > 0) {
                buf.write(data, 0, data.length);
            }
            byte[] arr = buf.toByteArray();
            int pos = 0;
            while (pos < arr.length) {
                int idx = findMagic(arr, pos);
                if (idx < 0) {
                    if (arr.length > 0 && arr[arr.length - 1] == MAGIC_0) {
                        pos = arr.length - 1;
                    } else {
                        pos = arr.length;
                    }
                    break;
                }
                pos = idx;
                if (arr.length - pos < HEADER_LEN) {
                    break;
                }
                int ver = arr[pos + 2] & 0xFF;
                int type = arr[pos + 3] & 0xFF;
                int seq = (arr[pos + 4] & 0xFF) | ((arr[pos + 5] & 0xFF) << 8);
                int plen = (arr[pos + 6] & 0xFF) | ((arr[pos + 7] & 0xFF) << 8);
                if (ver != VERSION || plen > MAX_PAYLOAD) {
                    framingErrors++;
                    pos += 2;
                    continue;
                }
                int total = HEADER_LEN + plen + CRC_LEN;
                if (arr.length - pos < total) {
                    break;
                }
                long calc = crc32(arr, pos, HEADER_LEN + plen);
                int cOff = pos + HEADER_LEN + plen;
                long expected = (arr[cOff] & 0xFFL)
                        | ((arr[cOff + 1] & 0xFFL) << 8)
                        | ((arr[cOff + 2] & 0xFFL) << 16)
                        | ((arr[cOff + 3] & 0xFFL) << 24);
                if (calc != expected) {
                    crcErrors++;
                    pos += 2;
                    continue;
                }
                byte[] payload = new byte[plen];
                System.arraycopy(arr, pos + HEADER_LEN, payload, 0, plen);
                frames.add(new Frame(ver, type, seq, payload));
                pos += total;
            }
            buf.reset();
            if (pos < arr.length) {
                buf.write(arr, pos, arr.length - pos);
            }
            return frames;
        }

        private static int findMagic(byte[] a, int from) {
            for (int i = from; i + 1 < a.length; i++) {
                if (a[i] == MAGIC_0 && a[i + 1] == MAGIC_1) {
                    return i;
                }
            }
            return -1;
        }
    }
}
