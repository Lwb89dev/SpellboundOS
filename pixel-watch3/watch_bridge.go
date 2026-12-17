//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	msgNotifyPost    = 0x20
	msgNotifyDismiss = 0x21
	// Watch to phone: run one of the notification's actions (u32 id, u8 index).
	msgNotifyAction = 0x22
	// Watch to phone: answer an action that takes text (u32 id, u8 index,
	// then the reply as UTF-8, length-prefixed with a u8).
	msgNotifyReply = 0x23
	// Phone to watch: the rest of a body that did not fit in the post
	// (u32 id, then UTF-8 bytes appended to the body as they come).
	msgNotifyMore = 0x24
	// Phone to watch: whether an action or a reply ran (u32 id, u8 index,
	// u8 1 = yes).
	msgNotifyResult = 0x25
	msgNavUpdate    = 0x30
	msgNavClear     = 0x31
	msgCallState    = 0x40
)

// CompanionNotification is a decoded PROTO_NOTIFY_POST frame from the paired Android phone.
type CompanionNotification struct {
	ID           uint32
	TimestampSec uint32
	App          string
	Title        string
	Body         string
	Actions      []string
	Category     string // generic, comment, like, zap, call
	AmountSats   uint32
	// ReplyMask has bit i set when action i takes typed text (a reply).
	ReplyMask uint8
	// Quiet updates a notification the watch already has: no buzz, no pop-up.
	Quiet bool
}

// watchEventSink is an optional interface implemented by watchDevice backends
// that route phone notifications, Roadstr navigation, and calls into SpellboundOS.
type watchEventSink interface {
	postNotification(n CompanionNotification) error
	dismissNotification(id uint32) error
	updateNav(nav NavBanner) error
	clearNav() error
	updateCall(call CallBanner) error
}

type watchMediaSink interface {
	updateMedia(st RemoteMediaState) error
}

func readLenPrefixedString(payload []byte, off *int) (string, error) {
	if *off >= len(payload) {
		return "", errors.New("truncated length-prefixed string")
	}
	n := int(payload[*off])
	*off++
	if *off+n > len(payload) {
		return "", errors.New("string exceeds payload bounds")
	}
	s := string(payload[*off : *off+n])
	*off += n
	return s, nil
}

func notifyCategoryName(code byte) string {
	switch code {
	case 1:
		return "comment"
	case 2:
		return "like"
	case 3:
		return "zap"
	case 4:
		return "call"
	default:
		return "generic"
	}
}

func navManeuverName(code byte) string {
	names := [...]string{
		"none",
		"straight",
		"slight-left",
		"left",
		"sharp-left",
		"slight-right",
		"right",
		"sharp-right",
		"uturn",
		"roundabout",
		"arrive",
	}
	if int(code) < len(names) {
		return names[code]
	}
	return "straight"
}

func callStateName(code byte) string {
	switch code {
	case 1:
		return "ringing"
	case 2:
		return "active"
	default:
		return "idle"
	}
}

// notifyFlagQuiet, in the reply mask byte, marks a silent update.
const notifyFlagQuiet = 0x80

func decodeNotifyPost(payload []byte) (CompanionNotification, error) {
	if len(payload) < 12 {
		return CompanionNotification{}, errors.New("notify payload too short")
	}
	n := CompanionNotification{
		ID:           binary.LittleEndian.Uint32(payload[0:4]),
		TimestampSec: binary.LittleEndian.Uint32(payload[4:8]),
		Category:     "generic",
	}
	off := 8
	var err error
	if n.App, err = readLenPrefixedString(payload, &off); err != nil {
		return CompanionNotification{}, err
	}
	if n.Title, err = readLenPrefixedString(payload, &off); err != nil {
		return CompanionNotification{}, err
	}
	if n.Body, err = readLenPrefixedString(payload, &off); err != nil {
		return CompanionNotification{}, err
	}
	if off >= len(payload) {
		return CompanionNotification{}, errors.New("missing action count")
	}
	actCount := int(payload[off])
	off++
	if actCount > 4 {
		return CompanionNotification{}, errors.New("too many notification actions")
	}
	if actCount > 0 {
		n.Actions = make([]string, 0, actCount)
		for i := 0; i < actCount; i++ {
			act, err := readLenPrefixedString(payload, &off)
			if err != nil {
				return CompanionNotification{}, err
			}
			n.Actions = append(n.Actions, act)
		}
	}
	// Optional 5-byte Nostr trailer (category u8 + satoshis u32 LE).
	if off+5 <= len(payload) {
		n.Category = notifyCategoryName(payload[off])
		n.AmountSats = binary.LittleEndian.Uint32(payload[off+1 : off+5])
		off += 5
		// Optional reply mask after the trailer: which actions take text.
		if off < len(payload) {
			n.ReplyMask = payload[off] & (1<<len(n.Actions) - 1)
			n.Quiet = payload[off]&notifyFlagQuiet != 0
			off++
		}
	}
	return n, nil
}

// decodeNotifyMore splits a msgNotifyMore payload. Bytes that are not UTF-8
// are replaced, so a split character never reaches the screen half-made.
func decodeNotifyMore(payload []byte) (uint32, string, error) {
	if len(payload) < 5 {
		return 0, "", errors.New("notify-more payload too short")
	}
	return binary.LittleEndian.Uint32(payload[:4]), strings.ToValidUTF8(string(payload[4:]), "\uFFFD"), nil
}

// encodeNotifyAction is the payload of msgNotifyAction.
func encodeNotifyAction(id uint32, index uint8) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, id), index)
}

// maxReplyBytes keeps a reply within one frame (256 bytes of payload).
const maxReplyBytes = 240

// encodeNotifyReply is the payload of msgNotifyReply; the text is cut at a
// character boundary to fit one frame.
func encodeNotifyReply(id uint32, index uint8, text string) []byte {
	text = truncateUTF8(strings.TrimSpace(text), maxReplyBytes)
	out := append(binary.LittleEndian.AppendUint32(nil, id), index, byte(len(text)))
	return append(out, text...)
}

// truncateUTF8 cuts s to at most n bytes without splitting a character.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func decodeNavUpdate(payload []byte) (NavBanner, error) {
	if len(payload) < 10 {
		return NavBanner{}, errors.New("nav payload too short")
	}
	nav := NavBanner{
		Active:         true,
		Maneuver:       navManeuverName(payload[0]),
		RoundaboutExit: payload[1],
		DistanceM:      binary.LittleEndian.Uint32(payload[2:6]),
		ETAMin:         binary.LittleEndian.Uint16(payload[6:8]),
	}
	off := 8
	var err error
	if nav.Street, err = readLenPrefixedString(payload, &off); err != nil {
		return NavBanner{}, err
	}
	if nav.NextStreet, err = readLenPrefixedString(payload, &off); err != nil {
		return NavBanner{}, err
	}
	return nav, nil
}

func decodeCallState(payload []byte) (CallBanner, error) {
	if len(payload) < 3 {
		return CallBanner{}, errors.New("call payload too short")
	}
	call := CallBanner{State: callStateName(payload[0])}
	off := 1
	var err error
	if call.Caller, err = readLenPrefixedString(payload, &off); err != nil {
		return CallBanner{}, err
	}
	if call.Number, err = readLenPrefixedString(payload, &off); err != nil {
		return CallBanner{}, err
	}
	return call, nil
}

// alertDeduplicator suppresses duplicate Nostr notifications arriving from multiple
// clients (e.g. Outkast + Amethyst + Primal) within a sliding window so the watch
// plays only one SpellboundFx animation per interaction.
type alertDeduplicator struct {
	mu      sync.Mutex
	window  time.Duration
	entries map[string]time.Time
}

func newAlertDeduplicator(window time.Duration) *alertDeduplicator {
	if window <= 0 {
		window = 120 * time.Second
	}
	return &alertDeduplicator{
		window:  window,
		entries: make(map[string]time.Time),
	}
}

func (d *alertDeduplicator) Admit(category, author, body string, amountMsat uint64, now time.Time) bool {
	if category != "zap" && category != "like" && category != "comment" && category != "mention" {
		return true
	}
	actor := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(author), "@"))
	key := category + "|" + actor
	if category == "zap" {
		key = fmt.Sprintf("zap|%s|%d", actor, amountMsat)
	} else if category == "comment" || category == "mention" {
		snippet := strings.ToLower(strings.TrimSpace(body))
		if len(snippet) > 40 {
			snippet = snippet[:40]
		}
		key = category + "|" + actor + "|" + snippet
	}
	if now.IsZero() {
		now = time.Now()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, ts := range d.entries {
		if now.Sub(ts) > d.window || ts.Sub(now) > d.window {
			delete(d.entries, k)
		}
	}
	if prev, ok := d.entries[key]; ok {
		diff := now.Sub(prev)
		if diff < 0 {
			diff = -diff
		}
		if diff <= d.window {
			return false
		}
	}
	if len(d.entries) >= 256 {
		clear(d.entries)
	}
	d.entries[key] = now
	return true
}

// osWatchBridge connects the encrypted BLE companion link to SpellboundOS runtime subsystems.
type osWatchBridge struct {
	linuxWatch
	rt          *osRuntime
	chunks      *ChunkReassembler
	faceChunks  *ChunkReassembler
	faceChunkMu sync.Mutex
	dedup       *alertDeduplicator
	limiter     *notificationLimiter
}

const (
	notificationBurst  = 60.0
	notificationPerSec = 2.0
)

// notificationLimiter is a token bucket on companion notifications. A phone
// that is compromised or buggy could otherwise keep the watch vibrating, lit
// and rewriting its alert cache. The allowance is generous enough for a burst
// of zaps or a catch-up after a reconnect.
type notificationLimiter struct {
	mu      sync.Mutex
	tokens  float64
	last    time.Time
	dropped uint64
}

func newNotificationLimiter() *notificationLimiter {
	return &notificationLimiter{tokens: notificationBurst}
}

// allow spends a token. It reports whether the notification may pass and, for
// a refusal, how many have been refused so far (so logs can stay sparse).
func (l *notificationLimiter) allow(now time.Time) (ok bool, dropped uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() {
		if elapsed := now.Sub(l.last).Seconds(); elapsed > 0 {
			l.tokens = min(notificationBurst, l.tokens+elapsed*notificationPerSec)
		}
	}
	l.last = now
	if l.tokens >= 1 {
		l.tokens--
		return true, l.dropped
	}
	l.dropped++
	return false, l.dropped
}

func newOSWatchBridge(rt *osRuntime, allowClockSet bool) *osWatchBridge {
	return &osWatchBridge{
		linuxWatch: linuxWatch{
			powerSupply:   defaultPowerSupplyDir,
			allowClockSet: allowClockSet,
		},
		rt:      rt,
		chunks:  newChunkReassembler(),
		dedup:   newAlertDeduplicator(120 * time.Second),
		limiter: newNotificationLimiter(),
	}
}

func (b *osWatchBridge) status() watchStatus {
	s := b.linuxWatch.status()
	if b.rt != nil && b.rt.power != nil {
		bat := b.rt.power.Snapshot().Battery
		if bat.Present && bat.Capacity >= 0 && bat.Capacity <= 100 {
			s.battery = byte(bat.Capacity)
			if bat.Charging {
				s.charging = 1
			} else {
				s.charging = 0
			}
		}
	}
	if b.rt != nil && b.rt.sensors != nil {
		snap := b.rt.sensors.Snapshot()
		s.supported = snap.SupportedMask & featureMask
		s.enabled = snap.EnabledMask & s.supported
		if snap.HasSteps {
			s.steps = snap.Steps
		}
		if snap.HasHeartRate {
			s.heartRate = snap.HeartRateBPM
		}
	}
	if b.rt != nil && b.rt.ui != nil && b.rt.store != nil {
		s.supported |= featureFace
	}
	return s
}

func (b *osWatchBridge) setFeature(feature byte, enabled bool) error {
	if b.rt != nil && b.rt.sensors != nil {
		return b.rt.sensors.SetFeature(feature, enabled)
	}
	return b.linuxWatch.setFeature(feature, enabled)
}

func (b *osWatchBridge) setTime(seconds int64) error {
	return b.setTimeWithTZ(seconds, 0)
}

func (b *osWatchBridge) setTimeWithTZ(seconds int64, tzOffsetMin int16) error {
	b.rt.touchLink()
	if b.rt != nil && b.rt.clock != nil {
		return b.rt.clock.ApplyCompanionTime(time.Unix(seconds, 0).UTC(), tzOffsetMin)
	}
	return b.linuxWatch.setTime(seconds)
}

func (b *osWatchBridge) receiveChunk(payload []byte) ([]byte, error) {
	b.rt.touchLink()
	if b.chunks == nil {
		b.chunks = newChunkReassembler()
	}
	if len(payload) < 2 {
		return nil, errors.New("chunk payload too short")
	}
	tid := binary.LittleEndian.Uint16(payload[0:2])
	reassembler := b.chunks
	if len(payload) >= chunkHeaderLen && payload[2] == chunkKindFace {
		b.faceChunkMu.Lock()
		defer b.faceChunkMu.Unlock()
		total := binary.LittleEndian.Uint16(payload[5:7])
		index := binary.LittleEndian.Uint16(payload[3:5])
		length := len(payload) - chunkHeaderLen
		limit := (maxFaceBytes + maxChunkDataLen - 1) / maxChunkDataLen
		if total == 0 || int(total) > limit || length == 0 || length > maxChunkDataLen ||
			int(index)*maxChunkDataLen+length > maxFaceBytes ||
			(index+1 < total && length != maxChunkDataLen) {
			return nil, errors.New("invalid watch face chunk size")
		}
		if index == 0 {
			b.faceChunks = newChunkReassembler()
		}
		if b.faceChunks == nil {
			return nil, errors.New("missing initial watch face chunk")
		}
		reassembler = b.faceChunks
	}
	next, done, err := reassembler.FeedChunk(payload)
	if err != nil {
		return nil, err
	}
	if done != nil && done.Kind == chunkKindFace {
		if b.rt == nil || b.rt.ui == nil || b.rt.store == nil {
			return nil, errors.New("watch face installation unavailable")
		}
		if err := b.rt.ui.installWatchFace(done.Data); err != nil {
			return nil, err
		}
	}
	if done != nil && done.Kind == chunkKindApp {
		if b.rt == nil || b.rt.ui == nil || b.rt.apps == nil {
			return nil, errors.New("app installation unavailable")
		}
		// The signature and every rule are checked here, not only on the phone.
		if _, err := b.rt.ui.installApp(done.Data); err != nil {
			return nil, err
		}
	}
	if done != nil && done.Kind == chunkKindNavMap {
		if b.rt == nil || b.rt.ui == nil {
			return nil, errors.New("map screen unavailable")
		}
		if err := b.rt.ui.setNavScene(done.Data); err != nil {
			return nil, err
		}
		return encodeChunkAck(tid, next, true), nil // every few hundred metres: not worth an event
	}
	if done != nil && b.rt != nil && b.rt.bus != nil {
		b.rt.bus.Publish(OSEvent{
			Topic:  "companion",
			Type:   "chunk_transfer_complete",
			Source: "watch-bridge",
			Payload: map[string]any{
				"transfer_id": done.TransferID,
				"kind":        done.Kind,
				"bytes":       len(done.Data),
			},
		})
	}
	return encodeChunkAck(tid, next, done != nil), nil
}

func (b *osWatchBridge) postNotification(n CompanionNotification) error {
	b.rt.touchLink()
	if b.rt == nil || b.rt.bus == nil {
		return nil
	}
	if b.limiter != nil {
		if ok, dropped := b.limiter.allow(time.Now()); !ok {
			if b.rt.logs != nil && (dropped == 1 || dropped%100 == 0) {
				b.rt.logs.Log("warn", "watch-bridge", "notification flood: %d dropped so far", dropped)
			}
			return nil
		}
	}
	amountMsat := uint64(n.AmountSats) * 1000
	evTime := time.Now()
	if n.TimestampSec > 0 {
		evTime = time.Unix(int64(n.TimestampSec), 0)
	}
	if b.dedup != nil && !b.dedup.Admit(n.Category, n.Title, n.Body, amountMsat, evTime) {
		return nil
	}
	source := "companion"
	if strings.TrimSpace(n.App) != "" {
		source = "companion:" + n.App
	}
	// Companion notifications parsed from Android NotificationListener are explicitly
	// marked parsed_notification, never cryptographically verified payments.
	verStatus := VerifyParsedNotification
	if n.Category == "generic" {
		verStatus = VerifyUnknown
	}
	b.rt.bus.Publish(OSEvent{
		Topic:  "notification",
		Type:   n.Category,
		Source: source,
		Payload: map[string]any{
			"id":                  n.ID,
			"app":                 n.App,
			"source_client":       n.App,
			"author":              n.Title,
			"summary":             n.Body,
			"sats":                uint64(n.AmountSats),
			"amount_msat":         amountMsat,
			"verification_status": verStatus,
			"actions":             n.Actions,
			"reply_mask":          n.ReplyMask,
			"quiet":               n.Quiet,
		},
	})
	return nil
}

// appendNotificationBody adds the rest of a long body to the alert it
// belongs to (msgNotifyMore), and refreshes the screen if it shows it.
func (b *osWatchBridge) appendNotificationBody(id uint32, more string) error {
	if b.rt == nil || b.rt.store == nil {
		return nil
	}
	if b.rt.store.AppendAlertBody(id, more) && b.rt.ui != nil {
		b.rt.ui.AlertChanged(id, false)
	}
	return nil
}

// notificationResult is what became of an action or reply the watch asked for.
// The screen already said "sent": only a failure is worth a word.
func (b *osWatchBridge) notificationResult(id uint32, index uint8, done bool) error {
	if done || b.rt == nil {
		return nil
	}
	if b.rt.logs != nil {
		b.rt.logs.Log("warn", "watch-bridge", "the phone could not run action %d of notification %d", index, id)
	}
	if u := b.rt.ui; u != nil {
		u.with(func() { u.toastLocked(tr(u.langLocked(), "notif.action.failed"), true) })
		u.requestRender()
	}
	return nil
}

// setPhoneLanguage makes the watch follow the app's language. It acts when
// that language changes, so a different choice made on the watch stays.
func (b *osWatchBridge) setPhoneLanguage(code string) error {
	if !validLanguage(code) {
		return errors.New("language not available on the watch")
	}
	if b.rt == nil || b.rt.store == nil || b.rt.store.Config().PhoneLanguage == code {
		return nil
	}
	set := func(c *OSConfig) { c.PhoneLanguage, c.Language = code, code }
	if b.rt.ui != nil {
		b.rt.ui.setConfig(set, nil)
		b.rt.ui.requestRender()
		return nil
	}
	_, err := b.rt.store.UpdateConfig(func(c *OSConfig) error { set(c); return nil })
	return err
}

func (b *osWatchBridge) dismissNotification(id uint32) error {
	if b.rt == nil || b.rt.bus == nil {
		return nil
	}
	// Dismissed on the phone (read, answered, a call that ended): it leaves
	// the watch too, and its pop-up even when the list no longer holds it.
	if b.rt.store != nil {
		b.rt.store.RemoveAlertByPhoneID(id)
	}
	if b.rt.ui != nil {
		b.rt.ui.AlertChanged(id, true)
	}
	b.rt.bus.Publish(OSEvent{
		Topic:   "notification",
		Type:    "dismiss",
		Source:  "companion",
		Payload: map[string]any{"id": id},
	})
	return nil
}

func (b *osWatchBridge) updateNav(nav NavBanner) error {
	b.rt.touchLink()
	if b.rt == nil || b.rt.bus == nil {
		return nil
	}
	b.rt.bus.Publish(OSEvent{
		Topic:  "nav",
		Type:   "update",
		Source: "companion",
		Payload: map[string]any{
			"new_step":        b.rt.navSteps.next(nav.Maneuver, nav.RoundaboutExit, nav.Street, nav.DistanceM),
			"maneuver":        nav.Maneuver,
			"roundabout_exit": nav.RoundaboutExit,
			"distance_m":      nav.DistanceM,
			"eta_min":         nav.ETAMin,
			"street":          nav.Street,
			"next_street":     nav.NextStreet,
		},
	})
	return nil
}

func (b *osWatchBridge) clearNav() error {
	if b.rt == nil || b.rt.bus == nil {
		return nil
	}
	b.rt.navSteps.reset()
	b.rt.bus.Publish(OSEvent{
		Topic:  "nav",
		Type:   "clear",
		Source: "companion",
	})
	return nil
}

func (b *osWatchBridge) updateCall(call CallBanner) error {
	if b.rt == nil || b.rt.bus == nil {
		return nil
	}
	b.rt.bus.Publish(OSEvent{
		Topic:  "call",
		Type:   call.State,
		Source: "companion",
		Payload: map[string]any{
			"caller": call.Caller,
			"number": call.Number,
		},
	})
	return nil
}

func (b *osWatchBridge) updateMedia(st RemoteMediaState) error {
	b.rt.touchLink()
	if b.rt != nil && b.rt.media != nil {
		b.rt.media.UpdateRemoteState(st)
	}
	return nil
}
