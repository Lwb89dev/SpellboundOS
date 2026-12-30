package dev.spellboundfit.update;

import dev.spellboundfit.protocol.Protocol;
import java.util.ArrayDeque;
import java.util.Deque;

/**
 * Which piece of a file goes out next. Some pieces are ahead of what the watch has confirmed; every few of them
 * one asks for an answer, and an answer that is not the expected one takes the window back to where the watch
 * is. No Android here: the self-test runs it against a watch that loses pieces.
 */
public final class SendWindow {
    static final int ANSWER_EVERY = 8;
    static final int AHEAD = 48; // pieces

    public enum Heard { NOTHING, GO_ON, COMPLETE, OVER }

    /** One piece of the file; ask: the watch answers it. */
    public record Piece(long offset, int length, boolean ask) {}

    /** A piece that wants an answer, and what the watch should say. */
    private record Asked(int seq, long expected) {}

    private final Deque<Asked> asked = new ArrayDeque<>();
    private final long total;
    private long sent, confirmed;
    private int pieces;

    public SendWindow(long total, long from) {
        this.total = total;
        sent = confirmed = from;
    }

    public long confirmed() {
        return confirmed;
    }

    /** The next piece, or null while there are enough on their way. */
    public Piece next() {
        if (sent >= total || sent - confirmed >= (long) AHEAD * Protocol.UPDATE_DATA_LEN) return null;
        int length = (int) Math.min(Protocol.UPDATE_DATA_LEN, total - sent);
        return new Piece(sent, length, (pieces + 1) % ANSWER_EVERY == 0 || sent + length == total);
    }

    /** The piece went out under this number. */
    public void sent(Piece piece, int seq) {
        sent = piece.offset + piece.length;
        pieces++;
        if (piece.ask) asked.add(new Asked(seq, sent));
    }

    /** Asks where the watch is: an empty piece. What was on its way no longer counts. */
    public Piece probe(int seq) {
        asked.clear();
        asked.add(new Asked(seq, -1));
        return new Piece(confirmed, 0, true);
    }

    /** The watch answered the piece seq: it expects the byte next, or has given up (-1). */
    public Heard answer(int seq, long next) {
        boolean known = false;
        for (Asked a : asked) known |= a.seq == seq;
        if (!known) return Heard.NOTHING; // of pieces already given up
        while (asked.element().seq != seq) asked.remove(); // their answers got lost
        long expected = asked.remove().expected;
        if (next < 0 || next > total) return Heard.OVER;
        confirmed = next;
        if (next != expected) {
            sent = next;
            asked.clear();
        }
        return confirmed == total ? Heard.COMPLETE : Heard.GO_ON;
    }
}
