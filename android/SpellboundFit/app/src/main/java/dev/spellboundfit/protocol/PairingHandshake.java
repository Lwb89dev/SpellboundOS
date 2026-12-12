package dev.spellboundfit.protocol;

import java.math.BigInteger;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.MessageDigest;
import java.security.PrivateKey;
import java.security.PublicKey;
import java.security.SecureRandom;
import java.security.interfaces.ECPublicKey;
import java.security.spec.ECGenParameterSpec;
import java.security.spec.ECParameterSpec;
import java.security.spec.ECPoint;
import java.security.spec.ECPublicKeySpec;
import java.util.Arrays;
import javax.crypto.KeyAgreement;

/**
 * The phone's side of pairing by comparing a six-digit number. The watch and the phone make the
 * 32-byte pairing key together, so nothing is typed.
 *
 * <p>ECDH P-256 with commit-and-reveal, as Bluetooth LE Secure Connections numeric comparison does
 * it: the watch commits to its nonce before it sees the phone's, so neither side can steer the
 * number. Both sides derive the same six digits from the whole exchange, the owner checks that they
 * match on both screens, and each side then proves it holds the same key. A device in the middle
 * would hold two different exchanges, so the numbers would differ.
 *
 * <pre>
 * REQ     0x31 phone → watch  PKa(65)
 * COMMIT  0x32 watch → phone  PKb(65) | SHA-256("SB-PAIR-COMMIT-v1" | PKb | PKa | Nb)
 * NONCE   0x33 phone → watch  Na(16)
 * REVEAL  0x34 watch → phone  Nb(16)
 * CONFIRM 0x35 phone → watch  HMAC(kPhone, "SB-PAIR-PHONE-v1" | PKa | PKb | Na | Nb)  (owner agreed)
 * DONE    0x36 watch → phone  HMAC(kWatch, "SB-PAIR-WATCH-v1" | PKa | PKb | Na | Nb)  (both agreed)
 * ABORT   0x37 either way     reason(1)
 * </pre>
 *
 * The mirror image is pixel-watch3/pairing_protocol.go; the two are tested against each other.
 */
public final class PairingHandshake {
    public static final byte MSG_REQ = 0x31;
    public static final byte MSG_COMMIT = 0x32;
    public static final byte MSG_NONCE = 0x33;
    public static final byte MSG_REVEAL = 0x34;
    public static final byte MSG_CONFIRM = 0x35;
    public static final byte MSG_DONE = 0x36;
    public static final byte MSG_ABORT = 0x37;

    public static final int ABORT_CLOSED = 1;
    public static final int ABORT_REJECTED = 2;
    public static final int ABORT_INVALID = 3;
    public static final int ABORT_TIMEOUT = 4;
    public static final int ABORT_BUSY = 5;
    public static final int ABORT_TRIES = 6;

    private static final int PUB_LEN = 65;
    private static final int NONCE_LEN = 16;
    private static final int MAC_LEN = 32;
    private static final byte[] LABEL_COMMIT = ascii("SB-PAIR-COMMIT-v1");
    private static final byte[] LABEL_SAS = ascii("SB-PAIR-SAS-v1");
    private static final byte[] LABEL_KEYS = ascii("SB-PAIR-KEYS-v1");
    private static final byte[] LABEL_PHONE = ascii("SB-PAIR-PHONE-v1");
    private static final byte[] LABEL_WATCH = ascii("SB-PAIR-WATCH-v1");

    private enum Stage { NEW, REQUESTED, NONCE_SENT, COMPARING, CONFIRMED, DONE }

    private final SecureRandom random;
    private Stage stage = Stage.NEW;
    private PrivateKey priv;
    private ECParameterSpec params;
    private byte[] pka;
    private byte[] pkb;
    private byte[] na;
    private byte[] nb;
    private byte[] commitment;
    private byte[] transcript;
    private byte[] psk;
    private byte[] kPhone;
    private byte[] kWatch;
    private String code;

    public PairingHandshake() {
        this(new SecureRandom());
    }

    PairingHandshake(SecureRandom random) {
        this.random = random;
    }

    /** First message: the phone's ephemeral public key. */
    public byte[] request() {
        require(Stage.NEW);
        try {
            KeyPairGenerator generator = KeyPairGenerator.getInstance("EC");
            generator.initialize(new ECGenParameterSpec("secp256r1"), random);
            KeyPair pair = generator.generateKeyPair();
            ECPublicKey pub = (ECPublicKey) pair.getPublic();
            priv = pair.getPrivate();
            params = pub.getParams();
            pka = encode(pub);
        } catch (GeneralSecurityException error) {
            throw new SecurityException("P-256 key generation failed", error);
        }
        na = new byte[NONCE_LEN];
        random.nextBytes(na);
        stage = Stage.REQUESTED;
        return concat(new byte[]{MSG_REQ}, pka);
    }

    /** Takes the watch's key and commitment; answers with this side's nonce. */
    public byte[] onCommit(byte[] message) {
        require(Stage.REQUESTED);
        if (message == null || message.length != 1 + PUB_LEN + 32 || message[0] != MSG_COMMIT) {
            throw new IllegalArgumentException("Invalid COMMIT");
        }
        pkb = Arrays.copyOfRange(message, 1, 1 + PUB_LEN);
        commitment = Arrays.copyOfRange(message, 1 + PUB_LEN, message.length);
        stage = Stage.NONCE_SENT;
        return concat(new byte[]{MSG_NONCE}, na);
    }

    /**
     * Takes the watch's nonce, checks it against the commitment and derives the number and the keys.
     *
     * @throws SecurityException when the watch's nonce is not the one it committed to
     */
    public void onReveal(byte[] message) {
        require(Stage.NONCE_SENT);
        if (message == null || message.length != 1 + NONCE_LEN || message[0] != MSG_REVEAL) {
            throw new IllegalArgumentException("Invalid REVEAL");
        }
        nb = Arrays.copyOfRange(message, 1, message.length);
        byte[] expected = sha256(LABEL_COMMIT, pkb, pka, nb);
        if (!MessageDigest.isEqual(expected, commitment)) {
            throw new SecurityException("The watch's nonce does not match its commitment");
        }
        byte[] shared = agree();
        try {
            byte[] salt = concat(na, nb);
            byte[] info = concat(LABEL_KEYS, pka, pkb);
            byte[] out = SecureLink.hkdfSha256(salt, shared, info, 96);
            psk = Arrays.copyOfRange(out, 0, 32);
            kPhone = Arrays.copyOfRange(out, 32, 64);
            kWatch = Arrays.copyOfRange(out, 64, 96);
            Arrays.fill(out, (byte) 0);
        } finally {
            Arrays.fill(shared, (byte) 0);
            priv = null;
        }
        transcript = concat(pka, pkb, na, nb);
        byte[] digest = sha256(LABEL_SAS, transcript);
        long value = ByteBuffer.wrap(digest, 0, 4).getInt() & 0xFFFFFFFFL;
        code = String.format(java.util.Locale.ROOT, "%06d", value % 1000000L);
        stage = Stage.COMPARING;
    }

    /** The six digits both screens must show. Only valid once the watch's nonce has been checked. */
    public String code() {
        if (code == null) throw new IllegalStateException("The number is not known yet");
        return code;
    }

    /** The owner said the numbers match: prove this side holds the same key. */
    public byte[] confirm() {
        require(Stage.COMPARING);
        stage = Stage.CONFIRMED;
        return concat(new byte[]{MSG_CONFIRM}, SecureLink.hmacSha256(kPhone, concat(LABEL_PHONE, transcript)));
    }

    /**
     * Checks the watch's closing proof and hands over the key.
     *
     * @throws SecurityException when the proof is not the one the shared key makes
     */
    public byte[] onDone(byte[] message) {
        require(Stage.CONFIRMED);
        if (message == null || message.length != 1 + MAC_LEN || message[0] != MSG_DONE) {
            throw new IllegalArgumentException("Invalid DONE");
        }
        byte[] expected = SecureLink.hmacSha256(kWatch, concat(LABEL_WATCH, transcript));
        if (!MessageDigest.isEqual(expected, Arrays.copyOfRange(message, 1, message.length))) {
            throw new SecurityException("The watch's proof does not match");
        }
        stage = Stage.DONE;
        return Arrays.copyOf(psk, psk.length);
    }

    public static byte[] abort(int reason) {
        return new byte[]{MSG_ABORT, (byte) reason};
    }

    /** The reason carried by an ABORT, or 0 when the message is not one. */
    public static int abortReason(byte[] message) {
        return message != null && message.length == 2 && message[0] == MSG_ABORT ? message[1] & 0xFF : 0;
    }

    public static boolean isPairingMessage(byte[] message) {
        return message != null && message.length > 0 && message[0] >= MSG_REQ && message[0] <= MSG_ABORT;
    }

    /** Wipes the key material. Call it when the attempt ends, whatever the outcome. */
    public void wipe() {
        for (byte[] secret : new byte[][]{psk, kPhone, kWatch}) {
            if (secret != null) Arrays.fill(secret, (byte) 0);
        }
        psk = kPhone = kWatch = null;
        priv = null;
    }

    private void require(Stage expected) {
        if (stage != expected) throw new IllegalStateException("Pairing message out of order");
    }

    private byte[] agree() {
        try {
            if (pkb[0] != 0x04) throw new IllegalArgumentException("Invalid watch key");
            BigInteger x = new BigInteger(1, Arrays.copyOfRange(pkb, 1, 33));
            BigInteger y = new BigInteger(1, Arrays.copyOfRange(pkb, 33, 65));
            PublicKey peer = KeyFactory.getInstance("EC").generatePublic(new ECPublicKeySpec(new ECPoint(x, y), params));
            KeyAgreement agreement = KeyAgreement.getInstance("ECDH");
            agreement.init(priv);
            agreement.doPhase(peer, true);
            byte[] shared = agreement.generateSecret();
            if (shared == null || shared.length != 32) throw new SecurityException("Unexpected shared secret length");
            return shared;
        } catch (GeneralSecurityException error) {
            throw new SecurityException("P-256 key agreement failed", error);
        }
    }

    private static byte[] encode(ECPublicKey key) {
        ECPoint point = key.getW();
        byte[] out = new byte[PUB_LEN];
        out[0] = 0x04;
        copyFixed(point.getAffineX(), out, 1);
        copyFixed(point.getAffineY(), out, 33);
        return out;
    }

    private static void copyFixed(BigInteger value, byte[] out, int offset) {
        byte[] raw = value.toByteArray();
        int skip = raw.length > 32 ? raw.length - 32 : 0;
        System.arraycopy(raw, skip, out, offset + 32 - (raw.length - skip), raw.length - skip);
    }

    private static byte[] sha256(byte[]... parts) {
        try {
            MessageDigest digest = MessageDigest.getInstance("SHA-256");
            for (byte[] part : parts) digest.update(part);
            return digest.digest();
        } catch (GeneralSecurityException error) {
            throw new SecurityException(error);
        }
    }

    private static byte[] concat(byte[]... parts) {
        int length = 0;
        for (byte[] part : parts) length += part.length;
        byte[] out = new byte[length];
        int at = 0;
        for (byte[] part : parts) {
            System.arraycopy(part, 0, out, at, part.length);
            at += part.length;
        }
        return out;
    }

    private static byte[] ascii(String text) {
        return text.getBytes(StandardCharsets.US_ASCII);
    }
}
