//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func makeSyntheticWAV(sampleRate uint32, channels uint16, seconds uint32) []byte {
	byteRate := sampleRate * uint32(channels) * 2
	dataSize := byteRate * seconds
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+dataSize))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&b, binary.LittleEndian, channels)
	_ = binary.Write(&b, binary.LittleEndian, sampleRate)
	_ = binary.Write(&b, binary.LittleEndian, byteRate)
	_ = binary.Write(&b, binary.LittleEndian, channels*2)
	_ = binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, dataSize)
	b.Write(make([]byte, min(int(dataSize), 128))) // small test payload with valid header duration
	return b.Bytes()
}

func makeSyntheticID3MP3(title, artist, album string) []byte {
	var body bytes.Buffer
	addFrame := func(id, text string) {
		body.WriteString(id)
		payload := append([]byte{3}, []byte(text)...)
		_ = binary.Write(&body, binary.BigEndian, uint32(len(payload)))
		body.Write([]byte{0, 0})
		body.Write(payload)
	}
	addFrame("TIT2", title)
	addFrame("TPE1", artist)
	addFrame("TALB", album)
	sz := body.Len()
	hdr := []byte{
		'I', 'D', '3', 3, 0, 0,
		byte((sz >> 21) & 0x7F), byte((sz >> 14) & 0x7F), byte((sz >> 7) & 0x7F), byte(sz & 0x7F),
	}
	return append(append(hdr, body.Bytes()...), 0xFF, 0xFB, 0x90, 0x00)
}

func TestMediaModeARemoteStateAndCapabilityEnforcement(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.media = newMediaManager(rt, t.TempDir(), 1024*1024)
	bridge := newOSWatchBridge(rt, false)

	// Encode MSG_MEDIA_STATE from Auxio with Play/Pause/Next/Prev (no Volume/Seek).
	var p []byte
	p = append(p, MediaStatePlaying, MediaKindMusic)
	p = binary.LittleEndian.AppendUint16(p, MediaCapPlay|MediaCapPause|MediaCapNext|MediaCapPrev)
	p = binary.LittleEndian.AppendUint32(p, 42)
	p = binary.LittleEndian.AppendUint32(p, 215)
	p = binary.LittleEndian.AppendUint16(p, 100)
	p = appendLenStr(p, "Auxio")
	p = appendLenStr(p, "Midnight Run")
	p = appendLenStr(p, "Satoshi Synth")
	p = appendLenStr(p, "Offline Waves")

	rep := dispatchControl(bridge, controlFrame{kind: msgMediaState, seq: 1, payload: p})
	if rep.kind != msgAck {
		t.Fatalf("expected ACK for MSG_MEDIA_STATE, got 0x%02x", rep.kind)
	}
	st := rt.media.Status()
	if st.Mode != "remote" || st.Remote.App != "Auxio" || st.Remote.Title != "Midnight Run" || st.Remote.PositionSec != 42 {
		t.Fatalf("unexpected remote media state: %+v", st.Remote)
	}

	var gotCmd uint8
	rt.media.onRemoteCmd = func(cmd uint8, arg int32) error {
		gotCmd = cmd
		return nil
	}
	if err := rt.media.SendRemoteCommand(MediaCmdNext, 0); err != nil || gotCmd != MediaCmdNext {
		t.Fatalf("expected MediaCmdNext to succeed, err=%v got=%d", err, gotCmd)
	}
	// Unsupported volume command must be rejected rather than fabricated.
	if err := rt.media.SendRemoteCommand(MediaCmdVolUp, 0); err == nil {
		t.Fatal("expected unsupported volume control to be rejected")
	}
}

func TestMediaModeBOfflineLibraryResumeBookmarksQuotaAndSleepTimer(t *testing.T) {
	storeDir := t.TempDir()
	mediaDir := t.TempDir()
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(storeDir, "", rt.logs)
	rt.media = newMediaManager(rt, mediaDir, 2048)

	now := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	rt.media.now = func() time.Time { return now }

	// Install WAV podcast + ID3 MP3 music track with SHA-256 verification.
	wav := makeSyntheticWAV(44100, 2, 180)
	wavSum := sha256.Sum256(wav)
	trPod, err := rt.media.InstallOfflineFile("podcasts/fountain-ep1.wav", wav, hex.EncodeToString(wavSum[:]))
	if err != nil {
		t.Fatalf("install wav failed: %v", err)
	}
	if trPod.Kind != MediaKindPodcast || trPod.DurationSec != 180 || trPod.SampleRate != 44100 {
		t.Fatalf("unexpected parsed WAV metadata: %+v", trPod)
	}

	mp3 := makeSyntheticID3MP3("Analog Dawn", "Outkast Radio", "Sessions")
	if _, err := rt.media.InstallOfflineFile("music/dawn.mp3", mp3, "badchecksum"); err == nil {
		t.Fatal("expected SHA-256 mismatch to fail")
	}
	trMus, err := rt.media.InstallOfflineFile("music/dawn.mp3", mp3, "")
	if err != nil {
		t.Fatalf("install mp3 failed: %v", err)
	}
	if trMus.Kind != MediaKindMusic || trMus.Title != "Analog Dawn" || trMus.Artist != "Outkast Radio" {
		t.Fatalf("unexpected parsed ID3 metadata: %+v", trMus)
	}

	// Quota guard rejects files exceeding allocated media budget.
	if _, err := rt.media.InstallOfflineFile("audiobooks/huge.wav", make([]byte, 3000), ""); err == nil {
		t.Fatal("expected quota exceeded error")
	}
	// Path traversal rejected.
	if _, err := rt.media.InstallOfflineFile("../escape.wav", wav, ""); err == nil {
		t.Fatal("expected path traversal rejection")
	}

	// Play podcast at 1.5x, advance 40s (= 60s playback), bookmark, sleep timer auto-pauses.
	if err := rt.media.PlayOffline(trPod.ID); err != nil {
		t.Fatal(err)
	}
	if err := rt.media.SetSpeed(150); err != nil {
		t.Fatal(err)
	}
	rt.media.SetSleepTimer(50 * time.Second)
	now = now.Add(40 * time.Second)
	bm, err := rt.media.AddBookmark("key quote")
	if err != nil || bm.PositionSec != 60 {
		t.Fatalf("unexpected bookmark: %+v err=%v", bm, err)
	}
	now = now.Add(15 * time.Second) // crosses 50s sleep timer
	if !rt.media.CheckSleepTimer() || rt.media.Status().OfflinePlaying {
		t.Fatal("expected sleep timer to pause offline playback")
	}

	// Reload MediaManager from StateStore to prove atomic resume & bookmark persistence!
	reloaded := newMediaManager(rt, mediaDir, 2048)
	if reloaded.Status().OfflinePosSec < 60 || len(reloaded.state.Bookmarks) != 1 {
		t.Fatalf("resume/bookmark state lost across reload: pos=%d bms=%+v",
			reloaded.Status().OfflinePosSec, reloaded.state.Bookmarks)
	}

	// Verify CLI output cleanly.
	var out bytes.Buffer
	rt.media = reloaded
	if err := runWithRuntime(&out, []string{"media", "library"}, rt); err != nil || !strings.Contains(out.String(), "Analog Dawn") {
		t.Fatalf("media library CLI failed: err=%v out=%s", err, out.String())
	}
}
