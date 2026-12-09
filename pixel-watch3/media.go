//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	msgMediaState  = 0x52
	msgMediaCmd    = 0x53
	chunkKindMedia = 0x21

	mediaStateFile       = "media_state.json"
	defaultMediaQuotaB   = 2 * 1024 * 1024 * 1024 // 2 GiB default offline media quota
	maxSingleMediaTransfer = 64 * 1024 * 1024     // 64 MiB safety cap per transferred file

	// Media playback states (wire-compatible with Android Protocol.MEDIA_STATE_*).
	MediaStateStopped uint8 = 0
	MediaStatePlaying uint8 = 1
	MediaStatePaused  uint8 = 2

	// Media kinds (wire-compatible with Android Protocol.MEDIA_KIND_*).
	MediaKindMusic     uint8 = 0
	MediaKindPodcast   uint8 = 1
	MediaKindAudiobook uint8 = 2

	// Capability flags (wire-compatible with Android Protocol.MEDIA_CAP_*).
	MediaCapPlay   uint16 = 1 << 0
	MediaCapPause  uint16 = 1 << 1
	MediaCapNext   uint16 = 1 << 2
	MediaCapPrev   uint16 = 1 << 3
	MediaCapSeek   uint16 = 1 << 4
	MediaCapSkip   uint16 = 1 << 5
	MediaCapSpeed  uint16 = 1 << 6
	MediaCapVolume uint16 = 1 << 7

	// Remote commands (wire-compatible with Android Protocol.MEDIA_CMD_*).
	MediaCmdPlay     uint8 = 1
	MediaCmdPause    uint8 = 2
	MediaCmdToggle   uint8 = 3
	MediaCmdNext     uint8 = 4
	MediaCmdPrev     uint8 = 5
	MediaCmdSkipBack uint8 = 6
	MediaCmdSkipFwd  uint8 = 7
	MediaCmdSeekTo   uint8 = 8
	MediaCmdVolUp    uint8 = 9
	MediaCmdVolDown  uint8 = 10
)

func mediaStateName(s uint8) string {
	switch s {
	case MediaStatePlaying:
		return "playing"
	case MediaStatePaused:
		return "paused"
	default:
		return "stopped"
	}
}

func mediaKindName(k uint8) string {
	switch k {
	case MediaKindPodcast:
		return "podcast"
	case MediaKindAudiobook:
		return "audiobook"
	default:
		return "music"
	}
}

// RemoteMediaState holds Mode A smartphone MediaSession state mirrored over BLE.
type RemoteMediaState struct {
	State        uint8  `json:"state"`
	Kind         uint8  `json:"kind"`
	Capabilities uint16 `json:"capabilities"`
	PositionSec  uint32 `json:"position_sec"`
	DurationSec  uint32 `json:"duration_sec"`
	SpeedX100    uint16 `json:"speed_x100"`
	App          string `json:"app,omitempty"`
	Title        string `json:"title,omitempty"`
	Artist       string `json:"artist,omitempty"`
	Album        string `json:"album,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
}

func decodeMediaState(payload []byte) (RemoteMediaState, error) {
	if len(payload) < 14 {
		return RemoteMediaState{}, errors.New("media state payload too short")
	}
	st := RemoteMediaState{
		State:        payload[0],
		Kind:         payload[1],
		Capabilities: binary.LittleEndian.Uint16(payload[2:4]),
		PositionSec:  binary.LittleEndian.Uint32(payload[4:8]),
		DurationSec:  binary.LittleEndian.Uint32(payload[8:12]),
		SpeedX100:    binary.LittleEndian.Uint16(payload[12:14]),
		UpdatedAt:    time.Now().UTC(),
	}
	if st.SpeedX100 == 0 {
		st.SpeedX100 = 100
	}
	off := 14
	var err error
	if st.App, err = readLenPrefixedString(payload, &off); err != nil {
		return RemoteMediaState{}, err
	}
	if st.Title, err = readLenPrefixedString(payload, &off); err != nil {
		return RemoteMediaState{}, err
	}
	if st.Artist, err = readLenPrefixedString(payload, &off); err != nil {
		return RemoteMediaState{}, err
	}
	if st.Album, err = readLenPrefixedString(payload, &off); err != nil {
		return RemoteMediaState{}, err
	}
	return st, nil
}

// OfflineMediaChapter marks a chapter inside a podcast episode or audiobook.
type OfflineMediaChapter struct {
	Title    string `json:"title"`
	StartSec uint32 `json:"start_sec"`
}

// MediaBookmark stores a user bookmark inside an offline podcast or audiobook.
type MediaBookmark struct {
	TrackID     string    `json:"track_id"`
	PositionSec uint32    `json:"position_sec"`
	Label       string    `json:"label,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// OfflineMediaTrack represents one locally stored audio file (Mode B).
type OfflineMediaTrack struct {
	ID          string                `json:"id"`
	RelPath     string                `json:"rel_path"`
	Kind        uint8                 `json:"kind"` // music, podcast, audiobook
	Format      string                `json:"format"`
	Title       string                `json:"title"`
	Artist      string                `json:"artist,omitempty"`
	Album       string                `json:"album,omitempty"`
	DurationSec uint32                `json:"duration_sec"`
	SampleRate  uint32                `json:"sample_rate,omitempty"`
	Channels    uint8                 `json:"channels,omitempty"`
	SizeBytes   int64                 `json:"size_bytes"`
	SHA256      string                `json:"sha256,omitempty"`
	Chapters    []OfflineMediaChapter `json:"chapters,omitempty"`
}

// PersistedMediaState stores offline playback progress, playlists, favorites, and bookmarks.
type PersistedMediaState struct {
	Mode          string              `json:"mode"` // "remote" or "offline"
	CurrentID     string              `json:"current_id,omitempty"`
	ResumeSec     map[string]uint32   `json:"resume_sec,omitempty"`
	Played        map[string]bool     `json:"played,omitempty"`
	Favorites     map[string]bool     `json:"favorites,omitempty"`
	Bookmarks     []MediaBookmark     `json:"bookmarks,omitempty"`
	Playlists     map[string][]string `json:"playlists,omitempty"`
	Shuffle       bool                `json:"shuffle,omitempty"`
	RepeatMode    string              `json:"repeat_mode,omitempty"` // off, all, one
	SpeedX100     uint16              `json:"speed_x100,omitempty"`
	SkipBackSec   uint32              `json:"skip_back_sec,omitempty"`
	SkipFwdSec    uint32              `json:"skip_fwd_sec,omitempty"`
}

// MediaStatus summarizes both Mode A (remote) and Mode B (offline) player state.
type MediaStatus struct {
	Mode             string            `json:"mode"`
	AudioBackend     string            `json:"audio_backend"`
	Remote           RemoteMediaState  `json:"remote"`
	OfflinePlaying   bool              `json:"offline_playing"`
	OfflineTrack     *OfflineMediaTrack `json:"offline_track,omitempty"`
	OfflinePosSec    uint32            `json:"offline_pos_sec"`
	OfflineLibraryN  int               `json:"offline_library_count"`
	StorageUsedBytes int64             `json:"storage_used_bytes"`
	StorageQuotaB    int64             `json:"storage_quota_bytes"`
	SpeedX100        uint16            `json:"speed_x100"`
	RepeatMode       string            `json:"repeat_mode"`
	Shuffle          bool              `json:"shuffle"`
	SleepUntil       time.Time         `json:"sleep_until,omitempty"`
}

// MediaManager coordinates Mode A smartphone media control and Mode B standalone offline audio.
type MediaManager struct {
	mu           sync.Mutex
	rt           *osRuntime
	mediaRoot    string
	quotaBytes   int64
	audioBackend string
	remote       RemoteMediaState
	tracks       []OfflineMediaTrack
	state        PersistedMediaState
	playing      bool
	playStarted  time.Time
	playBaseSec  uint32
	sleepUntil   time.Time
	now          func() time.Time
	onRemoteCmd  func(cmd uint8, arg int32) error
}

func probeAudioOutput(sndDir string) string {
	if sndDir == "" {
		sndDir = "/dev/snd"
	}
	entries, err := os.ReadDir(sndDir)
	if err != nil {
		return "unavailable"
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "pcm") && strings.HasSuffix(e.Name(), "p") {
			return "alsa:" + e.Name()
		}
	}
	return "unavailable"
}

func newMediaManager(rt *osRuntime, mediaRoot string, quotaBytes int64) *MediaManager {
	if quotaBytes <= 0 {
		quotaBytes = defaultMediaQuotaB
	}
	m := &MediaManager{
		rt:           rt,
		mediaRoot:    mediaRoot,
		quotaBytes:   quotaBytes,
		audioBackend: probeAudioOutput("/dev/snd"),
		now:          time.Now,
		state: PersistedMediaState{
			Mode:        "remote",
			ResumeSec:   make(map[string]uint32),
			Played:      make(map[string]bool),
			Favorites:   make(map[string]bool),
			Playlists:   make(map[string][]string),
			RepeatMode:  "off",
			SpeedX100:   100,
			SkipBackSec: 15,
			SkipFwdSec:  30,
		},
	}
	m.loadState()
	if mediaRoot != "" {
		_ = m.ScanLibrary()
	}
	return m
}

func (m *MediaManager) RefreshAudioBackend() string {
	backend := probeAudioOutput("/dev/snd")
	m.mu.Lock()
	m.audioBackend = backend
	m.mu.Unlock()
	return backend
}

func (m *MediaManager) loadState() {
	if m.rt == nil || m.rt.store == nil {
		return
	}
	for _, dir := range m.rt.store.SearchDirs() {
		raw, err := os.ReadFile(filepath.Join(dir, mediaStateFile))
		if err != nil {
			continue
		}
		var st PersistedMediaState
		if json.Unmarshal(raw, &st) == nil {
			if st.Mode != "remote" && st.Mode != "offline" {
				st.Mode = "remote"
			}
			if st.ResumeSec == nil {
				st.ResumeSec = make(map[string]uint32)
			}
			if st.Played == nil {
				st.Played = make(map[string]bool)
			}
			if st.Favorites == nil {
				st.Favorites = make(map[string]bool)
			}
			if st.Playlists == nil {
				st.Playlists = make(map[string][]string)
			}
			if st.SpeedX100 < 50 || st.SpeedX100 > 300 {
				st.SpeedX100 = 100
			}
			if st.SkipBackSec == 0 {
				st.SkipBackSec = 15
			}
			if st.SkipFwdSec == 0 {
				st.SkipFwdSec = 30
			}
			if st.RepeatMode == "" {
				st.RepeatMode = "off"
			}
			m.state = st
			return
		}
	}
}

func (m *MediaManager) saveStateLocked() error {
	if m.rt == nil || m.rt.store == nil {
		return nil
	}
	dir, err := m.rt.store.StateDir()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, mediaStateFile), raw, 0o600)
}

// UpdateRemoteState applies an incoming Mode A MSG_MEDIA_STATE frame from the companion.
func (m *MediaManager) UpdateRemoteState(st RemoteMediaState) {
	m.mu.Lock()
	m.remote = st
	if st.State == MediaStatePlaying && !m.playing {
		m.state.Mode = "remote"
	}
	m.mu.Unlock()
	if m.rt != nil && m.rt.bus != nil {
		m.rt.bus.Publish(OSEvent{
			Topic:  "media",
			Type:   "state",
			Source: "companion:" + nonEmpty(st.App, "media"),
			Payload: map[string]any{
				"mode":   "remote",
				"state":  mediaStateName(st.State),
				"kind":   mediaKindName(st.Kind),
				"app":    st.App,
				"title":  st.Title,
				"artist": st.Artist,
			},
		})
	}
}

// SendRemoteCommand validates the active session's capabilities and dispatches a Mode A command.
func (m *MediaManager) SendRemoteCommand(cmd uint8, arg int32) error {
	m.mu.Lock()
	caps := m.remote.Capabilities
	cb := m.onRemoteCmd
	m.mu.Unlock()

	switch cmd {
	case MediaCmdPlay:
		if caps&MediaCapPlay == 0 {
			return errors.New("remote session does not support play")
		}
	case MediaCmdPause:
		if caps&MediaCapPause == 0 {
			return errors.New("remote session does not support pause")
		}
	case MediaCmdToggle:
		if caps&(MediaCapPlay|MediaCapPause) == 0 {
			return errors.New("remote session does not support play/pause")
		}
	case MediaCmdNext:
		if caps&MediaCapNext == 0 {
			return errors.New("remote session does not support next track")
		}
	case MediaCmdPrev:
		if caps&MediaCapPrev == 0 {
			return errors.New("remote session does not support previous track")
		}
	case MediaCmdSkipBack, MediaCmdSkipFwd:
		if caps&MediaCapSkip == 0 {
			return errors.New("remote session does not support skip intervals")
		}
	case MediaCmdSeekTo:
		if caps&MediaCapSeek == 0 {
			return errors.New("remote session does not support seek")
		}
	case MediaCmdVolUp, MediaCmdVolDown:
		if caps&MediaCapVolume == 0 {
			return errors.New("remote session does not support volume control")
		}
	default:
		return fmt.Errorf("unknown media command %d", cmd)
	}
	if cb != nil {
		return cb(cmd, arg)
	}
	if m.rt != nil && m.rt.bus != nil {
		m.rt.bus.Publish(OSEvent{
			Topic:  "media",
			Type:   "remote_cmd",
			Source: "watch-media",
			Payload: map[string]any{
				"cmd": int(cmd),
				"arg": int(arg),
			},
		})
	}
	return nil
}

// ScanLibrary walks the offline media directory and parses audio container headers.
func (m *MediaManager) ScanLibrary() error {
	m.mu.Lock()
	root := m.mediaRoot
	m.mu.Unlock()
	if root == "" {
		return nil
	}
	if _, err := os.Stat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var found []OfflineMediaTrack
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !isSupportedAudioExt(ext) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() <= 0 {
			return nil
		}
		track := parseOfflineTrackMetadata(path, filepath.ToSlash(rel), ext, info.Size())
		found = append(found, track)
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(found, func(a, b OfflineMediaTrack) int {
		return strings.Compare(a.RelPath, b.RelPath)
	})
	m.mu.Lock()
	m.tracks = found
	m.mu.Unlock()
	return nil
}

// InstallOfflineFile stages an offline audio transfer with quota enforcement,
// optional SHA-256 verification, atomic rename, and automatic incomplete cleanup.
func (m *MediaManager) InstallOfflineFile(relPath string, data []byte, expectedSHA256 string) (OfflineMediaTrack, error) {
	if len(data) == 0 || len(data) > maxSingleMediaTransfer {
		return OfflineMediaTrack{}, errors.New("invalid offline media file size")
	}
	clean := filepath.ToSlash(filepath.Clean(relPath))
	if strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
		return OfflineMediaTrack{}, errors.New("invalid media relative path")
	}
	ext := strings.ToLower(filepath.Ext(clean))
	if !isSupportedAudioExt(ext) {
		return OfflineMediaTrack{}, fmt.Errorf("unsupported audio format %q", ext)
	}
	sum := sha256.Sum256(data)
	gotHex := hex.EncodeToString(sum[:])
	if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, gotHex) {
		return OfflineMediaTrack{}, errors.New("media SHA-256 checksum mismatch")
	}

	m.mu.Lock()
	root := m.mediaRoot
	quota := m.quotaBytes
	used := m.storageUsedLocked()
	m.mu.Unlock()
	if root == "" {
		return OfflineMediaTrack{}, errors.New("offline media root not configured")
	}
	if used+int64(len(data)) > quota {
		return OfflineMediaTrack{}, fmt.Errorf("media storage quota exceeded (%d + %d > %d)", used, len(data), quota)
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return OfflineMediaTrack{}, err
	}
	if err := atomicWriteFile(full, data, 0o600); err != nil {
		return OfflineMediaTrack{}, err
	}
	track := parseOfflineTrackMetadata(full, clean, ext, int64(len(data)))
	track.SHA256 = gotHex
	_ = m.ScanLibrary()
	return track, nil
}

func (m *MediaManager) storageUsedLocked() int64 {
	var total int64
	for _, t := range m.tracks {
		total += t.SizeBytes
	}
	return total
}

func (m *MediaManager) SetMode(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "remote" && mode != "offline" {
		return errors.New("mode must be remote or offline")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.Mode = mode
	if mode == "remote" && m.playing {
		m.pauseOfflineLocked()
	}
	return m.saveStateLocked()
}

func (m *MediaManager) PlayOffline(trackID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tracks) == 0 {
		return errors.New("no offline media files in library")
	}
	idx := -1
	if trackID == "" {
		trackID = m.state.CurrentID
	}
	for i, tr := range m.tracks {
		if tr.ID == trackID || tr.RelPath == trackID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
	}
	tr := m.tracks[idx]
	m.state.Mode = "offline"
	m.state.CurrentID = tr.ID
	m.playBaseSec = m.state.ResumeSec[tr.ID]
	if tr.DurationSec > 0 && m.playBaseSec >= tr.DurationSec {
		m.playBaseSec = 0
	}
	m.playStarted = m.now()
	m.playing = true
	return m.saveStateLocked()
}

func (m *MediaManager) currentOfflinePosLocked() uint32 {
	if !m.playing {
		return m.state.ResumeSec[m.state.CurrentID]
	}
	elapsed := m.now().Sub(m.playStarted).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	speed := float64(m.state.SpeedX100) / 100.0
	if speed <= 0 {
		speed = 1.0
	}
	pos := m.playBaseSec + uint32(elapsed*speed)
	if tr := m.currentTrackLocked(); tr != nil && tr.DurationSec > 0 && pos >= tr.DurationSec {
		pos = tr.DurationSec
	}
	return pos
}

func (m *MediaManager) pauseOfflineLocked() {
	if !m.playing {
		return
	}
	pos := m.currentOfflinePosLocked()
	m.state.ResumeSec[m.state.CurrentID] = pos
	m.playBaseSec = pos
	m.playing = false
}

func (m *MediaManager) PauseOffline() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pauseOfflineLocked()
	return m.saveStateLocked()
}

func (m *MediaManager) SeekOffline(sec uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tr := m.currentTrackLocked()
	if tr == nil {
		return errors.New("no active offline track")
	}
	if tr.DurationSec > 0 && sec > tr.DurationSec {
		sec = tr.DurationSec
	}
	m.state.ResumeSec[tr.ID] = sec
	m.playBaseSec = sec
	m.playStarted = m.now()
	return m.saveStateLocked()
}

func (m *MediaManager) NextOffline() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tracks) == 0 {
		return errors.New("no offline media files")
	}
	idx := m.currentTrackIndexLocked()
	if idx >= 0 {
		m.state.Played[m.tracks[idx].ID] = true
		m.state.ResumeSec[m.tracks[idx].ID] = 0
	}
	next := (idx + 1) % len(m.tracks)
	if m.state.RepeatMode == "one" && idx >= 0 {
		next = idx
	}
	m.state.CurrentID = m.tracks[next].ID
	m.playBaseSec = m.state.ResumeSec[m.state.CurrentID]
	m.playStarted = m.now()
	m.playing = true
	return m.saveStateLocked()
}

func (m *MediaManager) PrevOffline() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tracks) == 0 {
		return errors.New("no offline media files")
	}
	idx := m.currentTrackIndexLocked()
	if idx <= 0 {
		idx = len(m.tracks) - 1
	} else {
		idx--
	}
	m.state.CurrentID = m.tracks[idx].ID
	m.playBaseSec = m.state.ResumeSec[m.state.CurrentID]
	m.playStarted = m.now()
	m.playing = true
	return m.saveStateLocked()
}

func (m *MediaManager) SetSpeed(speedX100 uint16) error {
	if speedX100 < 50 || speedX100 > 300 {
		return errors.New("speed must be between 50 (0.5x) and 300 (3.0x)")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.playing {
		m.playBaseSec = m.currentOfflinePosLocked()
		m.playStarted = m.now()
	}
	m.state.SpeedX100 = speedX100
	return m.saveStateLocked()
}

func (m *MediaManager) SetSleepTimer(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d <= 0 {
		m.sleepUntil = time.Time{}
		return
	}
	m.sleepUntil = m.now().Add(d)
}

func (m *MediaManager) CheckSleepTimer() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.sleepUntil.IsZero() && !m.now().Before(m.sleepUntil) {
		m.sleepUntil = time.Time{}
		m.pauseOfflineLocked()
		_ = m.saveStateLocked()
		return true
	}
	return false
}

func (m *MediaManager) AddBookmark(label string) (MediaBookmark, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tr := m.currentTrackLocked()
	if tr == nil {
		return MediaBookmark{}, errors.New("no active offline track")
	}
	bm := MediaBookmark{
		TrackID:     tr.ID,
		PositionSec: m.currentOfflinePosLocked(),
		Label:       strings.TrimSpace(label),
		CreatedAt:   m.now().UTC(),
	}
	m.state.Bookmarks = append(m.state.Bookmarks, bm)
	if len(m.state.Bookmarks) > 128 {
		m.state.Bookmarks = m.state.Bookmarks[len(m.state.Bookmarks)-128:]
	}
	return bm, m.saveStateLocked()
}

func (m *MediaManager) currentTrackIndexLocked() int {
	for i, tr := range m.tracks {
		if tr.ID == m.state.CurrentID {
			return i
		}
	}
	return -1
}

func (m *MediaManager) currentTrackLocked() *OfflineMediaTrack {
	idx := m.currentTrackIndexLocked()
	if idx < 0 {
		return nil
	}
	cp := m.tracks[idx]
	return &cp
}

func (m *MediaManager) Library() []OfflineMediaTrack {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]OfflineMediaTrack(nil), m.tracks...)
}

func (m *MediaManager) Status() MediaStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return MediaStatus{
		Mode:             m.state.Mode,
		AudioBackend:     m.audioBackend,
		Remote:           m.remote,
		OfflinePlaying:   m.playing,
		OfflineTrack:     m.currentTrackLocked(),
		OfflinePosSec:    m.currentOfflinePosLocked(),
		OfflineLibraryN:  len(m.tracks),
		StorageUsedBytes: m.storageUsedLocked(),
		StorageQuotaB:    m.quotaBytes,
		SpeedX100:        m.state.SpeedX100,
		RepeatMode:       m.state.RepeatMode,
		Shuffle:          m.state.Shuffle,
		SleepUntil:       m.sleepUntil,
	}
}

func isSupportedAudioExt(ext string) bool {
	switch ext {
	case ".mp3", ".flac", ".opus", ".ogg", ".wav", ".m4a", ".aac":
		return true
	default:
		return false
	}
}

func parseOfflineTrackMetadata(fullPath, relPath, ext string, size int64) OfflineMediaTrack {
	kind := MediaKindMusic
	lowerRel := strings.ToLower(relPath)
	switch {
	case strings.HasPrefix(lowerRel, "podcasts/") || strings.Contains(lowerRel, "/podcasts/"):
		kind = MediaKindPodcast
	case strings.HasPrefix(lowerRel, "audiobooks/") || strings.Contains(lowerRel, "/audiobooks/"):
		kind = MediaKindAudiobook
	}
	base := strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
	sum := sha256.Sum256([]byte(relPath))
	tr := OfflineMediaTrack{
		ID:        hex.EncodeToString(sum[:8]),
		RelPath:   relPath,
		Kind:      kind,
		Format:    strings.TrimPrefix(ext, "."),
		Title:     base,
		SizeBytes: size,
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return tr
	}
	defer f.Close()
	hdr := make([]byte, 4096)
	n, _ := io.ReadFull(f, hdr)
	hdr = hdr[:n]
	switch ext {
	case ".wav":
		parseWAVHeader(hdr, &tr)
	case ".flac":
		parseFLACHeader(hdr, &tr)
	case ".mp3":
		parseID3v2Header(hdr, &tr)
	case ".opus", ".ogg":
		if bytes.HasPrefix(hdr, []byte("OggS")) && bytes.Contains(hdr, []byte("OpusHead")) {
			tr.Format = "opus"
			tr.SampleRate = 48000
		}
	}
	return tr
}

func parseWAVHeader(hdr []byte, tr *OfflineMediaTrack) {
	if len(hdr) < 44 || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return
	}
	off := 12
	var byteRate uint32
	for off+8 <= len(hdr) {
		id := string(hdr[off : off+4])
		sz := int(binary.LittleEndian.Uint32(hdr[off+4 : off+8]))
		off += 8
		if id == "fmt " && off+16 <= len(hdr) {
			tr.Channels = uint8(binary.LittleEndian.Uint16(hdr[off+2 : off+4]))
			tr.SampleRate = binary.LittleEndian.Uint32(hdr[off+4 : off+8])
			byteRate = binary.LittleEndian.Uint32(hdr[off+8 : off+12])
		} else if id == "data" && byteRate > 0 {
			tr.DurationSec = uint32(sz) / byteRate
			return
		}
		if sz < 0 || off+sz > len(hdr) {
			break
		}
		off += sz + (sz & 1)
	}
}

func parseFLACHeader(hdr []byte, tr *OfflineMediaTrack) {
	// fLaC magic (4) + STREAMINFO block header (4) + 34 bytes payload
	if len(hdr) < 42 || string(hdr[0:4]) != "fLaC" || hdr[4]&0x7F != 0 {
		return
	}
	b := hdr[8:42]
	// Bytes 10..17 of STREAMINFO pack: 20-bit sampleRate | 3-bit channels-1 | 5-bit bps-1 | 36-bit totalSamples
	sr := (uint32(b[10]) << 12) | (uint32(b[11]) << 4) | (uint32(b[12]) >> 4)
	ch := ((b[12] >> 1) & 0x07) + 1
	totalSamples := (uint64(b[13]&0x0F) << 32) | uint64(binary.BigEndian.Uint32(b[14:18]))
	tr.SampleRate = sr
	tr.Channels = ch
	if sr > 0 && totalSamples > 0 {
		tr.DurationSec = uint32(totalSamples / uint64(sr))
	}
}

func parseID3v2Header(hdr []byte, tr *OfflineMediaTrack) {
	if len(hdr) < 10 || string(hdr[0:3]) != "ID3" || hdr[3] < 3 {
		return
	}
	tagSize := int(hdr[6]&0x7F)<<21 | int(hdr[7]&0x7F)<<14 | int(hdr[8]&0x7F)<<7 | int(hdr[9]&0x7F)
	end := min(len(hdr), 10+tagSize)
	off := 10
	for off+10 <= end {
		frameID := string(hdr[off : off+4])
		if frameID[0] == 0 {
			break
		}
		var sz int
		if hdr[3] == 4 {
			sz = int(hdr[off+4]&0x7F)<<21 | int(hdr[off+5]&0x7F)<<14 | int(hdr[off+6]&0x7F)<<7 | int(hdr[off+7]&0x7F)
		} else {
			sz = int(binary.BigEndian.Uint32(hdr[off+4 : off+8]))
		}
		off += 10
		if sz <= 1 || off+sz > end {
			break
		}
		// Encoding byte 0 (ISO-8859-1) or 3 (UTF-8) -> plain bytes
		if hdr[off] == 0 || hdr[off] == 3 {
			text := strings.TrimRight(string(hdr[off+1:off+sz]), "\x00 ")
			switch frameID {
			case "TIT2":
				if text != "" {
					tr.Title = text
				}
			case "TPE1":
				tr.Artist = text
			case "TALB":
				tr.Album = text
			}
		}
		off += sz
	}
}

func runMediaCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.media == nil {
		return errors.New("media manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.media.Status()
		fmt.Fprintf(out, "Media: mode=%s audio=%s library=%d used=%dB quota=%dB speed=%.2fx\n",
			st.Mode, st.AudioBackend, st.OfflineLibraryN, st.StorageUsedBytes, st.StorageQuotaB, float64(st.SpeedX100)/100.0)
		if st.Mode == "remote" {
			fmt.Fprintf(out, "Remote (%s/%s): state=%s title=%q artist=%q pos=%ds/%ds caps=0x%x\n",
				nonEmpty(st.Remote.App, "-"), mediaKindName(st.Remote.Kind), mediaStateName(st.Remote.State),
				st.Remote.Title, st.Remote.Artist, st.Remote.PositionSec, st.Remote.DurationSec, st.Remote.Capabilities)
		} else if st.OfflineTrack != nil {
			fmt.Fprintf(out, "Offline (%s): playing=%v title=%q pos=%ds/%ds\n",
				mediaKindName(st.OfflineTrack.Kind), st.OfflinePlaying, st.OfflineTrack.Title,
				st.OfflinePosSec, st.OfflineTrack.DurationSec)
		}
		return nil
	}
	switch args[0] {
	case "mode":
		if len(args) != 2 {
			return errors.New("usage: media mode <remote|offline>")
		}
		if err := rt.media.SetMode(args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "Media mode set to %s\n", args[1])
		return nil
	case "scan":
		if err := rt.media.ScanLibrary(); err != nil {
			return err
		}
		fmt.Fprintf(out, "Offline library scanned: %d items\n", len(rt.media.Library()))
		return nil
	case "library":
		lib := rt.media.Library()
		if len(lib) == 0 {
			fmt.Fprintln(out, "Offline media library is empty.")
			return nil
		}
		for _, tr := range lib {
			fmt.Fprintf(out, "%s  %-9s %-4s %4ds  %s (%s)\n",
				tr.ID, mediaKindName(tr.Kind), tr.Format, tr.DurationSec, tr.Title, nonEmpty(tr.Artist, tr.RelPath))
		}
		return nil
	case "play":
		if rt.media.Status().Mode == "remote" && len(args) == 1 {
			return rt.media.SendRemoteCommand(MediaCmdPlay, 0)
		}
		id := ""
		if len(args) >= 2 {
			id = args[1]
		}
		if err := rt.media.PlayOffline(id); err != nil {
			return err
		}
		fmt.Fprintln(out, "Playing offline media.")
		return nil
	case "pause":
		if rt.media.Status().Mode == "remote" {
			return rt.media.SendRemoteCommand(MediaCmdPause, 0)
		}
		if err := rt.media.PauseOffline(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Paused offline media.")
		return nil
	case "next":
		if rt.media.Status().Mode == "remote" {
			return rt.media.SendRemoteCommand(MediaCmdNext, 0)
		}
		return rt.media.NextOffline()
	case "prev":
		if rt.media.Status().Mode == "remote" {
			return rt.media.SendRemoteCommand(MediaCmdPrev, 0)
		}
		return rt.media.PrevOffline()
	case "seek":
		if len(args) != 2 {
			return errors.New("usage: media seek <seconds>")
		}
		sec, err := strconv.ParseUint(args[1], 10, 32)
		if err != nil {
			return errors.New("seconds must be an unsigned integer")
		}
		if rt.media.Status().Mode == "remote" {
			return rt.media.SendRemoteCommand(MediaCmdSeekTo, int32(sec))
		}
		return rt.media.SeekOffline(uint32(sec))
	case "speed":
		if len(args) != 2 {
			return errors.New("usage: media speed <0.5..3.0>")
		}
		f, err := strconv.ParseFloat(args[1], 64)
		if err != nil {
			return errors.New("invalid speed")
		}
		return rt.media.SetSpeed(uint16(f * 100))
	case "sleep":
		if len(args) != 2 {
			return errors.New("usage: media sleep <minutes>")
		}
		mins, err := strconv.Atoi(args[1])
		if err != nil || mins < 0 {
			return errors.New("minutes must be >= 0")
		}
		rt.media.SetSleepTimer(time.Duration(mins) * time.Minute)
		fmt.Fprintf(out, "Sleep timer set to %d min\n", mins)
		return nil
	case "bookmark":
		label := ""
		if len(args) >= 2 {
			label = strings.Join(args[1:], " ")
		}
		bm, err := rt.media.AddBookmark(label)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Bookmarked %s at %ds\n", bm.TrackID, bm.PositionSec)
		return nil
	default:
		return errors.New("usage: media status | mode | scan | library | play | pause | next | prev | seek | speed | sleep | bookmark")
	}
}
