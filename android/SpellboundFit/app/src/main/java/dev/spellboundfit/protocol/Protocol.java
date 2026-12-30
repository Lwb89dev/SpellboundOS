package dev.spellboundfit.protocol;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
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
    /** Phone to watch: the language the app is shown in, a two-letter code ("it"). */
    public static final int MSG_LANGUAGE = 0x11;
    public static final int MSG_NOTIFY_POST = 0x20;

    /** Nostr notification categories; mirror kernel/notify.h enum notify_category. */
    public static final int NOTIFY_CAT_GENERIC = 0;
    public static final int NOTIFY_CAT_COMMENT = 1;
    public static final int NOTIFY_CAT_LIKE = 2;
    public static final int NOTIFY_CAT_ZAP = 3;
    /** A ringing phone call: the watch shows Answer and Decline. */
    public static final int NOTIFY_CAT_CALL = 4;
    public static final int MSG_NOTIFY_DISMISS = 0x21;
    public static final int MSG_NOTIFY_ACTION = 0x22;
    /** Watch to phone: a typed reply for an action that takes text (u32 id, u8 index, u8 len, UTF-8). */
    public static final int MSG_NOTIFY_REPLY = 0x23;
    /** Phone to watch: the rest of a long body (u32 id, UTF-8 bytes appended to the body). */
    public static final int MSG_NOTIFY_MORE = 0x24;
    /** Phone to watch: whether an action or reply ran (u32 id, u8 index, u8 1 = yes). */
    public static final int MSG_NOTIFY_RESULT = 0x25;
    /** Bounds the whole body sent to the watch, post plus continuation frames. */
    public static final int MAX_NOTIFY_BODY = 1400;
    /** Watch to phone: a dictation starts (u32 session, u32 notification id, u8 action, u16 rate, u8 codec, u8 len + language). */
    public static final int MSG_VOICE_START = 0x80;
    /** Watch to phone: 20 ms of speech (u32 session, u16 seq, u16 samples, IMA ADPCM block). */
    public static final int MSG_VOICE_DATA = 0x81;
    /** Watch to phone: the dictation ends (u32 session, u8 reason: 0 done, 1 cancelled). */
    public static final int MSG_VOICE_END = 0x82;
    /** Phone to watch: what was understood (u32 session, u8 flags: bit0 final, bit1 error; UTF-8 text or error code). */
    public static final int MSG_VOICE_TEXT = 0x83;
    /** Phone to watch, empty: open the Bluetooth Classic pairing window for calls. */
    public static final int MSG_CALLS_PAIR = 0x84;
    public static final int VOICE_CODEC_IMA = 1;
    public static final int VOICE_TEXT_FINAL = 1;
    public static final int VOICE_TEXT_ERROR = 2;
    public static final int MSG_NAV_UPDATE = 0x30;
    public static final int MSG_NAV_CLEAR = 0x31;
    /** Watch to phone: whether the map is on its screen (u8), and the scene it holds (u8 1 = one, u16 id). */
    public static final int MSG_NAV_MAP_WANT = 0x32;
    /** Phone to watch: the position in a scene, as Roadstr wrote it. */
    public static final int MSG_NAV_MAP_POS = 0x33;
    /** Watch to phone: u8 1 = a workout_link watch app is on screen, 0 = gone. */
    public static final int MSG_WORKOUT_STATS_WANT = 0x34;
    /** Phone to watch: live workout telemetry (Kratos / RUNSTR). */
    public static final int MSG_WORKOUT_STATS = 0x35;
    /** Watch to phone: u8 command (1=pause, 2=resume, 3=lap, 4=stop). */
    public static final int MSG_WORKOUT_CMD = 0x36;
    public static final int WK_FLAG_ACTIVE = 1;
    public static final int WK_FLAG_PAUSED = 2;
    public static final int WK_FLAG_IMPERIAL = 4;
    public static final int WK_FLAG_RUNSTR = 8;
    public static final int WK_FLAG_HAS_HR = 16;
    public static final int WK_CMD_PAUSE = 1;
    public static final int WK_CMD_RESUME = 2;
    public static final int WK_CMD_LAP = 3;
    public static final int WK_CMD_STOP = 4;
    public static final int MSG_CALL_STATE = 0x40;
    public static final int MSG_TELEMETRY = 0x50;
    public static final int MSG_MEDIA_STATE = 0x52;
    public static final int MSG_MEDIA_CMD = 0x53;
    /** Phone asks for health records from a number on; the watch answers MSG_HEALTH_RECORDS. */
    public static final int MSG_HEALTH_QUERY = 0x54;
    public static final int MSG_HEALTH_RECORDS = 0x55;
    public static final int MSG_APPS_QUERY = 0x56;
    public static final int MSG_APPS_ENTRY = 0x57;
    public static final int MSG_APP_REMOVE = 0x58;
    /** The payment card of the watch (Bolt Card): set or removed (empty) by the phone, and which one there is. */
    public static final int MSG_CARD_SET = 0x59;
    public static final int MSG_CARD_QUERY = 0x5A;
    public static final int MSG_CARD_INFO = 0x5B;
    /** A new system for the watch: see UpdateLink and the watch's updater.go. */
    public static final int MSG_UPDATE_QUERY = 0x72;
    public static final int MSG_UPDATE_INFO = 0x73;
    public static final int MSG_UPDATE_BEGIN = 0x74;
    public static final int MSG_UPDATE_DATA = 0x75;
    public static final int MSG_UPDATE_ACK = 0x76;
    public static final int MSG_UPDATE_APPLY = 0x77;
    public static final int MSG_UPDATE_CANCEL = 0x78;
    /** Bytes of the image in one message: with an MTU of 247 it fills one radio write exactly. */
    public static final int UPDATE_DATA_LEN = 200;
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
    /** A signed app: the event and the module, packed by the native store code. */
    public static final int CHUNK_KIND_APP = 0x25;
    /** The lines of the small map under the directions. */
    public static final int CHUNK_KIND_NAV_MAP = 0x26;
    private static final int MAX_TRANSFER = 256 * 1024;
    private static final int MAX_APP_TRANSFER = 4 + 16 * 1024 + 2 * 1024 * 1024;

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
        /** The reply typed (chosen) on the watch, or null for a plain action. */
        public final String replyText;

        public NotifyActionEvent(long notifId, int actionIndex) {
            this(notifId, actionIndex, null);
        }

        public NotifyActionEvent(long notifId, int actionIndex, String replyText) {
            this.notifId = notifId;
            this.actionIndex = actionIndex;
            this.replyText = replyText;
        }
    }

    /** A notification post and how many bytes of its body it carried. */
    public static final class NotifyPost {
        public final byte[] frame;
        public final int bodyBytes;

        NotifyPost(byte[] frame, int bodyBytes) {
            this.frame = frame;
            this.bodyBytes = bodyBytes;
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

    /** One reply to MSG_APPS_QUERY: the app at an index, or only the count when there is none. */
    public static final class AppEntry {
        public final int count;
        public final int index;
        public final String author; // public key in hex, null past the end of the list
        public final String id;
        public final String version;
        public final String name; // empty if the watch could not send it

        AppEntry(int count, int index, String author, String id, String version, String name) {
            this.count = count;
            this.index = index;
            this.author = author;
            this.id = id;
            this.version = version;
            this.name = name;
        }
    }

    public static byte[] encodeAppsQuery(int seq, int index) {
        return encodeFrame(MSG_APPS_QUERY, seq, new byte[]{(byte) index});
    }

    public static byte[] encodeAppRemove(int seq, String id) {
        return encodeFrame(MSG_APP_REMOVE, seq, id.getBytes(StandardCharsets.UTF_8));
    }

    public static AppEntry decodeAppEntry(byte[] payload) {
        if (payload == null || payload.length < 2) throw new IllegalArgumentException("Short app entry");
        ByteBuffer buf = ByteBuffer.wrap(payload);
        int count = buf.get() & 0xFF;
        int index = buf.get() & 0xFF;
        if (!buf.hasRemaining()) return new AppEntry(count, index, null, null, null, null);
        try {
            StringBuilder author = new StringBuilder(64);
            for (int i = 0; i < 32; i++) author.append(String.format("%02x", buf.get()));
            String[] texts = new String[3];
            for (int i = 0; i < texts.length; i++) {
                byte[] raw = new byte[buf.get() & 0xFF];
                buf.get(raw);
                texts[i] = new String(raw, StandardCharsets.UTF_8);
            }
            if (buf.hasRemaining() || index >= count) throw new IllegalArgumentException("Malformed app entry");
            return new AppEntry(count, index, author.toString(), texts[0], texts[1], texts[2]);
        } catch (java.nio.BufferUnderflowException cut) {
            throw new IllegalArgumentException("Malformed app entry", cut);
        }
    }

    private static byte[] shortText(String text) {
        byte[] raw = text.getBytes(StandardCharsets.UTF_8);
        if (raw.length > 255) throw new IllegalArgumentException("Text too long");
        return raw;
    }

    /** id (7 bytes), K1 and K2 (16 each), then the name and the lnurlw link. */
    public static byte[] encodeCardSet(int seq, byte[] uid, byte[] k1, byte[] k2, String name, String link) {
        byte[] n = truncateUtf8(name, 24), l = shortText(link);
        if (uid.length != 7 || k1.length != 16 || k2.length != 16) throw new IllegalArgumentException("Malformed card");
        ByteBuffer buf = ByteBuffer.allocate(41 + n.length + l.length);
        buf.put(uid).put(k1).put(k2).put((byte) n.length).put(n).put((byte) l.length).put(l);
        return encodeFrame(MSG_CARD_SET, seq, buf.array());
    }

    /** The card in the watch: null if there is none. The watch never gives its keys back. */
    public static final class CardInfo {
        public final String name, host, uid;

        CardInfo(String name, String host, String uid) {
            this.name = name;
            this.host = host;
            this.uid = uid;
        }
    }

    public static CardInfo decodeCardInfo(byte[] payload) {
        if (payload == null || payload.length < 1) throw new IllegalArgumentException("Short card reply");
        if (payload[0] == 0) return null;
        ByteBuffer buf = ByteBuffer.wrap(payload, 1, payload.length - 1);
        return new CardInfo(takeText(buf), takeText(buf), takeText(buf));
    }

    private static String takeText(ByteBuffer buf) {
        if (!buf.hasRemaining()) throw new IllegalArgumentException("Cut text");
        byte[] raw = new byte[buf.get() & 0xFF];
        if (buf.remaining() < raw.length) throw new IllegalArgumentException("Cut text");
        buf.get(raw);
        return new String(raw, StandardCharsets.UTF_8);
    }

    /** What the watch runs and how an update is going. */
    public static final class UpdateInfo {
        public static final int IDLE = 0, RECEIVING = 1, CHECKING = 2, WRITING = 3, RESTARTING = 4, FAILED = 5;
        public final int state, reason;
        public final boolean accepts, powered;
        public final long code, offered, received, total;
        public final String version;

        UpdateInfo(int state, int reason, int flags, long code, long offered, long received, long total, String version) {
            this.state = state;
            this.reason = reason;
            this.accepts = (flags & 1) != 0;
            this.powered = (flags & 2) != 0;
            this.code = code;
            this.offered = offered;
            this.received = received;
            this.total = total;
            this.version = version;
        }
    }

    public static UpdateInfo decodeUpdateInfo(byte[] payload) {
        if (payload == null || payload.length < 20) throw new IllegalArgumentException("Short update reply");
        ByteBuffer buf = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        int state = buf.get() & 0xFF, reason = buf.get() & 0xFF, flags = buf.get() & 0xFF;
        long code = buf.getInt() & 0xFFFFFFFFL, offered = buf.getInt() & 0xFFFFFFFFL;
        long received = buf.getInt() & 0xFFFFFFFFL, total = buf.getInt() & 0xFFFFFFFFL;
        return new UpdateInfo(state, reason, flags, code, offered, received, total, takeText(buf));
    }

    /** The signed description of an image, and the size and digest of the packed file that follows. */
    public static byte[] encodeUpdateBegin(int seq, long code, long imageSize, long packedSize, byte[] imageSha, byte[] packedSha,
                                           byte[] signature, String version, String board, String bootloader) {
        if (imageSha.length != 32 || packedSha.length != 32 || signature.length != 64) {
            throw new IllegalArgumentException("Malformed update");
        }
        byte[] v = shortText(version), b = shortText(board), m = shortText(bootloader);
        ByteBuffer buf = ByteBuffer.allocate(143 + v.length + b.length + m.length).order(ByteOrder.LITTLE_ENDIAN);
        buf.putInt((int) code).putInt((int) imageSize).putInt((int) packedSize);
        buf.put(imageSha).put(packedSha).put(signature);
        buf.put((byte) v.length).put(v).put((byte) b.length).put(b).put((byte) m.length).put(m);
        return encodeFrame(MSG_UPDATE_BEGIN, seq, buf.array());
    }

    public static byte[] encodeUpdateData(int seq, long offset, boolean answer, byte[] data, int length) {
        ByteBuffer buf = ByteBuffer.allocate(5 + length).order(ByteOrder.LITTLE_ENDIAN);
        buf.putInt((int) offset).put((byte) (answer ? 1 : 0)).put(data, 0, length);
        return encodeFrame(MSG_UPDATE_DATA, seq, buf.array());
    }

    /** What the watch expects next, or -1 if the transfer is over for it. */
    public static long decodeUpdateAck(byte[] payload) {
        if (payload == null || payload.length != 5) throw new IllegalArgumentException("Malformed update answer");
        long next = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN).getInt() & 0xFFFFFFFFL;
        return payload[4] == 0 ? -1 : next;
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

    /** The UTF-8 bytes of s, cut to at most maxBytes on a character boundary. */
    static byte[] truncateUtf8(String s, int maxBytes) {
        byte[] utf = s.getBytes(StandardCharsets.UTF_8);
        if (utf.length <= maxBytes) return utf;
        int len = maxBytes;
        while (len > 0 && (utf[len] & 0xC0) == 0x80) len--;
        return Arrays.copyOf(utf, len);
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
        return encodeNotifyPostParts(seq, notifId, timestampSec, app, title, body, actions,
                category, amountSats, 0, false).frame;
    }

    /** In the reply mask byte: an update of a notification the watch already shows. */
    public static final int NOTIFY_FLAG_QUIET = 0x80;

    /**
     * Notification with everything the watch can use: the trailer (category and
     * satoshis), then a byte whose bit i marks action i as one that takes a typed
     * reply. Bit 7 of that byte ({@code quiet}) says this only refreshes a
     * notification the watch already has: no buzz, no pop-up. Older watches
     * ignore the bit. The body fills what is left of the frame; the caller sends
     * the rest with {@link #encodeNotifyMore}.
     */
    public static NotifyPost encodeNotifyPostParts(int seq, long notifId, long timestampSec,
                                                   String app, String title, String body,
                                                   List<String> actions, int category,
                                                   long amountSats, int replyMask, boolean quiet) {
        int actCountMasked = actions == null ? 0 : Math.min(actions.size(), 4);
        replyMask &= (1 << actCountMasked) - 1;
        if (quiet) replyMask |= NOTIFY_FLAG_QUIET;
        boolean withMask = replyMask != 0;
        boolean trailer = category != NOTIFY_CAT_GENERIC || amountSats != 0L || withMask;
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
        int before = out.size();
        writeLenStr(out, body, Math.min(255,
                MAX_PAYLOAD - out.size() - labels.size() - 2 - (trailer ? 5 : 0) - (withMask ? 1 : 0)));
        int bodyBytes = out.size() - before - 1;
        out.write(actCount);
        byte[] actionBytes = labels.toByteArray();
        out.write(actionBytes, 0, actionBytes.length);
        if (trailer) {
            ByteBuffer tail = ByteBuffer.allocate(5).order(ByteOrder.LITTLE_ENDIAN);
            tail.put((byte) (category & 0xFF));
            tail.putInt((int) (Math.min(Math.max(amountSats, 0L), 0xFFFFFFFFL) & 0xFFFFFFFFL));
            out.write(tail.array(), 0, 5);
            if (withMask) out.write(replyMask & 0xFF);
        }
        return new NotifyPost(encodeFrame(MSG_NOTIFY_POST, seq, out.toByteArray()), bodyBytes);
    }

    /**
     * The continuation frames of a body whose first {@code sentBytes} bytes went
     * in the post: each at most a frame long, cut at character boundaries, the
     * whole body bounded by {@link #MAX_NOTIFY_BODY}.
     */
    public static List<byte[]> encodeNotifyMore(java.util.function.IntSupplier seq, long notifId,
                                                String body, int sentBytes) {
        List<byte[]> frames = new java.util.ArrayList<>();
        byte[] utf = (body == null ? "" : body).getBytes(StandardCharsets.UTF_8);
        int end = Math.min(utf.length, MAX_NOTIFY_BODY);
        while (end < utf.length && (utf[end] & 0xC0) == 0x80) end--;
        int off = sentBytes;
        while (off < end) {
            int len = Math.min(end - off, MAX_PAYLOAD - 4);
            while (off + len < end && (utf[off + len] & 0xC0) == 0x80) len--;
            ByteBuffer p = ByteBuffer.allocate(4 + len).order(ByteOrder.LITTLE_ENDIAN);
            p.putInt((int) (notifId & 0xFFFFFFFFL));
            p.put(utf, off, len);
            frames.add(encodeFrame(MSG_NOTIFY_MORE, seq.getAsInt(), p.array()));
            off += len;
        }
        return frames;
    }

    public static byte[] encodeNotifyDismiss(int seq, long notifId) {
        ByteBuffer p = ByteBuffer.allocate(4).order(ByteOrder.LITTLE_ENDIAN);
        p.putInt((int) (notifId & 0xFFFFFFFFL));
        return encodeFrame(MSG_NOTIFY_DISMISS, seq, p.array());
    }

    public static byte[] encodeNotifyResult(int seq, long notifId, int index, boolean done) {
        ByteBuffer p = ByteBuffer.allocate(6).order(ByteOrder.LITTLE_ENDIAN);
        p.putInt((int) (notifId & 0xFFFFFFFFL));
        p.put((byte) index);
        p.put((byte) (done ? 1 : 0));
        return encodeFrame(MSG_NOTIFY_RESULT, seq, p.array());
    }

    public static byte[] encodeLanguage(int seq, String code) {
        return encodeFrame(MSG_LANGUAGE, seq, code.getBytes(StandardCharsets.US_ASCII));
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

    public static final class NavMapWant {
        public final boolean on;
        /** The scene the watch holds, or -1. */
        public final int scene;

        NavMapWant(boolean on, int scene) {
            this.on = on;
            this.scene = scene;
        }
    }

    public static NavMapWant decodeNavMapWant(byte[] payload) {
        if (payload == null || payload.length != 4) throw new IllegalArgumentException("Malformed map request");
        return new NavMapWant(payload[0] == 1,
                payload[1] == 1 ? (payload[2] & 0xFF) | (payload[3] & 0xFF) << 8 : -1);
    }

    public static byte[] encodeNavMapPosition(int seq, byte[] position) {
        return encodeFrame(MSG_NAV_MAP_POS, seq, position);
    }

    /** Live phone workout telemetry (Kratos / RUNSTR); never carries body profile or GPS coords. */
    public static final class WorkoutStats {
        public final int flags;
        public final int sport;
        public final long durationSec;
        public final long distanceMeters;
        public final int avgSpeedX100;
        public final int curSpeedX100;
        public final int caloriesKcal;
        public final int elevGainM;
        public final int paceSecKm;
        public final int hrBpm;
        public final String source;

        public WorkoutStats(int flags, int sport, long durationSec, long distanceMeters,
                            int avgSpeedX100, int curSpeedX100, int caloriesKcal,
                            int elevGainM, int paceSecKm, int hrBpm, String source) {
            this.flags = flags & 0xFF;
            this.sport = sport & 0xFF;
            this.durationSec = Math.max(0L, durationSec);
            this.distanceMeters = Math.max(0L, distanceMeters);
            this.avgSpeedX100 = Math.max(0, Math.min(avgSpeedX100, 0xFFFF));
            this.curSpeedX100 = Math.max(0, Math.min(curSpeedX100, 0xFFFF));
            this.caloriesKcal = Math.max(0, Math.min(caloriesKcal, 0xFFFF));
            this.elevGainM = Math.max(0, Math.min(elevGainM, 0xFFFF));
            this.paceSecKm = Math.max(0, Math.min(paceSecKm, 0xFFFF));
            this.hrBpm = Math.max(0, Math.min(hrBpm, 0xFFFF));
            this.source = source == null ? "" : source;
        }
    }

    public static byte[] encodeWorkoutStats(int seq, WorkoutStats stats) {
        byte[] src = truncateUtf8(stats.source, 16);
        ByteBuffer p = ByteBuffer.allocate(24 + 1 + src.length).order(ByteOrder.LITTLE_ENDIAN);
        p.put((byte) 1);
        p.put((byte) (stats.flags & 0xFF));
        p.put((byte) (stats.sport & 0xFF));
        p.put((byte) 0);
        p.putInt((int) (Math.min(stats.durationSec, 0xFFFFFFFFL) & 0xFFFFFFFFL));
        p.putInt((int) (Math.min(stats.distanceMeters, 0xFFFFFFFFL) & 0xFFFFFFFFL));
        p.putShort((short) (stats.avgSpeedX100 & 0xFFFF));
        p.putShort((short) (stats.curSpeedX100 & 0xFFFF));
        p.putShort((short) (stats.caloriesKcal & 0xFFFF));
        p.putShort((short) (stats.elevGainM & 0xFFFF));
        p.putShort((short) (stats.paceSecKm & 0xFFFF));
        p.putShort((short) (stats.hrBpm & 0xFFFF));
        p.put((byte) (src.length & 0xFF));
        p.put(src);
        return encodeFrame(MSG_WORKOUT_STATS, seq, p.array());
    }

    public static boolean decodeWorkoutStatsWant(byte[] payload) {
        if (payload == null || payload.length != 1) {
            throw new IllegalArgumentException("Malformed workout want");
        }
        return payload[0] == 1;
    }

    public static int decodeWorkoutCmd(byte[] payload) {
        if (payload == null || payload.length != 1) {
            throw new IllegalArgumentException("Malformed workout cmd");
        }
        return payload[0] & 0xFF;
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

    /** A dictation that starts on the watch. */
    public static final class VoiceStart {
        public final long session;
        public final long notificationId;
        public final int action;
        public final int sampleRate;
        public final int codec;
        public final String language;

        public VoiceStart(long session, long notificationId, int action, int sampleRate, int codec, String language) {
            this.session = session;
            this.notificationId = notificationId;
            this.action = action;
            this.sampleRate = sampleRate;
            this.codec = codec;
            this.language = language;
        }
    }

    /** One block of speech, decoded to 16-bit PCM. */
    public static final class VoiceData {
        public final long session;
        public final int seq;
        public final short[] pcm;

        public VoiceData(long session, int seq, short[] pcm) {
            this.session = session;
            this.seq = seq;
            this.pcm = pcm;
        }
    }

    public static VoiceStart decodeVoiceStart(byte[] payload) {
        if (payload == null || payload.length < 13) {
            throw new IllegalArgumentException("VoiceStart payload too short");
        }
        ByteBuffer b = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        long session = b.getInt() & 0xFFFFFFFFL;
        long id = b.getInt() & 0xFFFFFFFFL;
        int action = b.get() & 0xFF;
        int rate = b.getShort() & 0xFFFF;
        int codec = b.get() & 0xFF;
        int len = b.get() & 0xFF;
        if (session == 0 || 13 + len > payload.length) {
            throw new IllegalArgumentException("VoiceStart fields");
        }
        String lang = new String(payload, 13, len, StandardCharsets.UTF_8);
        return new VoiceStart(session, id, action, rate, codec, lang);
    }

    public static VoiceData decodeVoiceData(byte[] payload) {
        if (payload == null || payload.length < 11) {
            throw new IllegalArgumentException("VoiceData payload too short");
        }
        ByteBuffer b = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        long session = b.getInt() & 0xFFFFFFFFL;
        int seq = b.getShort() & 0xFFFF;
        int samples = b.getShort() & 0xFFFF;
        if (samples > 2 * (payload.length - 11)) {
            throw new IllegalArgumentException("VoiceData sample count");
        }
        return new VoiceData(session, seq, decodeImaBlock(payload, 8, samples));
    }

    /** VoiceEnd: {session, reason}. */
    public static long[] decodeVoiceEnd(byte[] payload) {
        if (payload == null || payload.length != 5) {
            throw new IllegalArgumentException("VoiceEnd payload");
        }
        ByteBuffer b = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        return new long[] {b.getInt() & 0xFFFFFFFFL, b.get() & 0xFF};
    }

    public static byte[] encodeVoiceText(int seq, long session, int flags, String text) {
        byte[] utf8 = truncateUtf8(text == null ? "" : text, 240);
        ByteBuffer p = ByteBuffer.allocate(5 + utf8.length).order(ByteOrder.LITTLE_ENDIAN);
        p.putInt((int) session);
        p.put((byte) flags);
        p.put(utf8);
        return encodeFrame(MSG_VOICE_TEXT, seq, p.array());
    }

    public static byte[] encodeCallsPair(int seq) {
        return encodeFrame(MSG_CALLS_PAIR, seq, new byte[0]);
    }

    private static final int[] IMA_INDEX = {-1, -1, -1, -1, 2, 4, 6, 8, -1, -1, -1, -1, 2, 4, 6, 8};
    private static final int[] IMA_STEP = {
        7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31, 34, 37, 41, 45,
        50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130, 143, 157, 173, 190, 209, 230,
        253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658, 724, 796, 876, 963,
        1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327,
        3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442,
        11487, 12635, 13899, 15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767};

    /** Decodes an IMA ADPCM block (int16 predictor, step index, two samples a byte, low nibble first). */
    public static short[] decodeImaBlock(byte[] src, int off, int samples) {
        if (src.length - off < 3) throw new IllegalArgumentException("IMA block too short");
        int pred = (short) ((src[off] & 0xFF) | (src[off + 1] << 8));
        int index = Math.min(88, src[off + 2] & 0xFF);
        short[] out = new short[samples];
        int n = 0;
        for (int i = off + 3; i < src.length && n < samples; i++) {
            for (int half = 0; half < 2 && n < samples; half++) {
                int code = half == 0 ? src[i] & 0x0F : (src[i] >> 4) & 0x0F;
                int step = IMA_STEP[index];
                int delta = step >> 3;
                if ((code & 4) != 0) delta += step;
                if ((code & 2) != 0) delta += step >> 1;
                if ((code & 1) != 0) delta += step >> 2;
                pred += (code & 8) != 0 ? -delta : delta;
                pred = Math.max(-32768, Math.min(32767, pred));
                index = Math.max(0, Math.min(88, index + IMA_INDEX[code]));
                out[n++] = (short) pred;
            }
        }
        return out;
    }

    public static NotifyActionEvent decodeNotifyReply(byte[] payload) {
        if (payload == null || payload.length < 6) {
            throw new IllegalArgumentException("NotifyReply payload too short");
        }
        ByteBuffer b = ByteBuffer.wrap(payload).order(ByteOrder.LITTLE_ENDIAN);
        long id = b.getInt() & 0xFFFFFFFFL;
        int idx = b.get() & 0xFF;
        int len = b.get() & 0xFF;
        if (len == 0 || 6 + len > payload.length) {
            throw new IllegalArgumentException("NotifyReply text length");
        }
        String text = new String(payload, 6, len, StandardCharsets.UTF_8);
        return new NotifyActionEvent(id, idx, text);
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
        int limit = kind == CHUNK_KIND_APP ? MAX_APP_TRANSFER : MAX_TRANSFER;
        if (data == null || data.length == 0 || data.length > limit) {
            throw new IllegalArgumentException("Chunk transfer data must be 1.." + limit + " bytes");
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
