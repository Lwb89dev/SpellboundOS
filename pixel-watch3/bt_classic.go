package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Bluetooth Classic (BR/EDR) on the same Broadcom controller as the BLE
// link, for one thing: phone calls. The watch is a Hands-Free unit (HFP)
// to the one phone it is paired with; the call's voice comes over SCO in
// HCI packets (the controller encodes CVSD), and goes to the watch's
// speaker and comes from its microphone (call_audio.go).
//
// It is off until the owner turns "Calls on the watch" on. Then the watch
// is connectable for its phone (page scan, 11 ms every 1.28 s) and
// discoverable only while pairing. Pairing is Secure Simple Pairing with
// the six-digit number shown on both screens; the link key is sealed on
// userdata like the other secrets.

const (
	hciEvtConnComplete      = 0x03
	hciEvtConnRequest       = 0x04
	hciEvtAuthComplete      = 0x06
	hciEvtEncryptChange     = 0x08
	hciEvtPINRequest        = 0x16
	hciEvtLinkKeyRequest    = 0x17
	hciEvtLinkKeyNotify     = 0x18
	hciEvtSyncConnComplete  = 0x2C
	hciEvtSyncConnChanged   = 0x2D
	hciEvtEncryptKeyRefresh = 0x30
	hciEvtIOCapRequest      = 0x31
	hciEvtIOCapResponse     = 0x32
	hciEvtUserConfirm       = 0x33
	hciEvtUserPasskey       = 0x34
	hciEvtSimplePairingDone = 0x36

	hciOpCreateConn         = 0x0405
	hciOpAcceptConn         = 0x0409
	hciOpRejectConn         = 0x040A
	hciOpLinkKeyReply       = 0x040B
	hciOpLinkKeyNegReply    = 0x040C
	hciOpPINNegReply        = 0x040E
	hciOpAuthRequested      = 0x0411
	hciOpSetEncryption      = 0x0413
	hciOpSetupSync          = 0x0428
	hciOpAcceptSync         = 0x0429
	hciOpRejectSync         = 0x042A
	hciOpIOCapReply         = 0x042B
	hciOpUserConfirmReply   = 0x042C
	hciOpUserConfirmNeg     = 0x042D
	hciOpIOCapNegReply      = 0x0434
	hciOpDefaultLinkPolicy  = 0x080F
	hciOpWriteLocalName     = 0x0C13
	hciOpWriteScanEnable    = 0x0C1A
	hciOpWritePageScanAct   = 0x0C1C
	hciOpWriteInqScanAct    = 0x0C1E
	hciOpWriteClassOfDevice = 0x0C24
	hciOpWriteVoiceSetting  = 0x0C26
	hciOpWriteEIR           = 0x0C52
	hciOpWriteSSPMode       = 0x0C56
	hciOpWriteSCHostSupport = 0x0C7A
	hciOpReadBufferSize     = 0x1005
	hciOpBCMSCORouting      = 0xFC1C // Broadcom Write_SCO_PCM_Int_Param

	btClassOfDevice  = 0x200704 // Audio service; Wearable, wrist watch
	btVoiceSetting   = 0x0060   // linear 16-bit PCM to the host, CVSD on air
	btPairingWindow  = 3 * time.Minute
	btConfirmTimeout = 30 * time.Second
	btBondFile       = "bt/phone"
)

// btHCI is what the classic host needs from the HCI transport.
type btHCI interface {
	Command(ctx context.Context, op uint16, params []byte) ([]byte, error)
	WriteACL(handle uint16, pb uint8, data []byte) error
	WriteSCO(handle uint16, data []byte) error
}

// btAddr is a device address in HCI order (least significant octet first).
type btAddr [6]byte

func (a btAddr) String() string {
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", a[5], a[4], a[3], a[2], a[1], a[0])
}

// btBond is the paired phone.
type btBond struct {
	Addr    string `json:"addr"` // display order
	Key     string `json:"key"`  // hex
	KeyType byte   `json:"key_type"`
}

func (b *btBond) addr() (btAddr, bool) {
	var a btAddr
	var d [6]byte
	if b == nil {
		return a, false
	}
	if n, _ := fmt.Sscanf(b.Addr, "%02X:%02X:%02X:%02X:%02X:%02X", &d[0], &d[1], &d[2], &d[3], &d[4], &d[5]); n != 6 {
		return a, false
	}
	for i := range a {
		a[i] = d[5-i]
	}
	return a, true
}

// btUI is how the classic host talks to the owner.
type btUI struct {
	// confirmPairing shows the number; answer must be called once.
	confirmPairing func(number uint32, answer func(ok bool))
	paired         func(ok bool)
	changed        func()
}

// btPhoneLink is the ACL connection to the phone.
type btPhoneLink struct {
	handle    uint16
	addr      btAddr
	l2        *l2Link
	outgoing  bool
	encrypted bool
	rfc       *rfcSession
	rfcChan   *l2Chan
	dlc       *rfcDLC
	hfp       *hfpClient
	sdpBuf    []byte
	since     time.Time
	sdpAsked  bool // the phone's Audio Gateway was looked up
}

// btClassic is the host: one goroutine (run) owns all of its state but mu's.
type btClassic struct {
	hci    btHCI
	logs   *RingLog
	dir    string // state directory for the bond
	name   string
	ui     btUI
	calls  *callManager
	events chan func()

	mu        sync.Mutex // the read loop asks about handles
	handles   map[uint16]bool
	scoHandle uint16
	ready     bool
	status    btStatus

	// Owned by run.
	aclLen        int
	bond          *btBond
	link          *btPhoneLink
	pairingUntil  time.Time
	confirmCancel chan struct{}
	nextDial      time.Time
	dialBackoff   time.Duration
	dialing       bool
	sdp           *sdpServer
	enabled       bool
	now           func() time.Time
}

func newBTClassic(hci btHCI, dir, name string, logs *RingLog, calls *callManager) *btClassic {
	return &btClassic{hci: hci, dir: dir, name: name, logs: logs, calls: calls,
		events: make(chan func(), 64), handles: map[uint16]bool{}, sdp: newSDPServer(),
		aclLen: 1021, now: time.Now}
}

func (c *btClassic) logf(level, format string, args ...any) {
	if c.logs != nil {
		c.logs.Log(level, "bt-classic", format, args...)
	}
}

// post runs fn on the host goroutine.
func (c *btClassic) post(fn func()) {
	select {
	case c.events <- fn:
	default:
		c.logf("warn", "classic event queue full: dropped")
	}
}

// Run sets the controller up and serves events until ctx ends.
func (c *btClassic) Run(ctx context.Context) {
	c.bond = c.loadBond()
	c.enabled = true
	if err := c.setup(ctx); err != nil {
		c.logf("warn", "classic setup: %v", err)
	}
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
	c.applyScan(ctx)
	c.changed()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case fn := <-c.events:
			fn()
		case <-tick.C:
			c.tick(ctx)
		}
	}
}

func (c *btClassic) cmd(ctx context.Context, op uint16, params []byte) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return c.hci.Command(cctx, op, params)
}

func (c *btClassic) setup(ctx context.Context) error {
	if rsp, err := c.cmd(ctx, hciOpReadBufferSize, nil); err == nil && len(rsp) >= 7 {
		if n := int(binary.LittleEndian.Uint16(rsp)); n >= 27 {
			c.aclLen = n
		}
		c.logf("info", "BR/EDR buffers: acl=%d×%d sco=%d×%d", binary.LittleEndian.Uint16(rsp), binary.LittleEndian.Uint16(rsp[3:]),
			rsp[2], binary.LittleEndian.Uint16(rsp[5:]))
	}
	var errs []error
	step := func(what string, op uint16, p []byte) {
		if _, err := c.cmd(ctx, op, p); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	cod := []byte{btClassOfDevice & 0xFF, btClassOfDevice >> 8 & 0xFF, btClassOfDevice >> 16}
	step("class of device", hciOpWriteClassOfDevice, cod)
	name := make([]byte, 248)
	copy(name, truncateUTF8(c.name, 247))
	step("local name", hciOpWriteLocalName, name)
	step("simple pairing", hciOpWriteSSPMode, []byte{1})
	_, _ = c.cmd(ctx, hciOpWriteSCHostSupport, []byte{1})           // not every controller has it
	step("link policy", hciOpDefaultLinkPolicy, []byte{0x05, 0x00}) // role switch, sniff
	step("voice setting", hciOpWriteVoiceSetting, binary.LittleEndian.AppendUint16(nil, btVoiceSetting))
	// SCO to the host over HCI (routing 1 = transport) rather than the PCM
	// pins the stock image wires to the audio DSP.
	step("SCO routing", hciOpBCMSCORouting, []byte{0x01, 0x00, 0x00, 0x00, 0x00})
	act := binary.LittleEndian.AppendUint16(nil, 0x0800) // every 1.28 s
	act = binary.LittleEndian.AppendUint16(act, 0x0012)  // for 11.25 ms
	step("page scan activity", hciOpWritePageScanAct, act)
	step("inquiry scan activity", hciOpWriteInqScanAct, act)
	step("extended inquiry response", hciOpWriteEIR, buildEIR(c.name))
	return errors.Join(errs...)
}

// buildEIR is the inquiry answer: the name and the Hands-Free service.
func buildEIR(name string) []byte {
	out := make([]byte, 241)
	out[0] = 1 // FEC required
	n := truncateUTF8(name, 60)
	p := 1
	out[p], out[p+1] = byte(len(n)+1), 0x09
	copy(out[p+2:], n)
	p += 2 + len(n)
	out[p], out[p+1] = 5, 0x03
	binary.LittleEndian.PutUint16(out[p+2:], uuidHandsfree)
	binary.LittleEndian.PutUint16(out[p+4:], uuidGenericAudio)
	return out
}

// applyScan sets what the controller answers: inquiries only while pairing,
// pages while there is a phone to come back (or pairing).
func (c *btClassic) applyScan(ctx context.Context) {
	scan := byte(0)
	if c.enabled && (c.bond != nil || c.pairing()) {
		scan = 0x02
	}
	if c.enabled && c.pairing() {
		scan = 0x03
	}
	if _, err := c.cmd(ctx, hciOpWriteScanEnable, []byte{scan}); err != nil {
		c.logf("warn", "scan enable %d: %v", scan, err)
	}
}

func (c *btClassic) pairing() bool { return c.now().Before(c.pairingUntil) }

func (c *btClassic) tick(ctx context.Context) {
	if !c.pairingUntil.IsZero() && !c.pairing() {
		c.pairingUntil = time.Time{}
		c.applyScan(ctx)
		c.changed()
	}
	if l := c.link; l != nil && l.hfp != nil {
		l.hfp.Tick()
	}
	// The phone connected but has not opened Hands-Free: open it from here.
	if l := c.link; l != nil && l.encrypted && l.rfc == nil && !l.sdpAsked && c.now().Sub(l.since) > 4*time.Second {
		l.sdpAsked = true
		c.queryAG()
	}
	if c.enabled && c.link == nil && !c.dialing && c.bond != nil && !c.pairing() && !c.now().Before(c.nextDial) {
		c.dial(ctx)
	}
}

// changed refreshes the status snapshot (host goroutine) and tells the screen.
func (c *btClassic) changed() {
	st := btStatus{Pairing: c.pairing()}
	if c.bond != nil {
		st.Paired = c.bond.Addr
	}
	if c.link != nil {
		st.Connected = true
		st.HFP = c.link.hfp != nil && c.link.hfp.slcUp
	}
	c.mu.Lock()
	st.Ready, st.Audio = c.ready, c.scoHandle != 0
	c.status = st
	c.mu.Unlock()
	if c.ui.changed != nil {
		c.ui.changed()
	}
}

// ---- requests from the rest of the watch (any goroutine) -------------------

// Shutdown leaves the controller quiet: no scans, no phone link.
func (c *btClassic) Shutdown() {
	done := make(chan struct{})
	c.post(func() {
		defer close(done)
		c.enabled = false
		if c.link != nil {
			c.disconnect(c.link.handle)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		c.applyScan(ctx)
	})
	select {
	case <-done:
	case <-time.After(6 * time.Second):
	}
}

// callsPairRequest opens the pairing window when the companion app asks;
// false when calls on the watch are off. Set by the runtime.
var callsPairRequest = func() bool { return false }

// StartPairing makes the watch discoverable for a few minutes.
func (c *btClassic) StartPairing() {
	c.post(func() {
		c.pairingUntil = c.now().Add(btPairingWindow)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.applyScan(ctx)
		c.changed()
	})
}

// Forget drops the paired phone.
func (c *btClassic) Forget() {
	c.post(func() {
		c.bond = nil
		_ = os.Remove(filepath.Join(c.dir, btBondFile))
		if c.link != nil {
			c.disconnect(c.link.handle)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.applyScan(ctx)
		c.changed()
	})
}

// btStatus is for the settings screen and the console.
type btStatus struct {
	Ready     bool
	Paired    string // the phone's address, empty when none
	Pairing   bool
	Connected bool
	HFP       bool
	Audio     bool
}

// Status is the last snapshot; it never waits.
func (c *btClassic) Status() btStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// HFP runs fn with the phone's HFP client, if the service connection is up.
func (c *btClassic) HFP(fn func(h *hfpClient)) bool {
	done := make(chan bool, 1)
	c.post(func() {
		if c.link != nil && c.link.hfp != nil && c.link.hfp.slcUp {
			fn(c.link.hfp)
			done <- true
			return
		}
		done <- false
	})
	select {
	case ok := <-done:
		return ok
	case <-time.After(time.Second):
		return false
	}
}

// ConnectAudio asks for the call's voice on the watch (the HF opens SCO).
func (c *btClassic) ConnectAudio() {
	c.post(func() {
		c.mu.Lock()
		up := c.scoHandle != 0
		c.mu.Unlock()
		if c.link == nil || up {
			return
		}
		p := binary.LittleEndian.AppendUint16(nil, c.link.handle)
		p = binary.LittleEndian.AppendUint32(p, 8000)
		p = binary.LittleEndian.AppendUint32(p, 8000)
		p = binary.LittleEndian.AppendUint16(p, 0xFFFF)
		p = binary.LittleEndian.AppendUint16(p, btVoiceSetting)
		p = append(p, 0xFF)
		p = binary.LittleEndian.AppendUint16(p, 0x003F)
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if _, err := c.cmd(ctx, hciOpSetupSync, p); err != nil {
			c.logf("warn", "audio connection: %v", err)
		}
	})
}

// DropAudio sends the call's voice back to the phone.
func (c *btClassic) DropAudio() {
	c.post(func() {
		c.mu.Lock()
		h := c.scoHandle
		c.mu.Unlock()
		if h != 0 {
			c.disconnect(h)
		}
	})
}

// ---- the read loop's side (HCI reader goroutine) --------------------------

// OwnsHandle says whether a connection handle is one of the classic links.
func (c *btClassic) OwnsHandle(h uint16) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.handles[h] || (h != 0 && h == c.scoHandle)
}

// classicEvent says whether an event code belongs to BR/EDR.
func classicEvent(code byte) bool {
	switch code {
	case hciEvtConnComplete, hciEvtConnRequest, hciEvtAuthComplete, hciEvtPINRequest,
		hciEvtLinkKeyRequest, hciEvtLinkKeyNotify, hciEvtSyncConnComplete, hciEvtSyncConnChanged,
		hciEvtIOCapRequest, hciEvtIOCapResponse, hciEvtUserConfirm, hciEvtUserPasskey, hciEvtSimplePairingDone,
		0x07, 0x0B, 0x12, 0x14, 0x1B, 0x1D, 0x20, 0x23, 0x3D:
		return true
	}
	return false
}

// HandleEvent takes an event the BLE side does not own. It reports whether
// the event was the classic host's.
func (c *btClassic) HandleEvent(code byte, payload []byte) bool {
	byHandle := func(off int) bool {
		return len(payload) >= off+2 && c.OwnsHandle(binary.LittleEndian.Uint16(payload[off:])&0x0FFF)
	}
	switch {
	case classicEvent(code):
	case code == hciEvtDisconnComplete || code == hciEvtEncryptChange || code == hciEvtEncryptKeyRefresh:
		if !byHandle(1) {
			return false
		}
	default:
		return false
	}
	if code == hciEvtConnComplete && len(payload) >= 11 && payload[0] == 0 && payload[9] == 0x01 {
		// Own the ACL handle at once: the phone's first L2CAP packets can come
		// before the host goroutine has handled this event.
		c.mu.Lock()
		c.handles[binary.LittleEndian.Uint16(payload[1:])&0x0FFF] = true
		c.mu.Unlock()
	}
	p := append([]byte(nil), payload...)
	c.post(func() { c.event(code, p) })
	return true
}

// HandleACL takes an ACL packet for a classic handle.
func (c *btClassic) HandleACL(handleFlags uint16, data []byte) bool {
	h := handleFlags & 0x0FFF
	if !c.OwnsHandle(h) {
		return false
	}
	pb := uint8(handleFlags>>12) & 3
	d := append([]byte(nil), data...)
	c.post(func() {
		if c.link != nil && c.link.handle == h {
			c.link.l2.ReceiveACL(pb, d)
		}
	})
	return true
}

// HandleSCO takes a voice packet; it goes straight to the call audio.
func (c *btClassic) HandleSCO(handle uint16, data []byte) {
	c.mu.Lock()
	ours := handle&0x0FFF == c.scoHandle && c.scoHandle != 0
	c.mu.Unlock()
	if ours && c.calls != nil {
		c.calls.audio.onSCO(data)
	}
}

// ---- events (host goroutine) ----------------------------------------------

func addrAt(p []byte, off int) (a btAddr, ok bool) {
	if len(p) < off+6 {
		return a, false
	}
	copy(a[:], p[off:off+6])
	return a, true
}

func (c *btClassic) reply(op uint16, p []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if _, err := c.cmd(ctx, op, p); err != nil {
		c.logf("warn", "HCI 0x%04x: %v", op, err)
	}
}

func (c *btClassic) isBonded(a btAddr) bool {
	b, ok := c.bond.addr()
	return ok && b == a
}

func (c *btClassic) event(code byte, p []byte) {
	switch code {
	case hciEvtConnRequest:
		a, ok := addrAt(p, 0)
		if !ok || len(p) < 10 {
			return
		}
		linkType := p[9]
		if linkType == 0x01 { // ACL
			if c.enabled && c.link == nil && (c.pairing() || c.isBonded(a)) {
				c.reply(hciOpAcceptConn, append(a[:], 0x01)) // stay peripheral
				return
			}
			c.logf("info", "refused a connection from %s", a)
			c.reply(hciOpRejectConn, append(a[:], 0x0F))
			return
		}
		// SCO or eSCO: the phone brings the call's voice.
		if c.link != nil && c.link.addr == a {
			p := append([]byte(nil), a[:]...)
			p = binary.LittleEndian.AppendUint32(p, 8000)
			p = binary.LittleEndian.AppendUint32(p, 8000)
			p = binary.LittleEndian.AppendUint16(p, 0xFFFF)
			p = binary.LittleEndian.AppendUint16(p, btVoiceSetting)
			p = append(p, 0xFF)
			p = binary.LittleEndian.AppendUint16(p, 0x003F)
			c.reply(hciOpAcceptSync, p)
			return
		}
		c.reply(hciOpRejectSync, append(a[:], 0x0F))
	case hciEvtConnComplete:
		if len(p) < 11 {
			return
		}
		status, handle := p[0], binary.LittleEndian.Uint16(p[1:])&0x0FFF
		a, _ := addrAt(p, 3)
		linkType := p[9]
		if linkType == 0x00 { // a plain SCO link
			c.scoUp(status, handle, a)
			return
		}
		outgoing := c.dialing
		c.dialing = false
		if status != 0 {
			if outgoing {
				c.redial(false)
			}
			return
		}
		c.linkUp(handle, a, outgoing)
	case hciEvtSyncConnComplete:
		if len(p) < 9 {
			return
		}
		a, _ := addrAt(p, 3)
		c.scoUp(p[0], binary.LittleEndian.Uint16(p[1:])&0x0FFF, a)
	case hciEvtDisconnComplete:
		if len(p) < 4 {
			return
		}
		handle, reason := binary.LittleEndian.Uint16(p[1:])&0x0FFF, p[3]
		c.mu.Lock()
		sco := handle == c.scoHandle
		if sco {
			c.scoHandle = 0
		}
		delete(c.handles, handle)
		c.mu.Unlock()
		if sco {
			c.logf("info", "call audio closed (reason 0x%02x)", reason)
			if c.calls != nil {
				c.calls.audioDown()
			}
			c.changed()
			return
		}
		if c.link != nil && c.link.handle == handle {
			c.logf("info", "phone link closed (reason 0x%02x)", reason)
			c.link.l2.Closed()
			c.link = nil
			if c.calls != nil {
				c.calls.hfpConnected(false)
			}
			c.redial(true)
			c.changed()
		}
	case hciEvtLinkKeyRequest:
		a, ok := addrAt(p, 0)
		if !ok {
			return
		}
		if c.isBonded(a) {
			if key, err := hex.DecodeString(c.bond.Key); err == nil && len(key) == 16 {
				c.reply(hciOpLinkKeyReply, append(a[:], key...))
				return
			}
		}
		c.reply(hciOpLinkKeyNegReply, a[:])
	case hciEvtPINRequest:
		if a, ok := addrAt(p, 0); ok {
			c.reply(hciOpPINNegReply, a[:]) // legacy PIN pairing is not offered
		}
	case hciEvtIOCapRequest:
		a, ok := addrAt(p, 0)
		if !ok {
			return
		}
		if c.pairing() || c.isBonded(a) {
			// Display with yes/no, no OOB data, MITM protection with general bonding.
			c.reply(hciOpIOCapReply, append(a[:], 0x01, 0x00, 0x05))
			return
		}
		c.reply(hciOpIOCapNegReply, append(a[:], 0x18))
	case hciEvtUserConfirm:
		a, ok := addrAt(p, 0)
		if !ok || len(p) < 10 {
			return
		}
		number := binary.LittleEndian.Uint32(p[6:]) % 1000000
		if !c.pairing() || c.ui.confirmPairing == nil {
			c.reply(hciOpUserConfirmNeg, a[:])
			return
		}
		c.askConfirm(a, number)
	case hciEvtUserPasskey:
		if a, ok := addrAt(p, 0); ok {
			c.reply(0x042F, a[:]) // passkey entry: negative reply
		}
	case hciEvtLinkKeyNotify:
		a, ok := addrAt(p, 0)
		if !ok || len(p) < 23 {
			return
		}
		if !c.pairing() && !c.isBonded(a) {
			return
		}
		c.bond = &btBond{Addr: a.String(), Key: hex.EncodeToString(p[6:22]), KeyType: p[22]}
		if err := c.saveBond(c.bond); err != nil {
			c.logf("warn", "store the phone's key: %v", err)
		}
		c.logf("info", "paired with %s (key type %d)", a, p[22])
		c.pairingUntil = time.Time{}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		c.applyScan(ctx)
		cancel()
		if c.ui.paired != nil {
			c.ui.paired(true)
		}
		c.changed()
	case hciEvtSimplePairingDone:
		if len(p) >= 1 && p[0] != 0 {
			c.logf("info", "pairing failed (status 0x%02x)", p[0])
			if c.ui.paired != nil {
				c.ui.paired(false)
			}
		}
	case hciEvtAuthComplete:
		if len(p) < 3 || c.link == nil || binary.LittleEndian.Uint16(p[1:])&0x0FFF != c.link.handle {
			return
		}
		if p[0] != 0 {
			c.logf("info", "phone authentication failed (0x%02x)", p[0])
			c.disconnect(c.link.handle)
			return
		}
		c.reply(hciOpSetEncryption, append(binary.LittleEndian.AppendUint16(nil, c.link.handle), 1))
	case hciEvtEncryptChange, hciEvtEncryptKeyRefresh:
		if len(p) < 3 || c.link == nil || binary.LittleEndian.Uint16(p[1:])&0x0FFF != c.link.handle {
			return
		}
		if p[0] == 0 && (code == hciEvtEncryptKeyRefresh || (len(p) >= 4 && p[3] != 0)) {
			first := !c.link.encrypted
			c.link.encrypted = true
			if first && c.link.outgoing && c.link.hfp == nil {
				c.link.sdpAsked = true
				c.queryAG()
			}
		}
	}
}

func (c *btClassic) askConfirm(a btAddr, number uint32) {
	if c.confirmCancel != nil {
		close(c.confirmCancel)
	}
	cancel := make(chan struct{})
	c.confirmCancel = cancel
	var once sync.Once
	answer := func(ok bool) {
		once.Do(func() {
			c.post(func() {
				if c.confirmCancel == cancel {
					c.confirmCancel = nil
				}
				if ok && c.pairing() {
					c.reply(hciOpUserConfirmReply, a[:])
				} else {
					c.reply(hciOpUserConfirmNeg, a[:])
				}
			})
		})
	}
	go func() {
		select {
		case <-cancel:
			answer(false)
		case <-time.After(btConfirmTimeout):
			answer(false)
		}
	}()
	c.ui.confirmPairing(number, answer)
}

func (c *btClassic) scoUp(status byte, handle uint16, a btAddr) {
	if status != 0 || c.link == nil || c.link.addr != a {
		c.logf("info", "call audio connection failed (status 0x%02x)", status)
		return
	}
	c.mu.Lock()
	c.scoHandle = handle
	c.mu.Unlock()
	c.logf("info", "call audio connected (handle 0x%04x)", handle)
	if c.calls != nil && !c.calls.audioUp(handle, c.hci.WriteSCO) {
		// The voice belongs on the phone now (answered there, or ringing).
		c.disconnect(handle)
	}
	c.changed()
}

func (c *btClassic) disconnect(handle uint16) {
	c.reply(hciOpDisconnect, append(binary.LittleEndian.AppendUint16(nil, handle), hciReasonRemoteUserTerminated))
}

func (c *btClassic) linkUp(handle uint16, a btAddr, outgoing bool) {
	if c.link != nil {
		c.disconnect(handle) // one phone at a time; its handle goes with the disconnection
		return
	}
	c.mu.Lock()
	c.handles[handle] = true
	c.mu.Unlock()
	l := &btPhoneLink{handle: handle, addr: a, outgoing: outgoing, since: c.now()}
	l.l2 = newL2Link(handle, func(pdu []byte) error { return c.writeACL(handle, pdu) })
	l.l2.logf = func(format string, args ...any) { c.logf("info", format, args...) }
	l.l2.servers[psmSDP] = func(ch *l2Chan) bool {
		ch.onData = func(ch *l2Chan, sdu []byte) {
			if rsp := c.sdp.handle(sdu); rsp != nil {
				_ = ch.Send(rsp)
			}
		}
		return true
	}
	l.l2.servers[psmRFCOMM] = func(ch *l2Chan) bool {
		if l.rfc != nil {
			return false
		}
		c.attachRFCOMM(l, ch, false)
		return true
	}
	c.link = l
	c.dialBackoff = 0
	c.logf("info", "phone link up: %s handle 0x%04x outgoing=%v", a, handle, outgoing)
	if outgoing {
		c.reply(hciOpAuthRequested, binary.LittleEndian.AppendUint16(nil, handle))
	}
	c.changed()
}

func (c *btClassic) writeACL(handle uint16, pdu []byte) error {
	for off := 0; off < len(pdu); off += c.aclLen {
		end := min(len(pdu), off+c.aclLen)
		pb := uint8(0x02)
		if off > 0 {
			pb = 0x01
		}
		if err := c.hci.WriteACL(handle, pb, pdu[off:end]); err != nil {
			return err
		}
	}
	return nil
}

// queryAG asks the phone where its Audio Gateway listens, then connects.
func (c *btClassic) queryAG() {
	l := c.link
	ch := &l2Chan{}
	var tid uint16 = 1
	ch.onOpen = func(ch *l2Chan) { _ = ch.Send(sdpAGQuery(tid, nil)) }
	ch.onData = func(ch *l2Chan, sdu []byte) {
		part, cont, err := parseSDPSearchAttrRsp(sdu)
		if err != nil {
			c.logf("warn", "phone SDP: %v", err)
			ch.Close()
			return
		}
		l.sdpBuf = append(l.sdpBuf, part...)
		if len(cont) > 0 && len(l.sdpBuf) < 8192 {
			tid++
			_ = ch.Send(sdpAGQuery(tid, cont))
			return
		}
		channel, feats, err := agChannelFromAttrs(l.sdpBuf)
		l.sdpBuf = nil
		ch.Close()
		if err != nil {
			c.logf("warn", "phone SDP: %v", err)
			return
		}
		c.logf("info", "phone Audio Gateway on RFCOMM %d (features 0x%04x)", channel, feats)
		if l.rfc == nil {
			rc := &l2Chan{}
			rc.onOpen = func(rc *l2Chan) {
				c.attachRFCOMM(l, rc, true)
				dlc := c.hfpDLC(l)
				if err := l.rfc.Connect(channel, dlc); err != nil {
					c.logf("warn", "RFCOMM: %v", err)
				}
			}
			rc.onClose = func(*l2Chan, error) {}
			l.l2.Connect(psmRFCOMM, rc)
		}
	}
	ch.onClose = func(_ *l2Chan, err error) {
		if err != nil {
			c.logf("info", "phone SDP closed: %v", err)
		}
	}
	l.l2.Connect(psmSDP, ch)
}

// attachRFCOMM starts the multiplexer on an L2CAP channel.
func (c *btClassic) attachRFCOMM(l *btPhoneLink, ch *l2Chan, initiator bool) {
	l.rfcChan = ch
	l.rfc = newRFCSession(func(frame []byte) error { return ch.Send(frame) }, initiator)
	l.rfc.accept = func(channel uint8) *rfcDLC {
		if channel != hfRFCOMMChannel || l.dlc != nil {
			return nil
		}
		return c.hfpDLC(l)
	}
	ch.onData = func(_ *l2Chan, sdu []byte) {
		if err := l.rfc.Receive(sdu); err != nil {
			c.logf("info", "RFCOMM: %v", err)
		}
	}
	ch.onClose = func(*l2Chan, error) {
		if l.hfp != nil && c.calls != nil {
			c.calls.hfpConnected(false)
		}
		l.rfc, l.rfcChan, l.dlc, l.hfp = nil, nil, nil, nil
	}
	if initiator {
		if err := l.rfc.Start(); err != nil {
			c.logf("warn", "RFCOMM start: %v", err)
		}
	}
}

// hfpDLC is the Hands-Free AT channel and its client.
func (c *btClassic) hfpDLC(l *btPhoneLink) *rfcDLC {
	d := &rfcDLC{}
	l.dlc = d
	d.onOpen = func() {
		l.hfp = newHFPClient(func(s string) error { return l.rfc.Write(d, []byte(s)) }, c.hfpEvents())
		l.hfp.Start()
	}
	d.onData = func(b []byte) {
		if l.hfp != nil {
			l.hfp.Receive(b)
		}
	}
	d.onClose = func() {
		if l.hfp != nil && c.calls != nil {
			c.calls.hfpConnected(false)
		}
		l.dlc, l.hfp = nil, nil
	}
	return d
}

func (c *btClassic) hfpEvents() hfpEvents {
	if c.calls == nil {
		return hfpEvents{}
	}
	m := c.calls
	return hfpEvents{
		connected: func(on bool) { m.hfpConnected(on); c.changed() },
		call:      func(st hfpCallState, number, name string) { m.callState(st, number, name) },
		volume:    func(level int) { m.setVolume(level) },
	}
}

func (c *btClassic) dial(ctx context.Context) {
	a, ok := c.bond.addr()
	if !ok {
		return
	}
	p := append([]byte(nil), a[:]...)
	p = binary.LittleEndian.AppendUint16(p, 0xCC18) // DM1/DH1/DM3/DH3/DM5/DH5
	p = append(p, 0x01, 0x00)                       // R1, reserved
	p = binary.LittleEndian.AppendUint16(p, 0)      // clock offset unknown
	p = append(p, 0x01)                             // role switch allowed
	c.dialing = true
	if _, err := c.cmd(ctx, hciOpCreateConn, p); err != nil {
		c.dialing = false
		c.redial(false)
	}
}

// redial schedules the next attempt to reach the phone: soon after a link
// drops, then backing off to every ten minutes.
func (c *btClassic) redial(justLost bool) {
	switch {
	case justLost:
		c.dialBackoff = 5 * time.Second
	case c.dialBackoff == 0:
		c.dialBackoff = 30 * time.Second
	default:
		c.dialBackoff = min(c.dialBackoff*2, 10*time.Minute)
	}
	c.nextDial = c.now().Add(c.dialBackoff)
}

// ---- the bond on disk -----------------------------------------------------

func (c *btClassic) loadBond() *btBond {
	if c.dir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(c.dir, btBondFile))
	if err != nil {
		return nil
	}
	plain, _, err := openSecret(c.dir, btBondFile, raw)
	if err != nil {
		c.logf("warn", "the phone's key cannot be read: %v", err)
		return nil
	}
	var b btBond
	if json.Unmarshal(plain, &b) != nil {
		return nil
	}
	if _, ok := b.addr(); !ok {
		return nil
	}
	return &b
}

func (c *btClassic) saveBond(b *btBond) error {
	if c.dir == "" {
		return nil
	}
	plain, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(c.dir, filepath.Dir(btBondFile)), 0o700); err != nil {
		return err
	}
	return writeSecretFile(c.dir, btBondFile, plain)
}
