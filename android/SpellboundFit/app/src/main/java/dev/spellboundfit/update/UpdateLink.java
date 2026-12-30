package dev.spellboundfit.update;

import android.content.Context;
import android.os.Handler;
import android.util.Log;
import dev.spellboundfit.R;
import dev.spellboundfit.protocol.Protocol;
import java.io.BufferedOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.RandomAccessFile;
import java.net.HttpURLConnection;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.util.zip.Deflater;
import java.util.zip.GZIPOutputStream;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Brings a published image to the watch: downloads it, packs it, sends it over Bluetooth and asks the watch to
 * install it. The phone is only the courier: the watch checks the owner's signature and everything else itself.
 * A broken link goes on from where it stopped. All methods and callbacks run on the main thread.
 */
public final class UpdateLink {
    /** The Bluetooth link, as the service holds it. */
    public interface Link {
        boolean ready();
        int nextSeq();
        boolean sendFrame(byte[] frame);
        boolean sendQuick(byte[] frame);
        int room();
        void fast(boolean on);
    }

    /** Hears about every change; the texts are for the owner. */
    public interface Observer {
        void onUpdate();
    }

    private static final long SILENCE_MS = 8000;

    private enum Step { IDLE, FETCHING, WAITING, SENDING, INSTALLING }

    /** The packed image, ready to go. */
    private record Packed(File file, JSONObject manifest, byte[] sha) {}

    private static Observer observer;

    private final Context context;
    private final Handler handler;
    private final Link link;
    private Step step = Step.IDLE;
    private Packed packed;
    private RandomAccessFile source;
    private volatile int fetched;                // percent
    private volatile int run;                    // an old download that still ends does not count
    private SendWindow window;
    private int seq = -1;                        // of the question to the watch that is open
    private int silent;
    private long target;                         // the version being installed
    private String text = "";
    private String runningName = "";
    private final Runnable silence = this::onSilence;
    private final Runnable poll = this::query;

    public UpdateLink(Context context, Handler handler, Link link) {
        this.context = context;
        this.handler = handler;
        this.link = link;
    }

    public static void setObserver(Observer to) {
        observer = to;
    }

    public boolean busy() {
        return step != Step.IDLE;
    }

    /** What is happening, or how it ended; empty if nothing. */
    public String text() {
        return text;
    }

    /** The version the watch runs, empty if it has not said. */
    public String running() {
        return runningName;
    }

    private void say(int id, Object... values) {
        String now = id == 0 ? "" : context.getString(id, values);
        if (now.equals(text)) return;
        text = now;
        if (observer != null) observer.onUpdate();
    }

    // ---- download and packing, off the main thread ----

    public void install(UpdateCheck.Offer offer) {
        if (step != Step.IDLE || !offer.overBluetooth()) return;
        if (!link.ready()) {
            say(R.string.connect_first);
            return;
        }
        step = Step.FETCHING;
        target = offer.code;
        fetched = 0;
        int mine = ++run;
        say(R.string.upd_downloading, 0);
        new Thread(() -> {
            Packed ready = null;
            int problem = R.string.upd_offline;
            try {
                ready = fetch(offer, mine);
            } catch (GeneralSecurityException | JSONException error) {
                problem = R.string.upd_e_damaged;
            } catch (IOException error) {
                Log.i("SpellboundFit", "Update download: " + error.getClass().getSimpleName());
            }
            Packed done = ready;
            int wrong = problem;
            handler.post(() -> {
                if (mine != run || step != Step.FETCHING) return;
                if (done == null) finish(wrong);
                else {
                    packed = done;
                    step = Step.WAITING;
                    begin();
                }
            });
        }, "update-download").start();
    }

    private static String hex(byte[] raw) {
        StringBuilder out = new StringBuilder(raw.length * 2);
        for (byte b : raw) out.append(String.format("%02x", b));
        return out.toString();
    }

    static byte[] unhex(String text, int length) {
        if (text.length() != length * 2) throw new IllegalArgumentException("Bad length");
        byte[] out = new byte[length];
        for (int i = 0; i < length; i++) {
            int high = Character.digit(text.charAt(2 * i), 16), low = Character.digit(text.charAt(2 * i + 1), 16);
            if (high < 0 || low < 0) throw new IllegalArgumentException("Not hex");
            out[i] = (byte) (high << 4 | low);
        }
        return out;
    }

    private static byte[] digest(File file) throws IOException, GeneralSecurityException {
        MessageDigest sha = MessageDigest.getInstance("SHA-256");
        try (InputStream in = new FileInputStream(file)) {
            byte[] buffer = new byte[1 << 16];
            for (int n; (n = in.read(buffer)) > 0; ) sha.update(buffer, 0, n);
        }
        return sha.digest();
    }

    private Packed fetch(UpdateCheck.Offer offer, int mine) throws IOException, GeneralSecurityException, JSONException {
        JSONObject manifest = new JSONObject(offer.manifest);
        String want = manifest.getString("image_sha256").toLowerCase(java.util.Locale.ROOT);
        long size = manifest.getLong("image_size");
        if (!want.matches("[0-9a-f]{64}") || size <= 0 || size > 64 << 20) throw new JSONException("Bad manifest");
        File dir = new File(context.getNoBackupFilesDir(), "update");
        if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException("no room");
        File image = new File(dir, want + ".img"), zipped = new File(dir, want + ".gz");
        File[] old = dir.listFiles();
        if (old != null) {
            for (File file : old) if (!file.getName().startsWith(want) && !file.delete()) Log.i("SpellboundFit", "Old update file stays");
        }
        if (!zipped.isFile()) { // it gets its name only when whole
            download(offer.image, image, size, mine);
            if (!hex(digest(image)).equals(want)) {
                if (!image.delete()) Log.i("SpellboundFit", "Damaged download stays");
                throw new GeneralSecurityException("another file");
            }
            File part = new File(dir, want + ".gz.part");
            try (InputStream in = new FileInputStream(image);
                 OutputStream out = new BufferedOutputStream(new BestGzip(new FileOutputStream(part)), 1 << 16)) {
                byte[] buffer = new byte[1 << 16];
                for (int n; (n = in.read(buffer)) > 0; ) {
                    if (mine != run) throw new IOException("cancelled");
                    out.write(buffer, 0, n);
                }
            }
            if (!part.renameTo(zipped)) throw new IOException("cannot rename");
            if (!image.delete()) Log.i("SpellboundFit", "Unpacked image stays");
        }
        return new Packed(zipped, manifest, digest(zipped));
    }

    /** Time on the phone is cheap, time on the radio is not. */
    private static final class BestGzip extends GZIPOutputStream {
        BestGzip(OutputStream out) throws IOException {
            super(out, 1 << 16);
            def.setLevel(Deflater.BEST_COMPRESSION);
        }
    }

    private void download(String url, File to, long size, int mine) throws IOException {
        long have = to.length();
        if (have > size) {
            if (!to.delete()) throw new IOException("cannot restart");
            have = 0;
        }
        if (have == size) return;
        HttpURLConnection http = UpdateCheck.open(url);
        try {
            http.setRequestProperty("Accept-Encoding", "identity");
            if (have > 0) http.setRequestProperty("Range", "bytes=" + have + "-");
            int code = http.getResponseCode();
            if (code != 200 && code != 206) throw new IOException("HTTP " + code);
            if (code == 200) have = 0;
            try (InputStream in = http.getInputStream(); FileOutputStream out = new FileOutputStream(to, have > 0)) {
                byte[] buffer = new byte[1 << 16];
                for (int n; (n = in.read(buffer)) > 0; ) {
                    if (mine != run) throw new IOException("cancelled");
                    have += n;
                    if (have > size) throw new IOException("longer than expected");
                    out.write(buffer, 0, n);
                    int percent = (int) (have * 100 / size);
                    if (percent != fetched) {
                        fetched = percent;
                        handler.post(() -> {
                            if (mine == run && step == Step.FETCHING) say(R.string.upd_downloading, fetched);
                        });
                    }
                }
            }
            if (have != size) throw new IOException("cut short");
        } finally {
            http.disconnect();
        }
    }

    // ---- the watch ----

    /** The link is up: ask what the watch runs, and go on with what was interrupted. */
    public void onReady() {
        if (step == Step.WAITING) begin();
        else query();
    }

    /** The link went down. What was sent stays on the watch. */
    public void onLost() {
        handler.removeCallbacks(silence);
        handler.removeCallbacks(poll);
        seq = -1;
        closeSource();
        if (step == Step.SENDING || step == Step.WAITING) {
            step = Step.WAITING;
            say(R.string.upd_paused);
        } else if (step == Step.INSTALLING) {
            say(R.string.upd_restarting);
        }
    }

    public void query() {
        if (!link.ready()) return;
        seq = link.nextSeq();
        if (link.sendFrame(Protocol.encodeFrame(Protocol.MSG_UPDATE_QUERY, seq, null))) listen();
    }

    private void listen() {
        handler.removeCallbacks(silence);
        handler.postDelayed(silence, SILENCE_MS);
    }

    private void begin() {
        if (!link.ready()) {
            say(R.string.upd_paused);
            return;
        }
        try {
            JSONObject m = packed.manifest;
            seq = link.nextSeq();
            byte[] frame = Protocol.encodeUpdateBegin(seq, m.getLong("version_code"), m.getLong("image_size"), packed.file.length(),
                    unhex(m.getString("image_sha256"), 32), packed.sha, unhex(m.getString("signature_hex"), 64),
                    m.getString("version"), m.getString("board"), m.getString("min_bootloader"));
            if (link.sendFrame(frame)) listen();
        } catch (JSONException | IllegalArgumentException malformed) {
            finish(R.string.upd_e_refused);
        }
    }

    /** Whether the refused question was one of these; an older watch refuses them all. */
    public boolean onRefused(int which) {
        if (which != seq || seq < 0) return false;
        seq = -1;
        handler.removeCallbacks(silence);
        if (step == Step.IDLE) {
            runningName = "";
            UpdateCheck.running(context, 0);
            if (observer != null) observer.onUpdate();
        } else {
            finish(R.string.upd_e_refused);
        }
        return true;
    }

    public void onInfo(int which, Protocol.UpdateInfo info) {
        if (which != seq) return;
        seq = -1;
        silent = 0;
        handler.removeCallbacks(silence);
        boolean first = !info.version.equals(runningName);
        runningName = info.version;
        UpdateCheck.running(context, info.code);
        switch (step) {
            case WAITING -> {
                if (info.reason != 0 || info.state != Protocol.UpdateInfo.RECEIVING) {
                    finish(reason(info.reason));
                    return;
                }
                try {
                    source = new RandomAccessFile(packed.file, "r");
                } catch (IOException gone) {
                    finish(R.string.upd_e_damaged);
                    return;
                }
                step = Step.SENDING;
                window = new SendWindow(packed.file.length(), info.received);
                if (window.confirmed() == packed.file.length()) {
                    apply();
                    return;
                }
                link.fast(true);
                more();
            }
            case INSTALLING -> {
                if (info.code == target) {
                    finish(R.string.upd_done, info.version);
                } else if (info.reason != 0 || info.state == Protocol.UpdateInfo.IDLE || info.state == Protocol.UpdateInfo.FAILED
                        || info.state == Protocol.UpdateInfo.RECEIVING) {
                    finish(reason(info.reason));
                } else {
                    say(info.state == Protocol.UpdateInfo.CHECKING ? R.string.upd_checking
                            : info.state == Protocol.UpdateInfo.WRITING ? R.string.upd_writing : R.string.upd_restarting);
                    handler.postDelayed(poll, 1500);
                }
            }
            default -> {
                if (first && observer != null) observer.onUpdate();
            }
        }
    }

    /** Keeps the radio busy: some frames ahead of what the watch has confirmed. */
    private void more() {
        if (step != Step.SENDING) return;
        byte[] data = new byte[Protocol.UPDATE_DATA_LEN];
        try {
            for (SendWindow.Piece piece; link.room() > 8 && (piece = window.next()) != null; ) {
                source.seek(piece.offset());
                source.readFully(data, 0, piece.length());
                int number = link.nextSeq();
                if (!link.sendQuick(Protocol.encodeUpdateData(number, piece.offset(), piece.ask(), data, piece.length()))) break;
                window.sent(piece, number);
            }
        } catch (IOException gone) {
            finish(R.string.upd_e_damaged);
            return;
        }
        listen();
    }

    public void onAck(int which, long next) {
        if (step != Step.SENDING) return;
        SendWindow.Heard heard = window.answer(which, next);
        if (heard == SendWindow.Heard.NOTHING) return;
        silent = 0;
        if (heard == SendWindow.Heard.OVER) { // the watch gave the transfer up: it says why
            closeSource();
            link.fast(false);
            step = Step.INSTALLING;
            query();
            return;
        }
        say(R.string.upd_sending, (int) (window.confirmed() * 100 / packed.file.length()));
        if (heard == SendWindow.Heard.COMPLETE) apply();
        else more();
    }

    private void apply() {
        closeSource();
        link.fast(false);
        step = Step.INSTALLING;
        say(R.string.upd_checking);
        seq = link.nextSeq();
        if (link.sendFrame(Protocol.encodeFrame(Protocol.MSG_UPDATE_APPLY, seq, null))) listen();
    }

    private void onSilence() {
        if (step == Step.IDLE) {
            seq = -1;
            return;
        }
        if (++silent > 4) {
            finish(R.string.upd_e_silent);
            return;
        }
        if (step == Step.SENDING) { // ask where the watch is
            int number = link.nextSeq();
            if (link.sendFrame(Protocol.encodeUpdateData(number, window.probe(number).offset(), true, new byte[0], 0))) listen();
        } else if (step == Step.INSTALLING) {
            query();
        } else if (step == Step.WAITING) {
            begin();
        }
    }

    /** The owner gives up. The watch forgets what it got. */
    public void cancel() {
        if (step == Step.IDLE || step == Step.INSTALLING) return;
        run++;
        if (link.ready()) link.sendFrame(Protocol.encodeFrame(Protocol.MSG_UPDATE_CANCEL, link.nextSeq(), null));
        finish(0);
    }

    private void finish(int message, Object... values) {
        handler.removeCallbacks(silence);
        handler.removeCallbacks(poll);
        closeSource();
        if (step == Step.SENDING && link.ready()) link.fast(false);
        step = Step.IDLE;
        silent = 0;
        seq = -1;
        packed = null;
        text = "";
        say(message, values);
        if (message == 0 && observer != null) observer.onUpdate();
    }

    private void closeSource() {
        if (source == null) return;
        try {
            source.close();
        } catch (IOException ignored) {
            // Only read from.
        }
        source = null;
    }

    /** The watch's reasons (updateReason in updater.go). */
    private static int reason(int reason) {
        return switch (reason) {
            case 5 -> R.string.upd_e_battery;
            case 6 -> R.string.upd_e_space;
            case 7 -> R.string.upd_e_damaged;
            case 8 -> R.string.upd_e_started;
            case 9 -> R.string.upd_e_restored;
            case 10 -> R.string.upd_e_broken;
            case 11 -> R.string.upd_writing;
            default -> R.string.upd_e_refused;
        };
    }
}
