package dev.spellboundfit;

import dev.spellboundfit.ble.WatchLocator;
import dev.spellboundfit.media.MediaSessionSelector;
import dev.spellboundfit.nostr.NostrClientRegistry;
import dev.spellboundfit.nostr.NostrEventModel;
import dev.spellboundfit.protocol.PairingHandshake;
import dev.spellboundfit.protocol.Protocol;
import dev.spellboundfit.protocol.Records;
import dev.spellboundfit.protocol.SecureLink;
import dev.spellboundfit.protocol.X25519;
import dev.spellboundfit.roadstr.RoadstrParser;
import dev.spellboundfit.runstr.RunstrImportBridge;
import dev.spellboundfit.service.AppFilter;
import dev.spellboundfit.service.NostrNotificationClassifier;
import dev.spellboundfit.service.CallerNumber;
import dev.spellboundfit.service.RingingCalls;
import dev.spellboundfit.store.AppState;
import dev.spellboundfit.pay.CardSetup;
import dev.spellboundfit.store.Sources;
import dev.spellboundfit.update.Releases;
import dev.spellboundfit.update.SendWindow;
import dev.spellboundfit.workout.RunstrWorkoutParser;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;

/**
 * Standalone JVM self-test and live Java <-> C kernel encrypted wire interop runner.
 */
public final class SpellboundFitSelfTest {
    private static void check(boolean cond, String msg) {
        if (!cond) throw new AssertionError("FAIL: " + msg);
    }

    private static byte[] hex(String s) {
        byte[] out = new byte[s.length() / 2];
        for (int i = 0; i < out.length; i++) {
            out[i] = (byte) Integer.parseInt(s.substring(i * 2, i * 2 + 2), 16);
        }
        return out;
    }

    private static void runUpdateChecks() {
        check(Releases.watchCode("watch-v90") == 90 && Releases.watchCode("watch-v9") == 9, "watch tags");
        check(Releases.watchCode("v0.2.1") == 0 && Releases.watchCode("watch-v90-rc") == 0 && Releases.watchCode("watch-v0") == 0, "other tags");
        check(Releases.appCode("v0.2.1") > Releases.appCode("0.2.0") && Releases.appCode("v0.10.0") > Releases.appCode("v0.9.9")
                && Releases.appCode("v1.0.0") > Releases.appCode("v0.99.99") && Releases.appCode("watch-v90") == 0, "app tags");
        check(Releases.ours("https://github.com/Lwb89dev/SpellboundOS/releases/download/watch-v90/update.json"), "our files");
        for (String url : new String[]{"https://github.com/Lwb89dev/Other/releases/download/a/b", "http://github.com/Lwb89dev/SpellboundOS/releases/download/a/b",
                "https://github.com/Lwb89dev/SpellboundOS/releases/download/../../../x/y", "https://example.org/a"}) {
            check(!Releases.ours(url), "not our file: " + url);
        }
        check(Releases.newer(91, 90, false) && !Releases.newer(90, 90, false) && !Releases.newer(89, 90, false), "newer than what runs");
        check(!Releases.newer(87, 0, true) && Releases.newer(90, 0, true), "an old watch hears only of versions it cannot have");
        check(!Releases.newer(90, 0, false) && !Releases.newer(0, 0, true), "nothing before the watch has said what it is");

        // The same bytes as in the watch's updater (TestUpdateMessagesArePinned).
        byte[] a = new byte[32], b = new byte[32], sig = new byte[64];
        Arrays.fill(a, (byte) 0xA1);
        Arrays.fill(b, (byte) 0xB2);
        Arrays.fill(sig, (byte) 0xC3);
        byte[] begin = Protocol.encodeUpdateBegin(7, 91, 3_146_505, 1_050_000, a, b, sig, "v91", "sol", "seluna-5.28-15165501");
        check(Protocol.crc32(begin, Protocol.HEADER_LEN, begin.length - Protocol.HEADER_LEN - Protocol.CRC_LEN) == UPDATE_BEGIN_CRC,
                "update offer bytes");
        byte[] data = Protocol.encodeUpdateData(9, 0x01020304L, true, new byte[]{5, 6, 7}, 2);
        check(Arrays.equals(Arrays.copyOfRange(data, Protocol.HEADER_LEN, data.length - Protocol.CRC_LEN), hex("04030201010506")), "update piece bytes");
        Protocol.UpdateInfo info = Protocol.decodeUpdateInfo(hex("010003" + "5a000000" + "5b000000" + "e8030000" + "10270000" + "03763930"));
        check(info.state == 1 && info.reason == 0 && info.accepts && info.powered && info.code == 90 && info.offered == 91
                && info.received == 1000 && info.total == 10000 && info.version.equals("v90"), "update state");
        check(Protocol.decodeUpdateAck(hex("e803000001")) == 1000 && Protocol.decodeUpdateAck(hex("e803000000")) == -1, "update answer");

        for (int lossPercent : new int[]{0, 1, 10, 40}) sendThroughLoss(lossPercent);
    }

    /** A watch that loses pieces and answers: the file must arrive whole and without waste when nothing is lost. */
    private static void sendThroughLoss(int percent) {
        java.util.Random dice = new java.util.Random(percent);
        long total = 1_234_567, from = 1000, there = from;
        SendWindow window = new SendWindow(total, from);
        java.util.ArrayDeque<long[]> air = new java.util.ArrayDeque<>(); // seq, offset, length, ask
        int seq = 0, pieces = 0, probes = 0;
        SendWindow.Heard heard = SendWindow.Heard.GO_ON;
        while (heard != SendWindow.Heard.COMPLETE) {
            check(++pieces < 3_000_000, "a transfer that never ends");
            for (SendWindow.Piece piece; (piece = window.next()) != null; pieces++) {
                window.sent(piece, ++seq);
                air.add(new long[]{seq, piece.offset(), piece.length(), piece.ask() ? 1 : 0});
            }
            if (air.isEmpty()) { // silence
                probes++;
                SendWindow.Piece probe = window.probe(++seq);
                air.add(new long[]{seq, probe.offset(), 0, 1});
            }
            long[] piece = air.remove();
            if (dice.nextInt(100) < percent) continue;
            if (piece[1] == there) there += piece[2];
            if (piece[3] == 0 || dice.nextInt(100) < percent) continue;
            SendWindow.Heard now = window.answer((int) piece[0], there);
            if (now != SendWindow.Heard.NOTHING) heard = now;
        }
        check(there == total, "the whole file arrived with " + percent + "% lost");
        check(percent != 0 || (probes == 0 && seq == (total - from + 199) / 200), "nothing sent twice on a good link");
        SendWindow over = new SendWindow(500, 0);
        SendWindow.Piece first = over.next();
        over.sent(first, 1);
        over.sent(over.next(), 2);
        over.sent(over.next(), 3);
        check(over.next() == null && over.answer(1, 200) == SendWindow.Heard.NOTHING, "an answer nobody asked for");
        check(over.answer(3, -1) == SendWindow.Heard.OVER, "the watch gives up");
    }

    private static final long UPDATE_BEGIN_CRC = 0xA863CED2L;

    private static void runCardChecks() {
        String deep = "boltcard://program?url=https%3A%2F%2Fpay.example%2Fboltcards%2Fapi%2Fv1%2Fauth%3Fa%3Dabc";
        check("https://pay.example/boltcards/api/v1/auth?a=abc".equals(CardSetup.address(deep)), "card link of a wallet service");
        check("https://pay.example/x?a=1".equals(CardSetup.address(" https://pay.example/x?a=1\n")), "card link as pasted");
        for (String bad : new String[]{"", "hello", "http://pay.example/x", "boltcard://reset?url=https%3A%2F%2Fpay.example", "boltcard://program",
                "boltcard://program?url=http%3A%2F%2Fpay.example", "https://a:b@pay.example/", "https:///x", "javascript:alert(1)"}) {
            check(CardSetup.address(bad) == null, "accepted a card link: " + bad);
        }
        check("pay.example".equals(CardSetup.host("https://pay.example/x")), "card host");
        check("lnurlw://pay.example/s/1".equals(CardSetup.link("LNURLW://pay.example/s/1")), "card link in capitals");
        check(CardSetup.link("lnurlp://pay.example") == null && CardSetup.link("pay.example") == null, "other links");
        byte[] frame = Protocol.encodeCardSet(3, hex("04996c6a926980"), hex("0c3b25d92b38ae443229dd59ad34b85d"),
                hex("b45775776cb224c75bcde7ca3704e933"), "Daily", "lnurlw://wallet.example/x");
        byte[] want = hex("04996c6a9269800c3b25d92b38ae443229dd59ad34b85db45775776cb224c75bcde7ca3704e933"
                + "054461696c79" + "196c6e75726c773a2f2f77616c6c65742e6578616d706c652f78");
        check(Arrays.equals(Arrays.copyOfRange(frame, Protocol.HEADER_LEN, frame.length - Protocol.CRC_LEN), want), "card bytes");
        check(Protocol.decodeCardInfo(new byte[]{0}) == null, "no card");
        Protocol.CardInfo card = Protocol.decodeCardInfo(hex("01" + "0141" + "0162" + "023034"));
        check(card.name.equals("A") && card.host.equals("b") && card.uid.equals("04"), "card in the watch");
        try {
            Protocol.decodeCardInfo(hex("010541"));
            throw new AssertionError("accepted a cut card reply");
        } catch (IllegalArgumentException expected) {
            // right
        }
    }

    private static void runLocatorChecks() {
        check(!WatchLocator.shouldSearch(0) && !WatchLocator.shouldSearch(1), "a watch that answers is not searched for");
        check(WatchLocator.shouldSearch(WatchLocator.DIRECT_TRIES), "two failed connections start a search");
        check("2E:11:22:33:44:55".equals(WatchLocator.normalize(" 2e:11:22:33:44:55 ")), "address normalised");
        check(WatchLocator.normalize("2E:7E:49:0D:0C") == null && WatchLocator.normalize("zz:7E:49:0D:0C:6D") == null
                && WatchLocator.normalize(null) == null && WatchLocator.normalize("") == null, "malformed addresses refused");
        Set<String> tried = new HashSet<>();
        Set<String> heard = new LinkedHashSet<>(Arrays.asList("11:22:33:44:55:66", "2E:11:22:33:44:55"));
        check("2E:11:22:33:44:55".equals(WatchLocator.nextCandidate("2e:11:22:33:44:55", heard, tried)),
                "the saved address wins when the watch is back in range");
        check("11:22:33:44:55:66".equals(WatchLocator.nextCandidate("02:53:42:57:03:01", heard, tried)),
                "a different address is tried when the saved one is silent");
        tried.add("11:22:33:44:55:66");
        check("2E:11:22:33:44:55".equals(WatchLocator.nextCandidate("02:53:42:57:03:01", heard, tried)), "already tried is skipped");
        tried.add("2E:11:22:33:44:55");
        check(WatchLocator.nextCandidate("02:53:42:57:03:01", heard, tried) == null, "nothing left to try");
        Set<String> crowd = new LinkedHashSet<>(Arrays.asList("AA:00:00:00:00:01", "AA:00:00:00:00:02",
                "AA:00:00:00:00:03", "AA:00:00:00:00:04"));
        Set<String> spent = new HashSet<>(Arrays.asList("AA:00:00:00:00:01", "AA:00:00:00:00:02", "AA:00:00:00:00:03"));
        check(WatchLocator.nextCandidate("02:53:42:57:03:01", crowd, spent) == null,
                "a search gives up after " + WatchLocator.MAX_CANDIDATES + " strangers");
        check(WatchLocator.nextCandidate("AA:00:00:00:00:04", crowd, spent).equals("AA:00:00:00:00:04"),
                "but the saved address is always allowed");
    }

    /** Which apps reach the watch, and when a ringing call leaves it. */
    private static void runNotificationChecks() {
        AppFilter all = new AppFilter(null, null, true);
        check(all.allows("com.example.chat"), "every app is allowed by default");
        AppFilter quiet = all.with("com.example.signer", false);
        check(!quiet.allows("com.example.signer") && quiet.allows("com.example.chat"), "one app switched off");
        check(quiet.with("com.example.signer", true).allows("com.example.signer"), "and on again");
        AppFilter none = new AppFilter(null, null, false);
        check(!none.allows("com.example.new"), "all off covers apps installed later");
        AppFilter one = none.with("com.example.chat", true);
        check(one.allows("com.example.chat") && !one.allows("com.example.signer"), "only the chosen app");
        check(!all.allows("") && !all.allows(null), "no package, no notification");

        check(CallerNumber.looksLikeNumber("+39 055 123-4567") && CallerNumber.looksLikeNumber("\u2066(055) 1234567\u2069"), "a number is a number");
        check(!CallerNumber.looksLikeNumber("Anna 2") && !CallerNumber.looksLikeNumber("") && !CallerNumber.looksLikeNumber("+-"), "a name is not");
        check(CallerNumber.clean("\u2066+39 (055) 123-4567\u2069").equals("+390551234567"), "the number alone");

        RingingCalls calls = new RingingCalls();
        check(calls.posted("chat", false) == RingingCalls.Change.NONE, "a message is not a call");
        check(calls.posted("dialer", true) == RingingCalls.Change.RING, "an incoming call rings");
        check(calls.posted("dialer", true) == RingingCalls.Change.RINGING, "once only");
        check(calls.ringing().contains("dialer"), "it is known as ringing");
        check(calls.posted("dialer", false) == RingingCalls.Change.STOP, "answered on the phone: it stops");
        check(calls.posted("dialer", false) == RingingCalls.Change.NONE && calls.ringing().isEmpty(), "and stays stopped");
        calls.posted("dialer", true);
        calls.removed("dialer");
        check(calls.posted("dialer", true) == RingingCalls.Change.RING, "the next call rings again");
    }

    private static void storeChecks() {
        String mine = "ab".repeat(32);
        check("wss://relay.example.org".equals(Sources.normalize(" Relay.Example.org/ ")), "a bare name is a relay");
        check("https://a.example.org/store".equals(Sources.normalize("https://a.example.org/store//")), "catalogue without its slash");
        for (String bad : new String[]{"", "ws://relay.example.org", "http://a.example.org", "wss://", "relay", "wss://me@relay.example.org",
                "https://a.example.org/?q=1", "wss://a b.org", "javascript:alert(1)", "nsec1.example/#x"}) {
            check(Sources.normalize(bad) == null, "not an address: " + bad);
        }
        java.util.List<String> all = Sources.parse(Sources.DEFAULTS);
        check(all.size() == 4 && Sources.only(all, true).equals(java.util.List.of(Sources.CATALOG)), "default sources");
        check(Sources.suggested(all).isEmpty() && Sources.suggested(all.subList(1, 4)).equals(java.util.List.of(Sources.CATALOG)), "suggested sources");
        check(Sources.parse("wss://a.example.org\nwss://a.example.org/\nnonsense").size() == 1, "one address once");
        check(AppState.of(null, null, "1.0.0", mine) == AppState.MISSING, "app not on the watch");
        check(AppState.of("1.9.0", mine, "1.10.0", mine) == AppState.UPDATE, "1.10 is newer than 1.9");
        check(AppState.of("1.0.0-beta.2", mine, "1.0.0", mine) == AppState.UPDATE, "a release follows its beta");
        check(AppState.of("1.0.0", mine.toUpperCase(), "1.0.0", mine) == AppState.CURRENT, "same version");
        check(AppState.of("2.0.0", mine, "1.0.0", mine) == AppState.NEWER_ON_WATCH, "never offer a downgrade");
        check(AppState.of("1.0.0", "cd".repeat(32), "2.0.0", mine) == AppState.OTHER_AUTHOR, "another author is no update");

        byte[] id = "org.example.a".getBytes(java.nio.charset.StandardCharsets.UTF_8);
        java.io.ByteArrayOutputStream raw = new java.io.ByteArrayOutputStream();
        raw.write(2);
        raw.write(1);
        for (int i = 0; i < 32; i++) raw.write(0xAB);
        raw.write(id.length);
        raw.write(id, 0, id.length);
        raw.write(5);
        raw.write("1.2.3".getBytes(java.nio.charset.StandardCharsets.UTF_8), 0, 5);
        raw.write(1);
        raw.write('A');
        Protocol.AppEntry entry = Protocol.decodeAppEntry(raw.toByteArray());
        check(entry.count == 2 && entry.index == 1 && entry.author.equals(mine) && entry.id.equals("org.example.a")
                && entry.version.equals("1.2.3") && entry.name.equals("A"), "app entry");
        check(Protocol.decodeAppEntry(new byte[]{0, 0}).id == null, "no apps on the watch");
        for (int cut = 3; cut < raw.size(); cut++) {
            try {
                Protocol.decodeAppEntry(java.util.Arrays.copyOf(raw.toByteArray(), cut));
                throw new AssertionError("accepted an app entry cut at " + cut);
            } catch (IllegalArgumentException expected) {
                // right
            }
        }
        Protocol.NavMapWant want = Protocol.decodeNavMapWant(new byte[]{1, 1, 8, (byte) 0xFF});
        check(want.on && want.scene == 0xFF08, "map request with a scene");
        want = Protocol.decodeNavMapWant(new byte[]{0, 0, 0, 0});
        check(!want.on && want.scene == -1, "map request without a scene");
        try {
            Protocol.decodeNavMapWant(new byte[]{1});
            throw new AssertionError("accepted a cut map request");
        } catch (IllegalArgumentException expected) {
            // right
        }
        byte[] big = new byte[300 * 1024];
        check(!Protocol.chunkPayloads(1, Protocol.CHUNK_KIND_APP, big).isEmpty(), "apps may be larger than faces");
        try {
            Protocol.chunkPayloads(1, Protocol.CHUNK_KIND_WATCH_FACE, big);
            throw new AssertionError("face limit");
        } catch (IllegalArgumentException expected) {
            // right
        }
    }

    private static void runWorkoutTelemetryChecks() {
        Protocol.WorkoutStats ws = new Protocol.WorkoutStats(
                Protocol.WK_FLAG_ACTIVE | Protocol.WK_FLAG_RUNSTR | Protocol.WK_FLAG_HAS_HR,
                1, 1845, 6250, 1220, 1280, 462, 135, 295, 152, "RUNSTR");
        byte[] frame = Protocol.encodeWorkoutStats(42, ws);
        List<Protocol.Frame> decoded = new Protocol.StreamDecoder().feed(frame);
        check(decoded.size() == 1 && decoded.get(0).type == Protocol.MSG_WORKOUT_STATS && decoded.get(0).seq == 42,
                "workout stats frame round-trip");
        byte[] p = decoded.get(0).payload;
        check(p.length == 24 + 1 + 6 && p[0] == 1 && (p[1] & 0xFF) == ws.flags && p[2] == 1,
                "workout stats header fields");
        check(Protocol.decodeWorkoutStatsWant(new byte[]{1}) && !Protocol.decodeWorkoutStatsWant(new byte[]{0}),
                "workout stats want decode");
        check(Protocol.decodeWorkoutCmd(new byte[]{Protocol.WK_CMD_PAUSE}) == Protocol.WK_CMD_PAUSE,
                "workout cmd decode");

        Protocol.WorkoutStats parsed = RunstrWorkoutParser.parseNotification(
                "Running • LIVE", "5.40 km • 27:00 • 5:00/km • 380 kcal");
        check(parsed != null && parsed.distanceMeters == 5400 && parsed.durationSec == 1620
                && parsed.caloriesKcal == 380 && parsed.avgSpeedX100 == 1200
                && (parsed.flags & Protocol.WK_FLAG_RUNSTR) != 0,
                "RUNSTR notification parser");
        check(RunstrWorkoutParser.parseNotification("Alice", "zapped you 100 sats") == null,
                "RUNSTR parser ignores social notifications");
        check(RunstrWorkoutParser.isRunstrPackage("com.runstr.app") && !RunstrWorkoutParser.isRunstrPackage("dev.spellboundfit.kratos"),
                "RUNSTR package matcher");
    }

    /** The passphrase-sealed backup file: round trip, wrong passphrase, tampering, foreign files. */
    private static void backupChecks() {
        try {
            byte[] content = "{\"format\":\"spellboundfit-backup\",\"x\":\"ciao ✓\"}".getBytes(java.nio.charset.StandardCharsets.UTF_8);
            char[] pass = "correct horse".toCharArray();
            byte[] file = dev.spellboundfit.backup.BackupCrypto.seal(content, pass);
            check(dev.spellboundfit.backup.BackupCrypto.looksLikeBackup(file), "a backup looks like one");
            check(java.util.Arrays.equals(dev.spellboundfit.backup.BackupCrypto.open(file, "correct horse".toCharArray()), content), "backup round trip");
            byte[] again = dev.spellboundfit.backup.BackupCrypto.seal(content, pass);
            check(!java.util.Arrays.equals(file, again), "two backups of the same data differ (salt, nonce)");
            boolean refused = false;
            try {
                dev.spellboundfit.backup.BackupCrypto.open(file, "wrong horse!".toCharArray());
            } catch (dev.spellboundfit.backup.BackupCrypto.WrongPassphrase expected) {
                refused = true;
            }
            check(refused, "wrong passphrase refused");
            byte[] tampered = file.clone();
            tampered[tampered.length - 20] ^= 1;
            refused = false;
            try {
                dev.spellboundfit.backup.BackupCrypto.open(tampered, pass);
            } catch (java.security.GeneralSecurityException expected) {
                refused = true;
            }
            check(refused, "tampered backup refused");
            byte[] header = file.clone();
            header[10] ^= 1; // the salt is authenticated too
            refused = false;
            try {
                dev.spellboundfit.backup.BackupCrypto.open(header, pass);
            } catch (java.security.GeneralSecurityException expected) {
                refused = true;
            }
            check(refused, "changed header refused");
            check(!dev.spellboundfit.backup.BackupCrypto.looksLikeBackup("PK\u0003\u0004 not ours at all, a zip file perhaps".getBytes(java.nio.charset.StandardCharsets.ISO_8859_1)), "foreign file is not a backup");
            refused = false;
            try {
                dev.spellboundfit.backup.BackupCrypto.seal(content, "short".toCharArray());
            } catch (java.security.GeneralSecurityException expected) {
                refused = true;
            }
            check(refused, "short passphrase refused");
        } catch (Exception error) {
            throw new AssertionError("backup checks: " + error, error);
        }
    }

    private static void runUnitChecks() {
        backupChecks();
        storeChecks();
        runWorkoutTelemetryChecks();
        runLocatorChecks();
        runUpdateChecks();
        runCardChecks();
        runNotificationChecks();
        // 0. RFC 7748 Section 6.1 X25519 test vector (Alice <-> Bob shared secret)
        byte[] alicePriv = hex("77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a");
        byte[] alicePub = X25519.publicFromPrivate(alicePriv);
        check(Arrays.equals(alicePub, hex("8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a")),
                "RFC 7748 Alice public key");
        byte[] bobPriv = hex("5dab087e624a8a4b79e17f8b83800ee66f3bb1292618b6fd1c2f8b27ff88e0eb");
        byte[] bobPub = X25519.publicFromPrivate(bobPriv);
        check(Arrays.equals(bobPub, hex("de9edb7d7b7dc1b4d35b61c2ece435373f8343c85b78674dadfc7e146f882b4f")),
                "RFC 7748 Bob public key");
        byte[] sharedAB = X25519.scalarMult(alicePriv, bobPub);
        byte[] sharedBA = X25519.scalarMult(bobPriv, alicePub);
        check(Arrays.equals(sharedAB, sharedBA)
                        && Arrays.equals(sharedAB, hex("4a5d9d5ba4ce2de1728e3bf480350f25e07e21c947d19e3376f09b3c1e161742")),
                "RFC 7748 X25519 shared secret");
        check(Protocol.FEATURE_GNSS == 4 && Protocol.FEATURE_AUTO_BRIGHTNESS == 8
                        && Protocol.FEATURE_IMU == 32 && Protocol.FEATURE_BAROMETER == 64
                        && Protocol.FEATURE_MAGNETOMETER == 128,
                "Protocol feature bits non-colliding");
        // 1. IEEE CRC-32 check value
        byte[] digits = "123456789".getBytes(StandardCharsets.US_ASCII);
        check(Protocol.crc32(digits, 0, digits.length) == 0xCBF43926L, "CRC32 check");

        // 2. RFC 8439 ChaCha20-Poly1305 AEAD vector
        byte[] key = new byte[32];
        for (int i = 0; i < 32; i++) key[i] = (byte) (0x80 + i);
        byte[] nonce = hex("070000004041424344454647");
        byte[] aad = hex("50515253c0c1c2c3c4c5c6c7");
        byte[] pt = ("Ladies and Gentlemen of the class of '99: "
                + "If I could offer you only one tip for the future, sunscreen would be it.")
                .getBytes(StandardCharsets.US_ASCII);
        byte[] ct = SecureLink.chacha20Xor(key, 1, nonce, pt);
        byte[] tag = SecureLink.aeadTag(key, nonce, aad, ct);
        check(Arrays.equals(tag, hex("1ae10b594f09e26a7e902ecbd0600691")), "RFC 8439 tag");

        // 2b. FIPS 140-3 power-on self-test (NIST SP 800-38D AES-256-GCM + RFC 4231 HMAC-SHA256)
        SecureLink.verifyFipsSelfTest();

        // 3. Roadstr English & Italian parsing
        RoadstrParser.NavInstruction en = RoadstrParser.parse(
                "Roadstr", "Turn right in 400 m onto Main Street • ETA 5 min");
        check(en != null && en.maneuver == Protocol.NAV_RIGHT && en.distanceMeters == 400
                && en.etaMin == 5 && "Main Street".equals(en.street), "Roadstr EN");

        RoadstrParser.NavInstruction it = RoadstrParser.parse(
                "Rotonda tra 1,5 km", "Prendi la 3a uscita su Via Emilia (Arrivo 11 min)");
        check(it != null && it.maneuver == Protocol.NAV_ROUNDABOUT && it.roundaboutExit == 3
                && it.distanceMeters == 1500 && it.etaMin == 11
                && "Via Emilia".equals(it.street), "Roadstr IT");

        // 3b. Untrusted numbers never crash the listener and saturate at the wire field size.
        RoadstrParser.NavInstruction huge = RoadstrParser.parse("Turn left", "ETA 99999999999 min");
        check(huge != null && huge.etaMin == 0xFFFF, "Roadstr ETA saturates instead of throwing");
        RoadstrParser.NavInstruction wide = RoadstrParser.parse("Turn left", "ETA 70000 min");
        check(wide != null && wide.etaMin == 0xFFFF, "Roadstr ETA clamps to u16");
        RoadstrParser.NavInstruction exit = RoadstrParser.parse("Roundabout", "take the 99999999999th exit");
        check(exit != null && exit.roundaboutExit == 0xFF, "Roadstr exit clamps to u8");
        RoadstrParser.NavInstruction far = RoadstrParser.parse("Turn right", "in 99999999999 km");
        check(far != null && far.distanceMeters == 0xFFFFFFFFL, "Roadstr distance clamps to u32");
        check(RoadstrParser.parse("Traffic ahead", "12 min left") == null,
                "remaining time is not a left turn");
        RoadstrParser.NavInstruction realLeft = RoadstrParser.parse("Turn left", "3 km left • ETA 9 min");
        check(realLeft != null && realLeft.maneuver == Protocol.NAV_LEFT && realLeft.etaMin == 9,
                "a real left turn still parses next to a remaining distance");

        // 3c. Roadstr's ongoing notification: title = instruction, body = distance.
        RoadstrParser.NavInstruction ramp = RoadstrParser.parseGuidance("Prendi la rampa su A14", "350 m");
        check(ramp != null && ramp.maneuver == Protocol.NAV_STRAIGHT && ramp.distanceMeters == 350
                && "Prendi la rampa su A14".equals(ramp.street), "an unknown manoeuvre keeps its text");
        check(RoadstrParser.parseGuidance("Svolta netta a destra su Via Roma", "80 m").maneuver == Protocol.NAV_SHARP_RIGHT,
                "Roadstr sharp right IT");
        check(RoadstrParser.parseGuidance("Keep left", "1.2 km").maneuver == Protocol.NAV_SLIGHT_LEFT, "keep left");
        check(RoadstrParser.parseGuidance("Roadstr is running", "Background location") == null, "not guidance");

        // 4. Protocol encode/decode with corruption recovery
        byte[] good = Protocol.encodeNotifyDismiss(9, 777L);
        byte[] bad = Protocol.encodeNavClear(10);
        bad[bad.length - 1] ^= (byte) 0xFF;
        Protocol.StreamDecoder dec = new Protocol.StreamDecoder();
        byte[] combined = new byte[bad.length + good.length];
        System.arraycopy(bad, 0, combined, 0, bad.length);
        System.arraycopy(good, 0, combined, bad.length, good.length);
        List<Protocol.Frame> frames = dec.feed(combined);
        check(dec.crcErrors == 1 && frames.size() == 1 && frames.get(0).seq == 9, "StreamDecoder");

        byte[] record = Records.encode(good);
        Records decoder = new Records();
        check(decoder.feed(Arrays.copyOfRange(record, 0, 1)).isEmpty(), "Split record length");
        check(decoder.feed(Arrays.copyOfRange(record, 1, 7)).isEmpty(), "Split record body");
        check(Arrays.equals(decoder.feed(Arrays.copyOfRange(record, 7, record.length)).get(0), good),
                "Complete split record");
        byte[] max = Protocol.encodeNotifyPost(10, 5, 5, "a".repeat(90), "t".repeat(90),
                "è".repeat(90), Arrays.asList("a".repeat(30), "b".repeat(30), "c".repeat(30), "d".repeat(30)));
        check(new Protocol.StreamDecoder().feed(max).size() == 1, "Bounded notification with four actions");

        runHealthChecks();
        runNostrChecks();
    }

    /** The health history reply as the Go watch writes it (health_history.go), and the Biostats grouping. */
    private static void runHealthChecks() {
        byte[] query = Protocol.encodeHealthQuery(7, 300);
        check(query[3] == Protocol.MSG_HEALTH_QUERY && query.length == 8 + 4 + 4
                && (query[8] & 0xFF) == 44 && query[9] == 1, "Health query frame");
        java.nio.ByteBuffer reply = java.nio.ByteBuffer.allocate(10 + 16).order(java.nio.ByteOrder.LITTLE_ENDIAN);
        long t = java.time.ZonedDateTime.of(2026, 12, 13, 9, 7, 0, 0, java.time.ZoneId.of("Europe/Rome")).toEpochSecond();
        reply.put((byte) 2).put((byte) 1).putInt(300).putInt(310);
        reply.putInt((int) t).put((byte) 1).put((byte) 0).putShort((short) 58);
        reply.putInt((int) (t - 420)).put((byte) 2).put((byte) 0).putShort((short) 512);
        Protocol.HealthBatch batch = Protocol.decodeHealthRecords(reply.array());
        check(batch.more && batch.first == 300 && batch.total == 310 && batch.count() == 2
                && batch.times[0] == t && batch.kinds[0] == 1 && batch.values[0] == 58
                && batch.kinds[1] == 2 && batch.values[1] == 512, "Health records decode");
        byte[] bad = reply.array().clone();
        bad[0] = 3;
        boolean rejected = false;
        try {
            Protocol.decodeHealthRecords(bad);
        } catch (IllegalArgumentException expected) {
            rejected = true;
        }
        check(rejected, "Health reply with a wrong count is rejected");

        java.time.ZoneId rome = java.time.ZoneId.of("Europe/Rome");
        dev.spellboundfit.health.HealthStore.Snapshot data = new dev.spellboundfit.health.HealthStore.Snapshot(
                new long[]{t, t + 300, t - 420, t + 86400},
                new byte[]{1, 1, 2, 2}, new int[]{58, 70, 512, 100}, 4);
        java.time.LocalDate day = java.time.LocalDate.of(2026, 12, 13);
        dev.spellboundfit.health.HealthStats d = dev.spellboundfit.health.HealthStats.compute(data,
                dev.spellboundfit.health.HealthStats.Period.DAY, day, rome);
        check(d.totalSteps == 512 && d.steps[9] == 512 && d.hrMeasurements == 2 && d.hrLow == 58
                && d.hrHigh == 70 && d.hrCount[9] == 2 && d.dayPoints.size() == 2
                && d.zones[0] == 1 && d.zones[1] == 1, "Biostats day view");
        dev.spellboundfit.health.HealthStats w = dev.spellboundfit.health.HealthStats.compute(data,
                dev.spellboundfit.health.HealthStats.Period.WEEK, day, rome);
        // 13 Dec 2026 is a Sunday: the week starts on Monday the 7th; the 14th is outside.
        check(w.start.equals(java.time.LocalDate.of(2026, 12, 7)) && w.steps[6] == 512 && w.totalSteps == 512
                && Math.abs(w.hrAvg[6] - 64) < 1e-9, "Biostats week view");
        dev.spellboundfit.health.HealthStats y = dev.spellboundfit.health.HealthStats.compute(data,
                dev.spellboundfit.health.HealthStats.Period.YEAR, day, rome);
        check(y.buckets == 12 && y.steps[11] == 612 && y.daysWithSteps == 2, "Biostats year view");
    }

    private static String toHex(byte[] b) {
        StringBuilder sb = new StringBuilder();
        for (byte x : b) sb.append(String.format("%02x", x & 0xFF));
        return sb.toString();
    }

    private static void expect(String pkg, String title, String body, String client, int category, long sats) {
        NostrNotificationClassifier.Result r = NostrNotificationClassifier.classify(pkg, title, body);
        check(r != null, "classified: " + pkg + " / " + body);
        check(client.equals(r.client) && r.category == category && r.amountSats == sats,
                "classified as " + client + "/" + category + "/" + sats + ": " + body
                        + " (got " + r.client + "/" + r.category + "/" + r.amountSats + ")");
    }

    private static void expectNone(String pkg, String title, String body) {
        check(NostrNotificationClassifier.classify(pkg, title, body) == null,
                "stays a generic notification: " + pkg + " / " + body);
    }

    private static void runNostrChecks() {
        final int like = Protocol.NOTIFY_CAT_LIKE;
        final int comment = Protocol.NOTIFY_CAT_COMMENT;
        final int zap = Protocol.NOTIFY_CAT_ZAP;
        final String mia = "app.mialuna.social";
        final String out = "com.librenostr.android";

        // Wire format: the trailer is optional, and identical to the Python encoder's bytes.
        byte[] generic = Protocol.encodeNotifyPost(7, 42, 1795255200L, "Mialuna", "luna",
                "sent you 21,000 sats", Arrays.asList("Open"));
        byte[] explicitGeneric = Protocol.encodeNotifyPost(7, 42, 1795255200L, "Mialuna", "luna",
                "sent you 21,000 sats", Arrays.asList("Open"), Protocol.NOTIFY_CAT_GENERIC, 0L);
        check(Arrays.equals(generic, explicitGeneric), "generic overload is byte-identical");
        check(toHex(generic).equals("53420120070030002a000000a06b016b074d69616c756e61046c756e611473656e74"
                + "20796f752032312c303030207361747301044f70656eee4c9580"), "generic frame matches Python");
        byte[] zapFrame = Protocol.encodeNotifyPost(7, 42, 1795255200L, "Mialuna", "luna",
                "sent you 21,000 sats", Arrays.asList("Open"), Protocol.NOTIFY_CAT_ZAP, 21000L);
        check(toHex(zapFrame).equals("53420120070035002a000000a06b016b074d69616c756e61046c756e611473656e74"
                + "20796f752032312c303030207361747301044f70656e0308520000c75c7e07"), "zap frame matches Python");
        check(zapFrame.length == generic.length + 5, "trailer is exactly 5 bytes");
        byte[] huge = Protocol.encodeNotifyPost(1, 1, 1, "Nostr", "t", "b", null, zap, 1L << 40);
        check(new Protocol.StreamDecoder().feed(huge).size() == 1, "oversized amount clamps to u32");
        byte[] fullBody = Protocol.encodeNotifyPost(1, 1, 1, "a".repeat(90), "t".repeat(90),
                "x".repeat(300), Arrays.asList("a".repeat(30), "b".repeat(30), "c".repeat(30), "d".repeat(30)),
                zap, 21000L);
        check(new Protocol.StreamDecoder().feed(fullBody).size() == 1, "trailer still fits a maximal notification");

        // Reply mask, call category and long bodies (watch_bridge.go decodes them).
        String longBody = "Ciao è ".repeat(120); // 840 bytes, two-byte characters inside
        Protocol.NotifyPost post = Protocol.encodeNotifyPostParts(1, 9, 1, "WhatsApp", "Anna", longBody,
                Arrays.asList("Rispondi", "Segna come letto"), Protocol.NOTIFY_CAT_GENERIC, 0L, 0b111, false);
        List<Protocol.Frame> pf = new Protocol.StreamDecoder().feed(post.frame);
        check(pf.size() == 1 && post.bodyBytes > 127, "a post carries as much body as fits");
        byte[] pp = pf.get(0).payload;
        check(pp[pp.length - 1] == 0b011 && pp[pp.length - 6] == Protocol.NOTIFY_CAT_GENERIC,
                "reply mask follows the trailer, cut to the actions present");
        byte[] quiet = new Protocol.StreamDecoder().feed(Protocol.encodeNotifyPostParts(1, 11, 1, "Kratos", "Running • LIVE",
                "5.01 km", Arrays.asList("Pause", "Lap", "Stop", "Note"), Protocol.NOTIFY_CAT_GENERIC, 0L, 0b1000, true).frame)
                .get(0).payload;
        check((quiet[quiet.length - 1] & 0xFF) == 0x88, "a silent update sets bit 7 of the mask byte");
        java.util.concurrent.atomic.AtomicInteger seqs = new java.util.concurrent.atomic.AtomicInteger(2);
        List<byte[]> more = Protocol.encodeNotifyMore(seqs::getAndIncrement, 9, longBody, post.bodyBytes);
        java.io.ByteArrayOutputStream rebuilt = new java.io.ByteArrayOutputStream();
        byte[] utf = longBody.getBytes(java.nio.charset.StandardCharsets.UTF_8);
        rebuilt.write(utf, 0, post.bodyBytes);
        for (byte[] m : more) {
            List<Protocol.Frame> mf = new Protocol.StreamDecoder().feed(m);
            check(mf.size() == 1 && mf.get(0).type == Protocol.MSG_NOTIFY_MORE, "continuation frame");
            byte[] mp = mf.get(0).payload;
            check(new String(mp, 4, mp.length - 4, java.nio.charset.StandardCharsets.UTF_8)
                    .getBytes(java.nio.charset.StandardCharsets.UTF_8).length == mp.length - 4, "continuation cut on a character");
            rebuilt.write(mp, 4, mp.length - 4);
        }
        check(new String(rebuilt.toByteArray(), java.nio.charset.StandardCharsets.UTF_8).equals(longBody),
                "post plus continuations rebuild the whole body");
        Protocol.NotifyPost callPost = Protocol.encodeNotifyPostParts(1, 10, 1, "Telefono", "Mamma",
                "Chiamata in arrivo", Arrays.asList("Rifiuta", "Rispondi"), Protocol.NOTIFY_CAT_CALL, 0L, 0, false);
        byte[] cp = new Protocol.StreamDecoder().feed(callPost.frame).get(0).payload;
        check(cp[cp.length - 5] == Protocol.NOTIFY_CAT_CALL, "call category in the trailer, no mask");
        byte[] reply = {11, 0, 0, 0, 1, 3, 'S', (byte) 0xC3, (byte) 0xAC};
        Protocol.NotifyActionEvent ev = Protocol.decodeNotifyReply(reply);
        check(ev.notifId == 11 && ev.actionIndex == 1 && "Sì".equals(ev.replyText), "reply from the watch");
        check(Protocol.decodeNotifyAction(new byte[]{11, 0, 0, 0, 2}).replyText == null, "plain action has no text");

        // Dictation: the watch's frames, and the same IMA ADPCM vector as audio_dsp_test.go.
        byte[] vs = {7, 0, 0, 0, 11, 0, 0, 0, 1, (byte) 0x80, 0x3E, 1, 5, 'i', 't', '-', 'I', 'T'};
        Protocol.VoiceStart start = Protocol.decodeVoiceStart(vs);
        check(start.session == 7 && start.notificationId == 11 && start.action == 1 && start.sampleRate == 16000
                && start.codec == Protocol.VOICE_CODEC_IMA && "it-IT".equals(start.language), "voice start");
        byte[] vd = {7, 0, 0, 0, 2, 0, 9, 0, 0, 0, 0, 0x70, 0x77, (byte) 0xF7, (byte) 0x8F, 0x05};
        Protocol.VoiceData data = Protocol.decodeVoiceData(vd);
        check(data.session == 7 && data.seq == 2
                && Arrays.equals(data.pcm, new short[]{0, 11, 41, 104, 240, -53, -684, -774, 130}), "IMA ADPCM like the watch");
        long[] end = Protocol.decodeVoiceEnd(new byte[]{7, 0, 0, 0, 1});
        check(end[0] == 7 && end[1] == 1, "voice end");
        byte[] vt = new Protocol.StreamDecoder().feed(Protocol.encodeVoiceText(3, 7, Protocol.VOICE_TEXT_FINAL, "Arrivo tra cinque minuti")).get(0).payload;
        check(vt[0] == 7 && vt[4] == Protocol.VOICE_TEXT_FINAL
                && "Arrivo tra cinque minuti".equals(new String(vt, 5, vt.length - 5, java.nio.charset.StandardCharsets.UTF_8)), "voice text");
        StringBuilder longText = new StringBuilder();
        for (int i = 0; i < 300; i++) longText.append('è');
        byte[] cut = new Protocol.StreamDecoder().feed(Protocol.encodeVoiceText(3, 7, 0, longText.toString())).get(0).payload;
        check(cut.length - 5 <= 240 && (cut.length - 5) % 2 == 0, "voice text cut on a character");
        check(new Protocol.StreamDecoder().feed(Protocol.encodeCallsPair(4)).get(0).type == Protocol.MSG_CALLS_PAIR, "calls pair");
        Protocol.Frame result = new Protocol.StreamDecoder().feed(Protocol.encodeNotifyResult(5, 11, 1, false)).get(0);
        check(result.type == Protocol.MSG_NOTIFY_RESULT && Arrays.equals(result.payload, new byte[]{11, 0, 0, 0, 1, 0}), "action result");
        Protocol.Frame language = new Protocol.StreamDecoder().feed(Protocol.encodeLanguage(6, "it")).get(0);
        java.util.Random random = new java.util.Random(1);
        short[] room = new short[48000], hum = new short[48000], words = new short[48000];
        for (int i = 0; i < room.length; i++) {
            int offset = 4000 - i / 12; // the watch's microphone settles after it opens
            room[i] = (short) (offset + random.nextGaussian() * 30);
            hum[i] = (short) (Math.sin(i * 2 * Math.PI * 160 / 16000) * 3000);
            boolean voiced = i / 3200 % 3 == 1;
            words[i] = (short) (random.nextGaussian() * 30 + (voiced ? Math.sin(i * 2 * Math.PI * 220 / 16000) * 400 : 0));
        }
        check(!dev.spellboundfit.service.SpeechGate.hasSpeech(new short[0])
                && !dev.spellboundfit.service.SpeechGate.hasSpeech(new short[48000])
                && !dev.spellboundfit.service.SpeechGate.hasSpeech(room)
                && !dev.spellboundfit.service.SpeechGate.hasSpeech(hum), "nothing said");
        check(dev.spellboundfit.service.SpeechGate.hasSpeech(words), "quiet speech is heard");
        check(language.type == Protocol.MSG_LANGUAGE && Arrays.equals(language.payload, new byte[]{'i', 't'}), "language");

        // Mialuna: the clients' own localized phrases.
        expect(mia, "luna", "reacted to your moment", "Mialuna", like, 0);
        // Kratos (SpellboundNotificationService.ts): Nostr alerts animate, workout cards do not.
        String kratos = "dev.spellboundfit.kratos";
        expect(kratos, "anna", "zapped you 2,100 sats: great run", "Kratos", Protocol.NOTIFY_CAT_ZAP, 2100);
        expect(kratos, "anna", "liked your Morning Run", "Kratos", like, 0);
        expect(kratos, "anna", "commented: well done", "Kratos", Protocol.NOTIFY_CAT_COMMENT, 0);
        for (String[] card : new String[][]{
                {"Running • LIVE", "5.01 km • 27:10 • 5:25/km • +42m"},
                {"Running • Split 5 (5 km)", "5:25/km • +42m"},
                {"Running Complete", "10.02 km in 54:10 • 5:24/km"}}) {
            check(NostrNotificationClassifier.classify(kratos, card[0], card[1]) == null, "workout card: " + card[0]);
        }
        expect(mia, "luna", "ha reagito a un tuo momento", "Mialuna", like, 0);
        expect(mia, "luna", "reaccionó a tu momento", "Mialuna", like, 0);
        expect(mia, "luna", "a réagi à ton moment", "Mialuna", like, 0);
        expect(mia, "luna", "hat auf deinen Moment reagiert", "Mialuna", like, 0);
        expect(mia, "luna", "reagiu ao teu momento", "Mialuna", like, 0);
        expect(mia, "luna", "liked your story", "Mialuna", like, 0);
        expect(mia + ".debug", "luna", "ha messo mi piace alla tua storia", "Mialuna", like, 0);
        expect(mia, "luna", "gefällt deine Story", "Mialuna", like, 0);
        expect(mia, "luna", "commented: great shot, zapped you 5 sats!", "Mialuna", comment, 0);
        expect(mia, "luna", "ha commentato: bellissima", "Mialuna", comment, 0);
        expect(mia, "luna", "comentó: ¡qué foto!", "Mialuna", comment, 0);
        expect(mia, "luna", "a commenté : superbe", "Mialuna", comment, 0);
        expect(mia, "luna", "hat kommentiert: toll", "Mialuna", comment, 0);
        expect(mia, "luna", "comentou: linda", "Mialuna", comment, 0);
        expect(mia, "luna", "sent you 21000 sats", "Mialuna", zap, 21000);
        expect(mia, "luna", "sent you 21,000 sats: thanks!", "Mialuna", zap, 21000);
        expect(mia, "luna", "ti ha inviato 2100 sats", "Mialuna", zap, 2100);
        expect(mia, "luna", "te envió 500 sats: gracias", "Mialuna", zap, 500);
        expect(mia, "luna", "t'a envoyé 1\u202f000 sats", "Mialuna", zap, 1000);
        expect(mia, "luna", "hat dir 42 sats gesendet", "Mialuna", zap, 42);
        expect(mia, "luna", "enviou-te 1.000.000 sats", "Mialuna", zap, 1000000);
        expect(mia, "luna", "sent you a zap", "Mialuna", zap, 0);
        expect(mia, "luna", "ti ha inviato uno zap", "Mialuna", zap, 0);

        // Outkast's own wording (arrives through a companion notifier app).
        expect(out, "satoshi", "liked your note", "Outkast", like, 0);
        expect(out, "satoshi", "reposted your note and reacted ❤", "Outkast", like, 0);
        expect(out, "satoshi", "replied to your note", "Outkast", comment, 0);
        expect(out, "satoshi", "mentioned you in a note", "Outkast", comment, 0);
        expect(out, "satoshi", "zapped your note", "Outkast", zap, 0);
        expect(out, "satoshi", "zapped your note for a total of 21,000 sats", "Outkast", zap, 21000);
        expect(out, "satoshi", "zapped a note you were mentioned in for 2.1k sats", "Outkast", zap, 2100);
        expect("com.librenostr.android.debug", "satoshi", "zapped your note for a total of 1 000 000 sats",
                "Outkast", zap, 1000000);
        expect(out, "satoshi", "Zapped your note for 1,5M sats", "Outkast", zap, 1500000);
        expect("com.example.nostrpush", "satoshi", "liked your note", "Nostr", like, 0);

        // Things that must stay generic: private messages, follows, other apps.
        expectNone(mia, "luna", "sent you a private message");
        expectNone(mia, "luna", "hat dir eine private Nachricht gesendet");
        expectNone(mia, "luna", "started following you");
        expectNone(mia, "Mialuna", "3 new notifications");
        expectNone("com.whatsapp", "Luna", "liked your note");
        expectNone("com.android.shop", "Shop", "You received 5 sats of free shipping");
        expectNone(mia, "luna", "");
        check(NostrNotificationClassifier.classify(null, "x", "zapped your note") == null, "null package");

        check(NostrNotificationClassifier.amountSats("no number sats") == 0L, "amount needs digits");
        check(NostrNotificationClassifier.amountSats("99999999999 sats") == 0xFFFFFFFFL, "amount clamps");
        check(NostrNotificationClassifier.amountSats("21 sats and 5 sats") == 21L, "first amount wins");
        check(NostrNotificationClassifier.amountSats("21000 msats") == 21L, "millisats are divided by 1000");
        check(NostrNotificationClassifier.amountSats("21 msat") == 0L, "sub-sat zaps round down to unknown");
        check(NostrNotificationClassifier.amountSats("1,5M sats") == 1500000L, "M before sats is still mega");
        expect(out, "satoshi", "zapped your note for 21,000,000 msats", "Outkast", zap, 21000);

        // The Effects tab sends exactly what the clients would post; it must classify the same.
        expect(mia, "luna", "sent you 21,000 sats", "Mialuna", zap, 21000);
        expect(out, "npub1q...z4p", "zapped your note for a total of 1,000,000 sats", "Outkast", zap, 1000000);
        expect(mia, "giulia", "liked your story", "Mialuna", like, 0);

        // M5: Universal client-agnostic Nostr adapters (Amethyst, Primal, Firewisp/T-BONE)
        expect("com.vitorpamplona.amethyst", "satoshi", "zapped your note for 21,000 sats", "Amethyst", zap, 21000);
        expect("net.primal.android", "satoshi", "zapped you 21,000 sats", "Primal", zap, 21000);
        expect("org.firewisp.app", "alice", "liked your note", "Firewisp", like, 0);
        expect("org.tbone.nostr", "bob", "mentioned you in a note", "Firewisp", comment, 0);

        // M5: Normalized event schema (millisats + explicit PARSED_NOTIFICATION status, never verified)
        NostrClientRegistry reg = NostrClientRegistry.createDefault();
        long t0 = 1796750400L;
        NostrEventModel.NormalizedEvent zOutkast = reg.classifyNotification(
                out, "satoshi", "zapped your note for a total of 21,000 sats", t0, "k1");
        NostrEventModel.NormalizedEvent zAmethyst = reg.classifyNotification(
                "com.vitorpamplona.amethyst", "Satoshi", "zapped your note for 21,000 sats", t0 + 3, "k2");
        NostrEventModel.NormalizedEvent zPrimal = reg.classifyNotification(
                "net.primal.android", "@satoshi", "zapped you 21000 sats", t0 + 5, "k3");
        check(zOutkast != null && zAmethyst != null && zPrimal != null, "all 3 clients classified");
        check(zOutkast.amountMsat == 21_000_000L, "millisat precision preserved");
        check(zOutkast.verificationStatus == NostrEventModel.VerificationStatus.PARSED_NOTIFICATION
                && !zOutkast.isCryptographicallyVerified(), "parsed notification never marked verified");

        // M5 acceptance: same zap across Outkast, Amethyst and Primal produces ONE animation
        NostrEventModel.Deduplicator dedup = new NostrEventModel.Deduplicator(120L);
        check(dedup.admit(zOutkast), "first client observation admitted");
        check(!dedup.admit(zAmethyst), "second client duplicate suppressed");
        check(!dedup.admit(zPrimal), "third client duplicate suppressed");

        // Level 3 cooperating client report deduplicates against Level 2 and stays TRUSTED_CLIENT_REPORT
        String evId = "a".repeat(64);
        NostrEventModel.NormalizedEvent l3 = reg.fromClientReport(
                out, "Outkast", evId, "b".repeat(64), "", "satoshi",
                9735, NostrEventModel.InteractionType.ZAP, "c".repeat(64), t0 + 6, "nice!", 21_000_000L);
        check(l3 != null && l3.verificationStatus == NostrEventModel.VerificationStatus.TRUSTED_CLIENT_REPORT
                && !l3.isCryptographicallyVerified(), "Level 3 report carries TRUSTED_CLIENT_REPORT");
        check(!dedup.admit(l3), "Level 3 report for same zap does not double-animate");

        // Distinct zap (different amount or outside window) is admitted normally
        NostrEventModel.NormalizedEvent zOther = reg.classifyNotification(
                mia, "satoshi", "sent you 1000 sats", t0 + 7, "k4");
        check(dedup.admit(zOther), "distinct zap amount admitted");
        NostrEventModel.NormalizedEvent zLater = reg.classifyNotification(
                out, "satoshi", "zapped your note for a total of 21,000 sats", t0 + 200, "k5");
        check(dedup.admit(zLater), "repeat zap outside dedup window admitted");

        // M7: Mode A MediaSession selector (AUXIO preferred default; never disrupts active Fountain/AntennaPod/Clio)
        long playPauseNext = MediaSessionSelector.ACTION_PLAY | MediaSessionSelector.ACTION_PAUSE
                | MediaSessionSelector.ACTION_SKIP_TO_NEXT;
        MediaSessionSelector.SessionSnapshot auxioPaused = new MediaSessionSelector.SessionSnapshot(
                MediaSessionSelector.PKG_AUXIO, Protocol.MEDIA_STATE_PAUSED, playPauseNext, 12, 200, 100,
                "Track A", "Artist", "Album", 1000L);
        MediaSessionSelector.SessionSnapshot otherPaused = new MediaSessionSelector.SessionSnapshot(
                "com.example.music", Protocol.MEDIA_STATE_PAUSED, playPauseNext, 5, 180, 100,
                "Track B", "Other", "Album", 2000L);
        MediaSessionSelector.SessionSnapshot selIdle = MediaSessionSelector.select(
                Arrays.asList(otherPaused, auxioPaused), MediaSessionSelector.PKG_AUXIO);
        check(selIdle == auxioPaused, "AUXIO preferred among idle music sessions");

        MediaSessionSelector.SessionSnapshot fountainPlaying = new MediaSessionSelector.SessionSnapshot(
                MediaSessionSelector.PKG_FOUNTAIN, Protocol.MEDIA_STATE_PLAYING,
                playPauseNext | MediaSessionSelector.ACTION_SEEK_TO, 300, 3600, 125,
                "Bitcoin Pod", "Fountain", "Show", 1500L);
        MediaSessionSelector.SessionSnapshot selActive = MediaSessionSelector.select(
                Arrays.asList(auxioPaused, fountainPlaying), MediaSessionSelector.PKG_AUXIO);
        check(selActive == fountainPlaying, "active Fountain podcast not interrupted by AUXIO");
        check(MediaSessionSelector.profileForPackage(MediaSessionSelector.PKG_ANTENNAPOD).mediaKind
                == Protocol.MEDIA_KIND_PODCAST, "AntennaPod classified as podcast");
        check(MediaSessionSelector.profileForPackage(MediaSessionSelector.PKG_CLIO).mediaKind
                == Protocol.MEDIA_KIND_AUDIOBOOK, "Clio classified as audiobook");

        byte[] mediaFrame = MediaSessionSelector.encodeSnapshot(12, fountainPlaying, true);
        List<Protocol.Frame> mf = new Protocol.StreamDecoder().feed(mediaFrame);
        check(mf.size() == 1 && mf.get(0).type == Protocol.MSG_MEDIA_STATE, "MSG_MEDIA_STATE wire framing");
        byte[] cmdFrame = Protocol.encodeMediaCommand(13, Protocol.MEDIA_CMD_SKIP_FWD, 30);
        List<Protocol.Frame> cf = new Protocol.StreamDecoder().feed(cmdFrame);
        check(cf.size() == 1 && Protocol.decodeMediaCommand(cf.get(0).payload).arg == 30, "MSG_MEDIA_CMD roundtrip");

        // M9: RUNSTR local-first workout import, checksum validation, UUID deduplication & NIP-101e draft
        RunstrImportBridge.WorkoutRecord seedRec = new RunstrImportBridge.WorkoutRecord(
                RunstrImportBridge.SCHEMA_V1, "123e4567-e89b-42d3-a456-426614174000",
                "spellboundos-pw3", "watch-local", "running", "Morning 5K",
                1796800000L, 1500L, 5000.0, 6200L, 152, true, "");
        RunstrImportBridge.WorkoutRecord validRec = new RunstrImportBridge.WorkoutRecord(
                seedRec.schema, seedRec.workoutUuid, seedRec.origin, seedRec.sensorProvenance,
                seedRec.exerciseType, seedRec.title, seedRec.startedAtSec, seedRec.movingSec,
                seedRec.distanceMeters, seedRec.totalSteps, seedRec.avgHrBpm, seedRec.hasGpsRoute,
                seedRec.expectedChecksum());
        RunstrImportBridge.ImportLedger ledger = new RunstrImportBridge.ImportLedger();
        check(ledger.registerForLocalImport(validRec) == RunstrImportBridge.ImportOutcome.IMPORTED_LOCAL,
                "first RUNSTR workout imported locally");
        check(ledger.registerForLocalImport(validRec) == RunstrImportBridge.ImportOutcome.DUPLICATE_UUID_SKIPPED,
                "duplicate RUNSTR workout UUID skipped");
        check(ledger.registerForLocalImport(seedRec) == RunstrImportBridge.ImportOutcome.REJECTED_INVALID,
                "tampered/missing checksum RUNSTR workout rejected");
        String draft1301 = RunstrImportBridge.buildLocalNip101eDraftJson(validRec);
        check(draft1301.contains("\"kind\":1301") && draft1301.contains(validRec.workoutUuid)
                && draft1301.contains("\"local_draft_only\":true"), "RUNSTR local NIP-101e draft valid");
    }

    private static void sendPkt(DataOutputStream out, byte[] data) throws Exception {
        out.writeByte(data.length & 0xFF);
        out.writeByte((data.length >> 8) & 0xFF);
        out.write(data);
        out.flush();
    }

    private static byte[] recvPkt(DataInputStream in) throws Exception {
        int lo = in.readUnsignedByte();
        int hi = in.readUnsignedByte();
        int len = lo | (hi << 8);
        byte[] buf = new byte[len];
        in.readFully(buf);
        return buf;
    }

    private static void runInteropMode() throws Exception {
        byte[] psk = new byte[32];
        for (int i = 0; i < 32; i++) psk[i] = (byte) (0x33 + i);
        byte[] phoneNonce = new byte[16];
        for (int i = 0; i < 16; i++) phoneNonce[i] = (byte) (0x10 + i);

        SecureLink link = new SecureLink(psk);
        DataInputStream in = new DataInputStream(System.in);
        DataOutputStream out = new DataOutputStream(System.out);

        // 1. Handshake with real C watch binary
        sendPkt(out, link.buildHello(phoneNonce));
        link.finishHandshake(recvPkt(in));
        check(link.isEstablished(), "Java<->C handshake");

        // 2. Send encrypted notification and verify ACK
        byte[] notif = Protocol.encodeNotifyPost(
                1, 88L, 1795255200L, "Android", "Secret", "Hello from Java",
                Arrays.asList("OK"));
        byte[] encNotif = link.encrypt(notif);
        sendPkt(out, encNotif);
        List<Protocol.Frame> r1 = new Protocol.StreamDecoder().feed(link.decrypt(recvPkt(in)));
        check(r1.size() == 1 && r1.get(0).type == Protocol.MSG_ACK, "Notif ACK");

        // 3. Replay encNotif (C watch must silently reject it)
        sendPkt(out, encNotif);

        // 4. Send encrypted Roadstr nav update and verify ACK
        RoadstrParser.NavInstruction nav = RoadstrParser.parse(
                "Roadstr", "Turn left in 300 m onto Via Po");
        check(nav != null, "Nav parse");
        sendPkt(out, link.encrypt(nav.toFrame(2)));
        List<Protocol.Frame> r2 = new Protocol.StreamDecoder().feed(link.decrypt(recvPkt(in)));
        check(r2.size() == 1 && r2.get(0).type == Protocol.MSG_ACK, "Nav ACK");
    }

    public static void main(String[] args) throws Exception {
        if (args.length > 0 && "--interop".equals(args[0])) {
            runInteropMode();
        } else if (args.length > 0 && "--watch-control".equals(args[0])) {
            runWatchControlMode();
        } else if (args.length > 0 && "--watch-v2".equals(args[0])) {
            runWatchV2Mode();
        } else if (args.length > 0 && "--watch-v3-fips".equals(args[0])) {
            runWatchV3FipsMode();
        } else if (args.length > 0 && "--pair-watch".equals(args[0])) {
            runPairWatchMode();
        } else {
            runUnitChecks();
            System.out.println("PASS: Android SpellboundFit Java Protocol, SecureLink and RoadstrParser");
        }
    }

    /**
     * The phone's side of pairing by number, against the real Go watch. Packets 0xFF… go to the test
     * (the number, or "X" when the watch's nonce failed the commitment), packet 0xFE comes back once
     * the owner has agreed on the watch. The key that comes out then opens a v3 link on the watch.
     */
    private static void runPairWatchMode() throws Exception {
        DataInputStream in = new DataInputStream(System.in);
        DataOutputStream out = new DataOutputStream(System.out);
        PairingHandshake pairing = new PairingHandshake();
        sendPkt(out, pairing.request());
        sendPkt(out, pairing.onCommit(recvPkt(in)));
        try {
            pairing.onReveal(recvPkt(in));
        } catch (SecurityException expected) {
            sendPkt(out, new byte[]{(byte) 0xFF, 'X'});
            return;
        }
        byte[] report = new byte[7];
        report[0] = (byte) 0xFF;
        System.arraycopy(pairing.code().getBytes(java.nio.charset.StandardCharsets.US_ASCII), 0, report, 1, 6);
        sendPkt(out, report);
        check(recvPkt(in)[0] == (byte) 0xFE, "the owner agreed on the watch");
        sendPkt(out, pairing.confirm());
        byte[] psk = pairing.onDone(recvPkt(in));
        check(psk.length == 32, "pairing produced a 32-byte key");

        SecureLink link = new SecureLink(psk);
        sendPkt(out, link.buildHelloV3(null));
        link.finishHandshake(recvPkt(in));
        check(link.isEstablished() && link.getProtocolVersion() == 3, "v3 link opens with the paired key");
        check(exchange(in, out, link, Protocol.encodePing(1)).type == Protocol.MSG_PONG, "PING->PONG with the paired key");
        pairing.wipe();
    }

    private static void runWatchV3FipsMode() throws Exception {
        byte[] psk = new byte[32];
        Arrays.fill(psk, (byte) 0x3F);
        SecureLink link = new SecureLink(psk);
        DataInputStream in = new DataInputStream(System.in);
        DataOutputStream out = new DataOutputStream(System.out);

        // 1. Ephemeral NIST P-256 ECDH + AES-256-GCM v3 FIPS handshake with real Go watch
        sendPkt(out, link.buildHelloV3(null));
        link.finishHandshake(recvPkt(in));
        check(link.isEstablished() && link.getProtocolVersion() == 3, "Java<->Go v3 FIPS handshake");

        // 2. Authenticated ping over AES-256-GCM
        check(exchange(in, out, link, Protocol.encodePing(1)).type == Protocol.MSG_PONG, "v3 FIPS PING->PONG");

        // 3. Query capabilities and toggle barometer OFF then ON over AES-256-GCM
        Protocol.Frame st = exchange(in, out, link, Protocol.encodeDeviceQuery(2));
        check(st.type == Protocol.MSG_DEVICE_STATUS, "v3 FIPS DEVICE_QUERY->STATUS");
        Protocol.DeviceStatus ds = Protocol.decodeDeviceStatus(st.payload);
        check((ds.supported & Protocol.FEATURE_BAROMETER) != 0 && (ds.enabled & Protocol.FEATURE_BAROMETER) != 0,
                "v3 FIPS barometer default enabled");

        byte[] offPkt = link.encrypt(Protocol.encodeDeviceSet(3, Protocol.FEATURE_BAROMETER, false));
        sendPkt(out, offPkt);
        Protocol.Frame offRep = new Protocol.StreamDecoder().feed(link.decrypt(recvPkt(in))).get(0);
        check(offRep.type == Protocol.MSG_DEVICE_STATUS
                && (Protocol.decodeDeviceStatus(offRep.payload).enabled & Protocol.FEATURE_BAROMETER) == 0,
                "v3 FIPS barometer disabled");

        Protocol.Frame onRep = exchange(in, out, link, Protocol.encodeDeviceSet(4, Protocol.FEATURE_BAROMETER, true));
        check(onRep.type == Protocol.MSG_DEVICE_STATUS
                && (Protocol.decodeDeviceStatus(onRep.payload).enabled & Protocol.FEATURE_BAROMETER) != 0,
                "v3 FIPS barometer re-enabled");

        // 4. Send replayed ciphertext packet; Go watch must reject it.
        sendPkt(out, offPkt);
    }

    private static void runWatchV2Mode() throws Exception {
        byte[] psk = new byte[32];
        Arrays.fill(psk, (byte) 0x5A);
        SecureLink link = new SecureLink(psk);
        DataInputStream in = new DataInputStream(System.in);
        DataOutputStream out = new DataOutputStream(System.out);

        // 1. Ephemeral X25519 v2 handshake with real Go watch
        sendPkt(out, link.buildHelloV2(null, null));
        link.finishHandshake(recvPkt(in));
        check(link.isEstablished() && link.getProtocolVersion() == 2, "Java<->Go v2 X25519 handshake");

        // 2. Authenticated ping
        check(exchange(in, out, link, Protocol.encodePing(1)).type == Protocol.MSG_PONG, "v2 PING->PONG");

        // 3. Offline TIME_SYNC with timezone offset
        check(exchange(in, out, link, Protocol.encodeTimeSync(2, 1796750400L, 60)).type == Protocol.MSG_ACK,
                "v2 TIME_SYNC->ACK");

        // 4. Universal notification + Nostr zap
        byte[] zap = Protocol.encodeNotifyPost(3, 777L, 1796750400L, "Outkast", "satoshi",
                "zapped 21000 sats", Arrays.asList("Open"), Protocol.NOTIFY_CAT_ZAP, 21000L);
        check(exchange(in, out, link, zap).type == Protocol.MSG_ACK, "v2 NOTIFY_POST->ACK");

        // 5. Multi-chunk transfer (~700 bytes -> 3 chunks) with CRC32 verification
        byte[] blob = new byte[700];
        for (int i = 0; i < blob.length; i++) blob[i] = (byte) ((i * 31) & 0xFF);
        List<byte[]> chunks = Protocol.encodeChunkFrames(10, 42, 1, blob);
        check(chunks.size() == 3, "Expected 3 chunks for 700B payload");
        for (int i = 0; i < chunks.size(); i++) {
            Protocol.Frame rep = exchange(in, out, link, chunks.get(i));
            check(rep.type == Protocol.MSG_CHUNK_ACK, "Expected MSG_CHUNK_ACK for chunk " + i);
            Protocol.ChunkAck ack = Protocol.decodeChunkAck(rep.payload);
            check(ack.transferId == 42 && ack.nextExpected == i + 1 && ack.complete == (i == chunks.size() - 1),
                    "ChunkAck mismatch at chunk " + i);
        }

        Protocol.Frame status = exchange(in, out, link, Protocol.encodeDeviceQuery(20));
        check(status.type == Protocol.MSG_DEVICE_STATUS &&
                (Protocol.decodeDeviceStatus(status.payload).supported & Protocol.CAPABILITY_WATCH_FACE) != 0,
                "Watch face installation capability");
        String face = "{\"version\":1,\"name\":\"Interop\",\"background\":0,\"accent\":16736824,\"effect\":\"solid\",\"layers\":["
                + "{\"kind\":\"time\",\"x\":500,\"y\":500,\"size\":620,\"angle\":0,\"color\":16777215,\"style\":\"clean\"},"
                + "{\"kind\":\"label\",\"x\":500,\"y\":720,\"size\":300,\"angle\":0,\"color\":16736824,\"style\":\"glow\",\"text\":\"JAVA TO GO\"}]}";
        List<byte[]> faceParts = Protocol.chunkPayloads(43, Protocol.CHUNK_KIND_WATCH_FACE,
                face.getBytes(java.nio.charset.StandardCharsets.UTF_8));
        check(faceParts.size() == 2, "Watch face split into two wire chunks");
        for (int i = 0; i < faceParts.size(); i++) {
            int seq = 31 + 2 * i;
            Protocol.Frame rep = exchange(in, out, link, Protocol.encodeFrame(Protocol.MSG_CHUNK, seq, faceParts.get(i)));
            check(rep.type == Protocol.MSG_CHUNK_ACK && rep.seq == seq, "Watch face acknowledgement sequence");
            Protocol.ChunkAck ack = Protocol.decodeChunkAck(rep.payload);
            check(ack.transferId == 43 && ack.nextExpected == i + 1 && ack.complete == (i == faceParts.size() - 1),
                    "Watch face acknowledgement confirms completion only after install");
        }
    }

    private static void runWatchControlMode() throws Exception {
        byte[] psk = new byte[32];
        Arrays.fill(psk, (byte) 0x7C);
        SecureLink link = new SecureLink(psk);
        DataInputStream in = new DataInputStream(System.in);
        DataOutputStream out = new DataOutputStream(System.out);
        sendPkt(out, link.buildHello(null));
        link.finishHandshake(recvPkt(in));
        check(exchange(in, out, link, Protocol.encodePing(1)).type == Protocol.MSG_PONG, "Mutual ping");

        Protocol.Frame status = exchange(in, out, link, Protocol.encodeDeviceQuery(2));
        check(status.type == Protocol.MSG_DEVICE_STATUS && status.seq == 2, "Watch status reply");
        Protocol.DeviceStatus device = Protocol.decodeDeviceStatus(status.payload);
        check(device.telemetry.batteryPct == 87 && device.supported == Protocol.FEATURE_GNSS
                && device.enabled == 0, "Watch initial capability and telemetry");
        byte[] set = link.encrypt(Protocol.encodeDeviceSet(3, Protocol.FEATURE_GNSS, true));
        sendPkt(out, set);
        Protocol.Frame changed = new Protocol.StreamDecoder().feed(link.decrypt(recvPkt(in))).get(0);
        check(Protocol.decodeDeviceStatus(changed.payload).enabled == Protocol.FEATURE_GNSS, "Confirmed GNSS change");
        check(exchange(in, out, link, Protocol.encodeDeviceSet(4, Protocol.FEATURE_STEPS, true)).type
                == Protocol.MSG_NACK, "Unsupported capability rejected");
        sendPkt(out, set);
    }

    private static Protocol.Frame exchange(DataInputStream in, DataOutputStream out, SecureLink link,
                                           byte[] frame) throws Exception {
        sendPkt(out, link.encrypt(frame));
        return new Protocol.StreamDecoder().feed(link.decrypt(recvPkt(in))).get(0);
    }
}
