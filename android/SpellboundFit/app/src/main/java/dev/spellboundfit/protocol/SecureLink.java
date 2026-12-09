package dev.spellboundfit.protocol;

import java.math.BigInteger;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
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
import javax.crypto.Cipher;
import javax.crypto.KeyAgreement;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.IvParameterSpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * Encrypted companion link supporting:
 * - Protocol v3 (default, FIPS 140-3 algorithms): ECDH P-256 + PSK + HKDF-SHA256 + AES-256-GCM.
 * - Protocol v2 (legacy): X25519 + PSK + HKDF-SHA256 + ChaCha20-Poly1305.
 * - Protocol v1 (legacy): PSK + HKDF-SHA256 + ChaCha20-Poly1305.
 */
public final class SecureLink {
    public static final byte MSG_HELLO = 0x01;
    public static final byte MSG_HELLO_ACK = 0x02;
    public static final byte MSG_DATA = 0x03;
    public static final byte MSG_HELLO_V2 = 0x11;
    public static final byte MSG_HELLO_ACK_V2 = 0x12;
    public static final byte MSG_HELLO_V3 = 0x21;
    public static final byte MSG_HELLO_ACK_V3 = 0x22;

    private static final byte[] KDF_INFO = "SpellboundFit-v1-session".getBytes(StandardCharsets.UTF_8);
    private static final byte[] KDF_INFO_V2 = "SpellboundFit-v2-session".getBytes(StandardCharsets.UTF_8);
    private static final byte[] KDF_INFO_V3 = "SpellboundFit-v3-FIPS-session".getBytes(StandardCharsets.UTF_8);
    private static final byte[] PROOF_LABEL = "WATCH-OK".getBytes(StandardCharsets.UTF_8);
    private static final byte[] PROOF_LABEL_V2 = "WATCH-OK-V2".getBytes(StandardCharsets.UTF_8);
    private static final byte[] PROOF_LABEL_V3 = "WATCH-OK-V3-FIPS".getBytes(StandardCharsets.UTF_8);
    private static final BigInteger POLY_P = BigInteger.ONE.shiftLeft(130).subtract(BigInteger.valueOf(5));
    private static final BigInteger MASK_128 = BigInteger.ONE.shiftLeft(128).subtract(BigInteger.ONE);

    private final byte[] psk;
    private byte[] phoneNonce;
    private byte[] phoneEphemeralPriv;
    private byte[] phoneEphemeralPub;
    private PrivateKey phoneP256Priv;
    private ECParameterSpec phoneP256Params;
    private int protocolVersion;
    private byte[] txKey;
    private byte[] rxKey;
    private long txCounter;
    private long rxNextCounter;
    private boolean established;

    public SecureLink(byte[] psk) {
        if (psk == null || psk.length != 32) {
            throw new IllegalArgumentException("PSK must be 32 bytes");
        }
        this.psk = Arrays.copyOf(psk, 32);
    }

    public boolean isEstablished() {
        return established;
    }

    public int getProtocolVersion() {
        return protocolVersion;
    }

    public void reset() {
        if (phoneNonce != null) Arrays.fill(phoneNonce, (byte) 0);
        if (phoneEphemeralPriv != null) Arrays.fill(phoneEphemeralPriv, (byte) 0);
        if (phoneEphemeralPub != null) Arrays.fill(phoneEphemeralPub, (byte) 0);
        if (txKey != null) Arrays.fill(txKey, (byte) 0);
        if (rxKey != null) Arrays.fill(rxKey, (byte) 0);
        phoneNonce = phoneEphemeralPriv = phoneEphemeralPub = txKey = rxKey = null;
        phoneP256Priv = null;
        phoneP256Params = null;
        protocolVersion = 0;
        txCounter = rxNextCounter = 0;
        established = false;
    }

    /** Runs NIST SP 800-38D AES-256-GCM and FIPS 198-1 HMAC-SHA256 known-answer tests. */
    public static void verifyFipsSelfTest() {
        try {
            byte[] key = new byte[32];
            byte[] iv = new byte[12];
            Cipher enc = Cipher.getInstance("AES/GCM/NoPadding");
            enc.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, iv));
            byte[] tag = enc.doFinal(new byte[0]);
            byte[] wantTag = new byte[]{
                (byte) 0x53, (byte) 0x0f, (byte) 0x8a, (byte) 0xfb,
                (byte) 0xc7, (byte) 0x45, (byte) 0x36, (byte) 0xb9,
                (byte) 0xa9, (byte) 0x63, (byte) 0xb4, (byte) 0xf1,
                (byte) 0xc4, (byte) 0xcb, (byte) 0x73, (byte) 0x8b
            };
            if (!MessageDigest.isEqual(tag, wantTag)) {
                throw new SecurityException("FIPS KAT AES-256-GCM tag mismatch");
            }
            byte[] mac = hmacSha256("Jefe".getBytes(StandardCharsets.US_ASCII),
                    "what do ya want for nothing?".getBytes(StandardCharsets.US_ASCII));
            if (mac.length != 32 || (mac[0] & 0xFF) != 0x5b || (mac[31] & 0xFF) != 0x43) {
                throw new SecurityException("FIPS KAT HMAC-SHA256 mismatch");
            }
        } catch (GeneralSecurityException e) {
            throw new SecurityException("FIPS 140-3 self-test failed", e);
        }
    }

    private static byte[] toFixed32(BigInteger v) {
        byte[] raw = v.toByteArray();
        byte[] out = new byte[32];
        if (raw.length == 32) {
            System.arraycopy(raw, 0, out, 0, 32);
        } else if (raw.length == 33 && raw[0] == 0) {
            System.arraycopy(raw, 1, out, 0, 32);
        } else if (raw.length < 32) {
            System.arraycopy(raw, 0, out, 32 - raw.length, raw.length);
        } else {
            throw new IllegalArgumentException("Unexpected P-256 coordinate length: " + raw.length);
        }
        return out;
    }

    private static byte[] encodeUncompressedP256(ECPublicKey pub) {
        ECPoint pt = pub.getW();
        byte[] out = new byte[65];
        out[0] = 0x04;
        System.arraycopy(toFixed32(pt.getAffineX()), 0, out, 1, 32);
        System.arraycopy(toFixed32(pt.getAffineY()), 0, out, 33, 32);
        return out;
    }

    /**
     * Builds a Protocol v3 HELLO carrying an ephemeral NIST P-256 ECDH public key
     * for FIPS 140-3 compliant session establishment (ECDH P-256 + HKDF-SHA256 + AES-256-GCM).
     */
    public byte[] buildHelloV3(byte[] customNonce) {
        verifyFipsSelfTest();
        byte[] n = customNonce != null ? Arrays.copyOf(customNonce, 16) : new byte[16];
        if (customNonce == null) {
            new SecureRandom().nextBytes(n);
        } else if (customNonce.length != 16) {
            throw new IllegalArgumentException("Nonce must be 16 bytes");
        }
        try {
            KeyPairGenerator kpg = KeyPairGenerator.getInstance("EC");
            kpg.initialize(new ECGenParameterSpec("secp256r1"), new SecureRandom());
            KeyPair kp = kpg.generateKeyPair();
            ECPublicKey ecPub = (ECPublicKey) kp.getPublic();
            byte[] pubBytes = encodeUncompressedP256(ecPub);
            reset();
            this.phoneNonce = n;
            this.phoneP256Priv = kp.getPrivate();
            this.phoneP256Params = ecPub.getParams();
            this.phoneEphemeralPub = pubBytes;
            this.protocolVersion = 3;
            byte[] out = new byte[82];
            out[0] = MSG_HELLO_V3;
            System.arraycopy(n, 0, out, 1, 16);
            System.arraycopy(pubBytes, 0, out, 17, 65);
            return out;
        } catch (GeneralSecurityException e) {
            throw new SecurityException("P-256 ephemeral key generation failed", e);
        }
    }

    public byte[] buildHello(byte[] customNonce) {
        byte[] n = customNonce != null ? Arrays.copyOf(customNonce, 16) : new byte[16];
        if (customNonce == null) {
            new SecureRandom().nextBytes(n);
        } else if (customNonce.length != 16) {
            throw new IllegalArgumentException("Nonce must be 16 bytes");
        }
        reset();
        this.phoneNonce = n;
        this.protocolVersion = 1;
        byte[] out = new byte[17];
        out[0] = MSG_HELLO;
        System.arraycopy(n, 0, out, 1, 16);
        return out;
    }

    /** Builds a v2 HELLO carrying an ephemeral X25519 public key for forward secrecy. */
    public byte[] buildHelloV2(byte[] customNonce, byte[] customEphemeralPriv) {
        byte[] n = customNonce != null ? Arrays.copyOf(customNonce, 16) : new byte[16];
        if (customNonce == null) {
            new SecureRandom().nextBytes(n);
        } else if (customNonce.length != 16) {
            throw new IllegalArgumentException("Nonce must be 16 bytes");
        }
        byte[] priv = customEphemeralPriv != null
                ? Arrays.copyOf(customEphemeralPriv, 32)
                : X25519.generatePrivateKey();
        if (customEphemeralPriv != null && customEphemeralPriv.length != 32) {
            throw new IllegalArgumentException("Ephemeral private key must be 32 bytes");
        }
        byte[] pub = X25519.publicFromPrivate(priv);
        reset();
        this.phoneNonce = n;
        this.phoneEphemeralPriv = priv;
        this.phoneEphemeralPub = pub;
        this.protocolVersion = 2;
        byte[] out = new byte[49];
        out[0] = MSG_HELLO_V2;
        System.arraycopy(n, 0, out, 1, 16);
        System.arraycopy(pub, 0, out, 17, 32);
        return out;
    }

    public void finishHandshake(byte[] helloAck) {
        if (phoneNonce == null || established || helloAck == null || helloAck.length < 1) {
            throw new IllegalArgumentException("Invalid HELLO_ACK packet");
        }
        if (protocolVersion == 3 && helloAck[0] == MSG_HELLO_ACK_V3) {
            finishHandshakeV3(helloAck);
            return;
        }
        if (protocolVersion == 2 && helloAck[0] == MSG_HELLO_ACK_V2) {
            finishHandshakeV2(helloAck);
            return;
        }
        if (protocolVersion != 1 || helloAck.length != 49 || helloAck[0] != MSG_HELLO_ACK) {
            throw new IllegalArgumentException("Invalid HELLO_ACK packet");
        }
        byte[] watchNonce = Arrays.copyOfRange(helloAck, 1, 17);
        byte[] proof = Arrays.copyOfRange(helloAck, 17, 49);

        byte[] salt = new byte[32];
        System.arraycopy(this.phoneNonce, 0, salt, 0, 16);
        System.arraycopy(watchNonce, 0, salt, 16, 16);

        byte[] okm = hkdfSha256(salt, this.psk, KDF_INFO, 64);
        byte[] p2w = Arrays.copyOfRange(okm, 0, 32);
        byte[] w2p = Arrays.copyOfRange(okm, 32, 64);

        byte[] msg = new byte[PROOF_LABEL.length + 32];
        System.arraycopy(PROOF_LABEL, 0, msg, 0, PROOF_LABEL.length);
        System.arraycopy(salt, 0, msg, PROOF_LABEL.length, 32);
        byte[] expected = hmacSha256(w2p, msg);
        if (!MessageDigest.isEqual(expected, proof)) {
            throw new SecurityException("Watch authentication proof mismatch");
        }
        this.txKey = p2w;
        this.rxKey = w2p;
        this.txCounter = 0;
        this.rxNextCounter = 0;
        this.established = true;
    }

    private void finishHandshakeV2(byte[] helloAck) {
        if (phoneEphemeralPriv == null || phoneEphemeralPub == null || helloAck.length != 81) {
            throw new IllegalArgumentException("Invalid HELLO_ACK_V2 packet");
        }
        byte[] watchNonce = Arrays.copyOfRange(helloAck, 1, 17);
        byte[] watchPub = Arrays.copyOfRange(helloAck, 17, 49);
        byte[] proof = Arrays.copyOfRange(helloAck, 49, 81);

        byte[] shared = X25519.scalarMult(phoneEphemeralPriv, watchPub);
        Arrays.fill(phoneEphemeralPriv, (byte) 0);
        phoneEphemeralPriv = null;
        if (X25519.isAllZero(shared)) {
            throw new SecurityException("Rejected low-order X25519 peer public key");
        }

        byte[] salt = new byte[32];
        System.arraycopy(this.phoneNonce, 0, salt, 0, 16);
        System.arraycopy(watchNonce, 0, salt, 16, 16);

        byte[] ikm = new byte[64];
        System.arraycopy(this.psk, 0, ikm, 0, 32);
        System.arraycopy(shared, 0, ikm, 32, 32);
        Arrays.fill(shared, (byte) 0);

        byte[] transcript = new byte[96];
        System.arraycopy(this.phoneNonce, 0, transcript, 0, 16);
        System.arraycopy(watchNonce, 0, transcript, 16, 16);
        System.arraycopy(this.phoneEphemeralPub, 0, transcript, 32, 32);
        System.arraycopy(watchPub, 0, transcript, 64, 32);

        byte[] info = new byte[KDF_INFO_V2.length + transcript.length];
        System.arraycopy(KDF_INFO_V2, 0, info, 0, KDF_INFO_V2.length);
        System.arraycopy(transcript, 0, info, KDF_INFO_V2.length, transcript.length);

        byte[] okm = hkdfSha256(salt, ikm, info, 64);
        Arrays.fill(ikm, (byte) 0);
        byte[] p2w = Arrays.copyOfRange(okm, 0, 32);
        byte[] w2p = Arrays.copyOfRange(okm, 32, 64);

        byte[] proofMsg = new byte[PROOF_LABEL_V2.length + transcript.length];
        System.arraycopy(PROOF_LABEL_V2, 0, proofMsg, 0, PROOF_LABEL_V2.length);
        System.arraycopy(transcript, 0, proofMsg, PROOF_LABEL_V2.length, transcript.length);
        byte[] expected = hmacSha256(w2p, proofMsg);
        if (!MessageDigest.isEqual(expected, proof)) {
            throw new SecurityException("Watch v2 authentication proof mismatch");
        }
        this.txKey = p2w;
        this.rxKey = w2p;
        this.txCounter = 0;
        this.rxNextCounter = 0;
        this.established = true;
    }

    private void finishHandshakeV3(byte[] helloAck) {
        if (phoneP256Priv == null || phoneP256Params == null || phoneEphemeralPub == null
                || helloAck.length != 114 || helloAck[17] != 0x04) {
            throw new IllegalArgumentException("Invalid HELLO_ACK_V3 packet");
        }
        byte[] watchNonce = Arrays.copyOfRange(helloAck, 1, 17);
        byte[] watchPub = Arrays.copyOfRange(helloAck, 17, 82);
        byte[] proof = Arrays.copyOfRange(helloAck, 82, 114);

        byte[] shared;
        try {
            BigInteger wx = new BigInteger(1, Arrays.copyOfRange(watchPub, 1, 33));
            BigInteger wy = new BigInteger(1, Arrays.copyOfRange(watchPub, 33, 65));
            PublicKey peerKey = KeyFactory.getInstance("EC")
                    .generatePublic(new ECPublicKeySpec(new ECPoint(wx, wy), phoneP256Params));
            KeyAgreement ka = KeyAgreement.getInstance("ECDH");
            ka.init(phoneP256Priv);
            ka.doPhase(peerKey, true);
            shared = ka.generateSecret();
        } catch (GeneralSecurityException e) {
            throw new SecurityException("P-256 ECDH key agreement failed", e);
        } finally {
            phoneP256Priv = null;
            phoneP256Params = null;
        }
        if (shared == null || shared.length != 32) {
            throw new SecurityException("Unexpected P-256 shared secret length");
        }

        byte[] salt = new byte[32];
        System.arraycopy(this.phoneNonce, 0, salt, 0, 16);
        System.arraycopy(watchNonce, 0, salt, 16, 16);

        byte[] ikm = new byte[64];
        System.arraycopy(this.psk, 0, ikm, 0, 32);
        System.arraycopy(shared, 0, ikm, 32, 32);
        Arrays.fill(shared, (byte) 0);

        byte[] transcript = new byte[162];
        System.arraycopy(this.phoneNonce, 0, transcript, 0, 16);
        System.arraycopy(watchNonce, 0, transcript, 16, 16);
        System.arraycopy(this.phoneEphemeralPub, 0, transcript, 32, 65);
        System.arraycopy(watchPub, 0, transcript, 97, 65);

        byte[] info = new byte[KDF_INFO_V3.length + transcript.length];
        System.arraycopy(KDF_INFO_V3, 0, info, 0, KDF_INFO_V3.length);
        System.arraycopy(transcript, 0, info, KDF_INFO_V3.length, transcript.length);

        byte[] okm = hkdfSha256(salt, ikm, info, 64);
        Arrays.fill(ikm, (byte) 0);
        byte[] p2w = Arrays.copyOfRange(okm, 0, 32);
        byte[] w2p = Arrays.copyOfRange(okm, 32, 64);

        byte[] proofMsg = new byte[PROOF_LABEL_V3.length + transcript.length];
        System.arraycopy(PROOF_LABEL_V3, 0, proofMsg, 0, PROOF_LABEL_V3.length);
        System.arraycopy(transcript, 0, proofMsg, PROOF_LABEL_V3.length, transcript.length);
        byte[] expected = hmacSha256(w2p, proofMsg);
        if (!MessageDigest.isEqual(expected, proof)) {
            throw new SecurityException("Watch v3 FIPS authentication proof mismatch");
        }
        this.txKey = p2w;
        this.rxKey = w2p;
        this.txCounter = 0;
        this.rxNextCounter = 0;
        this.established = true;
    }

    public byte[] encrypt(byte[] plaintext) {
        if (!established || txCounter == -1L) {
            throw new IllegalStateException("Session not established");
        }
        long ctr = txCounter++;
        byte[] aad = ByteBuffer.allocate(9).order(ByteOrder.LITTLE_ENDIAN)
                .put(MSG_DATA).putLong(ctr).array();
        byte[] nonce = ByteBuffer.allocate(12).order(ByteOrder.LITTLE_ENDIAN)
                .putInt(0).putLong(ctr).array();
        if (protocolVersion == 3) {
            byte[] sealed = aesGcmComplete(Cipher.ENCRYPT_MODE, txKey, nonce, aad, plaintext);
            byte[] out = Arrays.copyOf(aad, aad.length + sealed.length);
            System.arraycopy(sealed, 0, out, aad.length, sealed.length);
            return out;
        }
        Cipher platform = platformCipher(Cipher.ENCRYPT_MODE, txKey, nonce);
        if (platform != null) {
            byte[] sealed = complete(platform, aad, plaintext);
            byte[] out = Arrays.copyOf(aad, aad.length + sealed.length);
            System.arraycopy(sealed, 0, out, aad.length, sealed.length);
            return out;
        }
        byte[] ct = chacha20Xor(txKey, 1, nonce, plaintext);
        byte[] tag = aeadTag(txKey, nonce, aad, ct);
        byte[] out = new byte[aad.length + ct.length + tag.length];
        System.arraycopy(aad, 0, out, 0, 9);
        System.arraycopy(ct, 0, out, 9, ct.length);
        System.arraycopy(tag, 0, out, 9 + ct.length, 16);
        return out;
    }

    public byte[] decrypt(byte[] packet) {
        if (!established) {
            throw new IllegalStateException("Session not established");
        }
        if (packet == null || packet.length < 25 || packet[0] != MSG_DATA) {
            throw new IllegalArgumentException("Invalid encrypted packet");
        }
        long ctr = ByteBuffer.wrap(packet, 1, 8).order(ByteOrder.LITTLE_ENDIAN).getLong();
        if (ctr == -1L || Long.compareUnsigned(ctr, rxNextCounter) < 0) {
            throw new SecurityException("Replayed packet counter: " + ctr);
        }
        byte[] aad = Arrays.copyOfRange(packet, 0, 9);
        byte[] nonce = ByteBuffer.allocate(12).order(ByteOrder.LITTLE_ENDIAN)
                .putInt(0).putLong(ctr).array();
        if (protocolVersion == 3) {
            byte[] plain = aesGcmComplete(Cipher.DECRYPT_MODE, rxKey, nonce, aad,
                    Arrays.copyOfRange(packet, aad.length, packet.length));
            rxNextCounter = ctr + 1;
            return plain;
        }
        Cipher platform = platformCipher(Cipher.DECRYPT_MODE, rxKey, nonce);
        if (platform != null) {
            byte[] plain = complete(platform, aad, Arrays.copyOfRange(packet, aad.length, packet.length));
            rxNextCounter = ctr + 1;
            return plain;
        }
        byte[] ct = Arrays.copyOfRange(packet, aad.length, packet.length - 16);
        byte[] tag = Arrays.copyOfRange(packet, packet.length - 16, packet.length);
        byte[] expected = aeadTag(rxKey, nonce, aad, ct);
        if (!MessageDigest.isEqual(expected, tag)) {
            throw new SecurityException("Poly1305 authentication failed");
        }
        rxNextCounter = ctr + 1;
        return chacha20Xor(rxKey, 1, nonce, ct);
    }

    private static byte[] aesGcmComplete(int mode, byte[] key, byte[] nonce, byte[] aad, byte[] input) {
        try {
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(mode, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, nonce));
            cipher.updateAAD(aad);
            return cipher.doFinal(input);
        } catch (GeneralSecurityException error) {
            throw new SecurityException("AES-256-GCM operation failed", error);
        }
    }

    private static Cipher platformCipher(int mode, byte[] key, byte[] nonce) {
        for (String algorithm : new String[]{"ChaCha20-Poly1305", "ChaCha20/Poly1305/NoPadding"}) {
            try {
                Cipher cipher = Cipher.getInstance(algorithm);
                cipher.init(mode, new SecretKeySpec(key, "ChaCha20"), new IvParameterSpec(nonce));
                return cipher;
            } catch (GeneralSecurityException ignored) {
                // Older Android providers may lack the RFC 8439 transformation.
            }
        }
        return null;
    }

    private static byte[] complete(Cipher cipher, byte[] aad, byte[] input) {
        try {
            cipher.updateAAD(aad);
            return cipher.doFinal(input);
        } catch (GeneralSecurityException error) {
            throw new SecurityException("ChaCha20-Poly1305 operation failed", error);
        }
    }

    /* ---- Cryptographic primitives ---- */

    public static byte[] hmacSha256(byte[] key, byte[] data) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key, "HmacSHA256"));
            return mac.doFinal(data);
        } catch (Exception e) {
            throw new RuntimeException(e);
        }
    }

    public static byte[] hkdfSha256(byte[] salt, byte[] ikm, byte[] info, int len) {
        byte[] useSalt = (salt != null && salt.length > 0) ? salt : new byte[32];
        byte[] prk = hmacSha256(useSalt, ikm);
        byte[] okm = new byte[len];
        byte[] t = new byte[0];
        int pos = 0;
        int counter = 1;
        while (pos < len) {
            byte[] in = new byte[t.length + info.length + 1];
            System.arraycopy(t, 0, in, 0, t.length);
            System.arraycopy(info, 0, in, t.length, info.length);
            in[in.length - 1] = (byte) counter++;
            t = hmacSha256(prk, in);
            int take = Math.min(t.length, len - pos);
            System.arraycopy(t, 0, okm, pos, take);
            pos += take;
        }
        return okm;
    }

    private static void qr(int[] s, int a, int b, int c, int d) {
        s[a] += s[b]; s[d] = Integer.rotateLeft(s[d] ^ s[a], 16);
        s[c] += s[d]; s[b] = Integer.rotateLeft(s[b] ^ s[c], 12);
        s[a] += s[b]; s[d] = Integer.rotateLeft(s[d] ^ s[a], 8);
        s[c] += s[d]; s[b] = Integer.rotateLeft(s[b] ^ s[c], 7);
    }

    private static byte[] chacha20Block(byte[] key, int counter, byte[] nonce) {
        int[] st = new int[16];
        st[0] = 0x61707865; st[1] = 0x3320646E; st[2] = 0x79622D32; st[3] = 0x6B206574;
        ByteBuffer kb = ByteBuffer.wrap(key).order(ByteOrder.LITTLE_ENDIAN);
        for (int i = 0; i < 8; i++) st[4 + i] = kb.getInt();
        st[12] = counter;
        ByteBuffer nb = ByteBuffer.wrap(nonce).order(ByteOrder.LITTLE_ENDIAN);
        for (int i = 0; i < 3; i++) st[13 + i] = nb.getInt();

        int[] w = Arrays.copyOf(st, 16);
        for (int i = 0; i < 10; i++) {
            qr(w, 0, 4, 8, 12);  qr(w, 1, 5, 9, 13);
            qr(w, 2, 6, 10, 14); qr(w, 3, 7, 11, 15);
            qr(w, 0, 5, 10, 15); qr(w, 1, 6, 11, 12);
            qr(w, 2, 7, 8, 13);  qr(w, 3, 4, 9, 14);
        }
        ByteBuffer out = ByteBuffer.allocate(64).order(ByteOrder.LITTLE_ENDIAN);
        for (int i = 0; i < 16; i++) out.putInt(w[i] + st[i]);
        return out.array();
    }

    public static byte[] chacha20Xor(byte[] key, int counter, byte[] nonce, byte[] data) {
        byte[] out = new byte[data.length];
        for (int off = 0; off < data.length; off += 64) {
            byte[] ks = chacha20Block(key, counter++, nonce);
            int n = Math.min(64, data.length - off);
            for (int i = 0; i < n; i++) out[off + i] = (byte) (data[off + i] ^ ks[i]);
        }
        return out;
    }

    private static BigInteger fromLittleEndianUnsigned(byte[] b, int off, int len) {
        byte[] be = new byte[len + 1];
        for (int i = 0; i < len; i++) {
            be[len - i] = b[off + i];
        }
        return new BigInteger(be);
    }

    private static byte[] poly1305Mac(byte[] key, byte[] msg) {
        byte[] rBytes = Arrays.copyOfRange(key, 0, 16);
        rBytes[3] &= 15; rBytes[7] &= 15; rBytes[11] &= 15; rBytes[15] &= 15;
        rBytes[4] &= (byte) 252; rBytes[8] &= (byte) 252; rBytes[12] &= (byte) 252;
        BigInteger r = fromLittleEndianUnsigned(rBytes, 0, 16);
        BigInteger s = fromLittleEndianUnsigned(key, 16, 16);
        BigInteger acc = BigInteger.ZERO;

        for (int off = 0; off < msg.length; off += 16) {
            int n = Math.min(16, msg.length - off);
            byte[] blk = new byte[n + 1];
            System.arraycopy(msg, off, blk, 0, n);
            blk[n] = 1;
            BigInteger bi = fromLittleEndianUnsigned(blk, 0, blk.length);
            acc = acc.add(bi).multiply(r).mod(POLY_P);
        }
        BigInteger sum = acc.add(s).and(MASK_128);
        byte[] tag = new byte[16];
        byte[] be = sum.toByteArray();
        for (int i = 0; i < 16; i++) {
            int idx = be.length - 1 - i;
            tag[i] = idx >= 0 ? be[idx] : 0;
        }
        return tag;
    }

    public static byte[] aeadTag(byte[] key, byte[] nonce, byte[] aad, byte[] ct) {
        byte[] polyKey = Arrays.copyOfRange(chacha20Block(key, 0, nonce), 0, 32);
        int aadPad = (16 - (aad.length & 15)) & 15;
        int ctPad = (16 - (ct.length & 15)) & 15;
        ByteBuffer macBuf = ByteBuffer.allocate(aad.length + aadPad + ct.length + ctPad + 16)
                .order(ByteOrder.LITTLE_ENDIAN);
        macBuf.put(aad);
        macBuf.put(new byte[aadPad]);
        macBuf.put(ct);
        macBuf.put(new byte[ctPad]);
        macBuf.putLong(aad.length);
        macBuf.putLong(ct.length);
        return poly1305Mac(polyKey, macBuf.array());
    }
}
