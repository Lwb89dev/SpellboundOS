//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Bluetooth Core Spec HCI H4 packet indicators, opcodes, and ATT opcodes.
const (
	h4Command = 0x01
	h4ACLData = 0x02
	h4SCOData = 0x03
	h4Event   = 0x04

	hciEvtDisconnComplete     = 0x05
	hciEvtCmdComplete         = 0x0E
	hciEvtCmdStatus           = 0x0F
	hciEvtNumCompPkts         = 0x13
	hciEvtLEMeta              = 0x3E
	hciLESubConnComplete      = 0x01
	hciLESubConnUpdate        = 0x03
	hciLESubRemoteConnParamRq = 0x06
	hciLESubEnhConnComp       = 0x0A
	hciLESubEnhConnCompV2     = 0x1D

	hciOpReset                     = 0x0C03
	hciOpSetEventMask              = 0x0C01
	hciOpWriteLEHostSupport        = 0x0C6D
	hciOpReadLocalVer              = 0x1001
	hciOpReadBDAddr                = 0x1009
	hciOpLESetEventMask            = 0x2001
	hciOpLEReadBufferSize          = 0x2002
	hciOpLESetRandAddr             = 0x2005
	hciOpLESetAdvParams            = 0x2006
	hciOpLESetAdvData              = 0x2008
	hciOpLESetScanResp             = 0x2009
	hciOpLESetAdvEnable            = 0x200A
	hciOpLERemoteConnParamReqReply = 0x2020
	hciOpDisconnect                = 0x0406

	l2capCIDATT = 0x0004

	attErrorRsp           = 0x01
	attExchangeMTUReq     = 0x02
	attExchangeMTURsp     = 0x03
	attFindInfoReq        = 0x04
	attFindInfoRsp        = 0x05
	attReadByTypeReq      = 0x08
	attReadByTypeRsp      = 0x09
	attReadReq            = 0x0A
	attReadRsp            = 0x0B
	attReadByGroupTypeReq = 0x10
	attReadByGroupTypeRsp = 0x11
	attWriteReq           = 0x12
	attWriteRsp           = 0x13
	attHandleValueNotify  = 0x1B
	attWriteCmd           = 0x52

	attErrInvalidHandle   = 0x01
	attErrAttrNotFound    = 0x0A
	attErrReqNotSupported = 0x06

	gattHandleGAPStart     = 0x0001
	gattHandleGAPNameDecl  = 0x0002
	gattHandleGAPNameVal   = 0x0003
	gattHandleGAPEnd       = 0x0003
	gattHandleServiceStart = 0x0010
	gattHandleWriteDecl    = 0x0011
	gattHandleWriteVal     = 0x0012
	gattHandleNotifyDecl   = 0x0013
	gattHandleNotifyVal    = 0x0014
	gattHandleNotifyCCCD   = 0x0015
	gattHandleServiceEnd   = 0x0015

	bleServerMaxMTU = 247

	// An L2CAP PDU for ATT is never larger than the negotiated MTU plus its
	// header; anything bigger is a peer trying to make the watch buffer it.
	maxL2CAPPDU = bleServerMaxMTU + 4

	// A peer that connects but never completes the pairing handshake holds the
	// only link slot, so the phone could not connect. It is dropped after this.
	bleAuthTimeout     = 30 * time.Second
	bleAuthCheckPeriod = 5 * time.Second
	// Failed secure-link packets tolerated from a peer that is not yet
	// authenticated before the connection is dropped.
	bleMaxAuthFailures = 5

	hciReasonRemoteUserTerminated = 0x13
)

// Little-endian 128-bit UUID bytes matching BleWatchClient.java:
// Service: 8d53a401-52c0-4b71-9e2f-aee7cfde4800
// Write:   8d53a402-52c0-4b71-9e2f-aee7cfde4800
// Notify:  8d53a403-52c0-4b71-9e2f-aee7cfde4800
var (
	uuidServiceLE = [16]byte{0x00, 0x48, 0xde, 0xcf, 0xe7, 0xae, 0x2f, 0x9e, 0x71, 0x4b, 0xc0, 0x52, 0x01, 0xa4, 0x53, 0x8d}
	uuidWriteLE   = [16]byte{0x00, 0x48, 0xde, 0xcf, 0xe7, 0xae, 0x2f, 0x9e, 0x71, 0x4b, 0xc0, 0x52, 0x02, 0xa4, 0x53, 0x8d}
	uuidNotifyLE  = [16]byte{0x00, 0x48, 0xde, 0xcf, 0xe7, 0xae, 0x2f, 0x9e, 0x71, 0x4b, 0xc0, 0x52, 0x03, 0xa4, 0x53, 0x8d}
)

// HCIGATTServer implements a zero-dependency BLE GATT peripheral directly over
// an HCI H4 stream (Broadcom UART or Linux HCI_CHANNEL_USER), bridging directly
// into SpellboundOS's Protocol v1/v2 X25519 watchLink and osWatchBridge.
type HCIGATTServer struct {
	transport io.ReadWriteCloser
	pskMu     sync.RWMutex // the key changes when a phone is paired
	psk       []byte
	hub       *pairingHub
	device    watchDevice
	localName string
	logs      *RingLog

	writeMu       sync.Mutex
	aclMu         sync.Mutex
	notifyMu      sync.Mutex
	stateMu       sync.Mutex
	connHandle    uint16
	connected     bool
	attMTU        int
	maxACLPayload int
	notifying     bool
	fipsOnly      bool
	link          watchLink
	pending       []byte
	l2capBuf      []byte
	l2capWant     int
	l2capCID      uint16
	l2capSkip     bool // discarding the rest of an oversized or malformed PDU
	unauthSince   time.Time
	authFailures  int
	runCtx        context.Context
	// sessionUp mirrors connected && link.authenticated without stateMu: the
	// UI asks for it while a companion frame it is handling still holds stateMu.
	sessionUp atomic.Bool

	cmdMu     sync.Mutex
	cmdWaitCh chan hciCmdResp

	// classic is the BR/EDR host for phone calls, nil while it is off.
	classic atomic.Pointer[btClassic]
}

// The classic host's view of the transport (btHCI).
type hciClassicPort struct{ s *HCIGATTServer }

func (p hciClassicPort) Command(ctx context.Context, op uint16, params []byte) ([]byte, error) {
	return p.s.sendCommand(ctx, op, params)
}

func (p hciClassicPort) WriteACL(handle uint16, pb uint8, data []byte) error {
	pkt := make([]byte, 5+len(data))
	pkt[0] = h4ACLData
	binary.LittleEndian.PutUint16(pkt[1:3], handle&0x0FFF|uint16(pb&3)<<12)
	binary.LittleEndian.PutUint16(pkt[3:5], uint16(len(data)))
	copy(pkt[5:], data)
	return p.s.writeRaw(pkt)
}

func (p hciClassicPort) WriteSCO(handle uint16, data []byte) error {
	if len(data) > 255 {
		data = data[:255]
	}
	pkt := make([]byte, 4+len(data))
	pkt[0] = h4SCOData
	binary.LittleEndian.PutUint16(pkt[1:3], handle&0x0FFF)
	pkt[3] = byte(len(data))
	copy(pkt[4:], data)
	return p.s.writeRaw(pkt)
}

// StartClassic runs the BR/EDR host on this controller until ctx ends.
func (s *HCIGATTServer) StartClassic(ctx context.Context, dir, name string, calls *callManager, ui btUI) *btClassic {
	c := newBTClassic(hciClassicPort{s}, dir, name, s.logs, calls)
	c.ui = ui
	calls.classic.Store(c)
	s.classic.Store(c)
	go func() {
		c.Run(ctx)
		s.classic.CompareAndSwap(c, nil)
	}()
	return c
}

type hciCmdResp struct {
	opcode uint16
	status byte
	params []byte
}

func newHCIGATTServer(transport io.ReadWriteCloser, psk []byte, device watchDevice, localName string, logs *RingLog) *HCIGATTServer {
	if localName == "" {
		localName = "SB Watch"
	}
	return &HCIGATTServer{
		transport:     transport,
		psk:           append([]byte(nil), psk...),
		device:        device,
		localName:     localName,
		logs:          logs,
		attMTU:        23,
		maxACLPayload: 248,
		cmdWaitCh:     make(chan hciCmdResp, 4),
	}
}

func (s *HCIGATTServer) logf(level, format string, args ...any) {
	if s.logs != nil {
		s.logs.Log(level, "ble-hci", format, args...)
	}
}

func (s *HCIGATTServer) writeRaw(pkt []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.transport.Write(pkt)
	return err
}

func (s *HCIGATTServer) sendCommand(ctx context.Context, opcode uint16, params []byte) ([]byte, error) {
	if len(params) > 255 {
		return nil, errors.New("hci command params too long")
	}
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()

	// Drain any stale responses.
	for {
		select {
		case <-s.cmdWaitCh:
		default:
			goto drained
		}
	}
drained:
	pkt := make([]byte, 4+len(params))
	pkt[0] = h4Command
	binary.LittleEndian.PutUint16(pkt[1:3], opcode)
	pkt[3] = byte(len(params))
	copy(pkt[4:], params)
	if err := s.writeRaw(pkt); err != nil {
		return nil, err
	}

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, fmt.Errorf("hci command 0x%04x timed out", opcode)
		case resp := <-s.cmdWaitCh:
			if resp.opcode != opcode {
				continue
			}
			if resp.status != 0 {
				return resp.params, fmt.Errorf("hci command 0x%04x failed: status=0x%02x", opcode, resp.status)
			}
			return resp.params, nil
		}
	}
}

func buildLEAdvData() []byte {
	// AD 1: Flags (LE General Discoverable + BR/EDR Not Supported) = 0x06
	// AD 2: Complete List of 128-bit Service UUIDs (0x07) = SpellboundFit Service UUID
	var adv [32]byte
	adv[0] = 2 + 1 + 17 + 1 // total significant length = 21
	adv[1] = 0x02           // len
	adv[2] = 0x01           // Flags
	adv[3] = 0x06
	adv[4] = 17   // len (1 type + 16 UUID)
	adv[5] = 0x07 // Complete 128-bit Service UUIDs
	copy(adv[6:22], uuidServiceLE[:])
	return adv[:]
}

func buildLEScanRespData(name string) []byte {
	if len(name) > 29 {
		name = name[:29]
	}
	var resp [32]byte
	resp[0] = byte(len(name) + 2)
	resp[1] = byte(len(name) + 1)
	resp[2] = 0x09 // Complete Local Name
	copy(resp[3:], name)
	return resp[:]
}

func (s *HCIGATTServer) startAdvertising(ctx context.Context) error {
	// Set Event Mask (enable Disconnection Complete + LE Meta Event bit 61).
	// Without Mode Change (bit 19): the hands-free link going in and out of
	// sniff mode is nothing we act on, and each event could wake the watch.
	mask := []byte{0xFF, 0xFF, 0xF7, 0xFF, 0xFF, 0xFF, 0xFF, 0x3F}
	if _, err := s.sendCommand(ctx, hciOpSetEventMask, mask); err != nil {
		s.logf("warn", "HCI_Set_Event_Mask: %v", err)
	}
	// Enable LE Supported (Host) bit on dual-mode controllers (best-effort).
	_, _ = s.sendCommand(ctx, hciOpWriteLEHostSupport, []byte{0x01, 0x00})
	// LE Set Event Mask (enable Connection Complete + Enhanced Connection Complete).
	leMask := []byte{0xFF, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	if _, err := s.sendCommand(ctx, hciOpLESetEventMask, leMask); err != nil {
		s.logf("warn", "HCI_LE_Set_Event_Mask: %v", err)
	}
	// Query LE ACL buffer size so sendATTPDU never overflows the controller's ACL FIFO.
	if bufParams, err := s.sendCommand(ctx, hciOpLEReadBufferSize, nil); err == nil && len(bufParams) >= 3 {
		aclLen := int(binary.LittleEndian.Uint16(bufParams[0:2]))
		aclPkts := int(bufParams[2])
		if aclLen >= 27 {
			s.stateMu.Lock()
			s.maxACLPayload = min(248, aclLen)
			s.stateMu.Unlock()
		}
		s.logf("info", "BLE controller LE ACL buffer: pktLen=%d numPkts=%d", aclLen, aclPkts)
	}

	// Disable advertising first (ignore error if already disabled).
	_, _ = s.sendCommand(ctx, hciOpLESetAdvEnable, []byte{0x00})

	// LE Set Advertising Parameters: 100ms..150ms ADV_IND public addr all channels
	var advParams [15]byte
	binary.LittleEndian.PutUint16(advParams[0:2], 0x00A0) // min 100ms
	binary.LittleEndian.PutUint16(advParams[2:4], 0x00F0) // max 150ms
	advParams[4] = 0x00                                   // ADV_IND (connectable undirected)
	advParams[5] = 0x00                                   // Own_Address_Type: Public
	advParams[6] = 0x00                                   // Peer_Address_Type
	advParams[13] = 0x07                                  // All 3 advertising channels (37,38,39)
	advParams[14] = 0x00                                  // Allow scan/connect from any
	if _, err := s.sendCommand(ctx, hciOpLESetAdvParams, advParams[:]); err != nil {
		return err
	}
	if _, err := s.sendCommand(ctx, hciOpLESetAdvData, buildLEAdvData()); err != nil {
		return err
	}
	if _, err := s.sendCommand(ctx, hciOpLESetScanResp, buildLEScanRespData(s.localName)); err != nil {
		return err
	}
	if _, err := s.sendCommand(ctx, hciOpLESetAdvEnable, []byte{0x01}); err != nil {
		return err
	}
	s.logf("info", "BLE advertising active (name=%q service=%s)", s.localName, serviceUUID)
	return nil
}

// guarded runs one step of the HCI loop so that a bug a malformed packet can
// reach costs that packet, not the watch its operating system. Handlers that
// hold stateMu around broad code protect that call themselves (safeReply).
func (s *HCIGATTServer) guarded(what string, step func()) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("err", "BLE %s handler panicked: %v", what, panicError(r))
		}
	}()
	step()
}

// safeReply runs the secure-link dispatcher, which reaches the whole watch
// bridge, turning a panic into an ordinary rejected packet. The caller holds
// stateMu, so the panic must not unwind past it.
func (s *HCIGATTServer) safeReply(packet []byte) (reply []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			reply, err = nil, panicError(r)
		}
	}()
	return s.link.reply(s.currentPSK(), packet, s.device)
}

func (s *HCIGATTServer) currentPSK() []byte {
	s.pskMu.RLock()
	defer s.pskMu.RUnlock()
	return append([]byte(nil), s.psk...)
}

// setPSK replaces the pairing key a new handshake is checked against. It only
// takes the key lock, so it may be called from inside a request.
func (s *HCIGATTServer) setPSK(psk []byte) {
	s.pskMu.Lock()
	defer s.pskMu.Unlock()
	clear(s.psk)
	s.psk = append([]byte(nil), psk...)
}

// attachPairing lets the owner pair a phone: the hub's packets are answered
// on the link, its key is kept as the pairing key, and its own messages go out
// as notifications.
func (s *HCIGATTServer) attachPairing(hub *pairingHub, keep func(psk []byte) error) {
	s.hub = hub
	s.link.hub = hub
	hub.commit = func(psk []byte) error {
		if keep != nil {
			if err := keep(psk); err != nil {
				return err
			}
		}
		s.setPSK(psk)
		s.logf("notice", "a phone was paired: the pairing key was replaced")
		return nil
	}
	// A tap on the watch must not wait for the radio, so the message goes out on its own goroutine.
	hub.push = func(msg []byte) error {
		go func() {
			if err := s.notifyPlain(msg); err != nil {
				s.logf("warn", "pairing message not delivered: %v", err)
			}
		}()
		return nil
	}
}

// notifyPlain sends one unencrypted pairing packet to the connected phone.
func (s *HCIGATTServer) notifyPlain(packet []byte) error {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.stateMu.Lock()
	if !s.connected || !s.notifying {
		s.stateMu.Unlock()
		return errors.New("no phone is listening")
	}
	handle, chunkSize := s.connHandle, max(20, s.attMTU-3)
	s.stateMu.Unlock()
	return s.notifyRecord(handle, chunkSize, packet)
}

// resetLinkLocked forgets the secure link of the current connection; the peer
// must pair again. The pairing deadline restarts only when the link had been
// authenticated: a peer that is still unauthenticated cannot postpone it by
// provoking resets. The caller holds stateMu.
func (s *HCIGATTServer) resetLinkLocked(now time.Time) {
	wasAuthenticated := s.link.authenticated
	s.link = watchLink{fipsOnly: s.fipsOnly, hub: s.hub}
	s.sessionUp.Store(false)
	s.pending = nil
	if wasAuthenticated || s.unauthSince.IsZero() {
		s.unauthSince = now
	}
}

// noteAuthFailureLocked counts a rejected packet from a peer that is not yet
// authenticated and reports whether it has used up its attempts. The caller
// holds stateMu.
func (s *HCIGATTServer) noteAuthFailureLocked() bool {
	s.authFailures++
	if s.authFailures < bleMaxAuthFailures {
		return false
	}
	s.authFailures = 0
	return true
}

// Authenticated reports whether a phone is connected and has completed the
// encrypted handshake. The companion only sends when it has something to say,
// so this, not recent traffic, is what "phone connected" means. It takes no
// lock: frames from the phone reach the UI while stateMu is held, and the UI
// asks this while drawing.
func (s *HCIGATTServer) Authenticated() bool {
	return s.sessionUp.Load()
}

// staleUnauthenticated reports the handle of a connected peer that has stayed
// unauthenticated for longer than bleAuthTimeout.
func (s *HCIGATTServer) staleUnauthenticated(now time.Time) (uint16, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if !s.connected || s.link.authenticated || s.unauthSince.IsZero() {
		return 0, false
	}
	if now.Sub(s.unauthSince) < bleAuthTimeout {
		return 0, false
	}
	if s.hub != nil && s.hub.Active() {
		return 0, false // the owner is pairing: the hub has its own deadline
	}
	return s.connHandle, true
}

// watchUnauthenticated drops a peer that holds the link without ever
// completing the pairing handshake, so it cannot keep the real phone out.
func (s *HCIGATTServer) watchUnauthenticated(ctx context.Context) {
	ticker := time.NewTicker(bleAuthCheckPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if handle, stale := s.staleUnauthenticated(now); stale {
				s.logf("warn", "BLE peer 0x%04x did not authenticate within %s; disconnecting", handle, bleAuthTimeout)
				s.dropConnection(ctx, handle)
			}
		}
	}
}

// dropConnection asks the controller to terminate a connection.
func (s *HCIGATTServer) dropConnection(ctx context.Context, handle uint16) {
	params := binary.LittleEndian.AppendUint16(nil, handle)
	params = append(params, hciReasonRemoteUserTerminated)
	cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := s.sendCommand(cmdCtx, hciOpDisconnect, params); err != nil {
		s.logf("warn", "BLE disconnect of 0x%04x failed: %v", handle, err)
	}
}

// Run starts the H4 reader loop, configures BLE advertising, and serves GATT requests until ctx closes.
func (s *HCIGATTServer) Run(ctx context.Context) error {
	s.stateMu.Lock()
	s.runCtx = ctx
	s.stateMu.Unlock()
	readErr := make(chan error, 1)
	go func() {
		readErr <- s.readLoop(ctx)
	}()

	if err := s.startAdvertising(ctx); err != nil {
		return err
	}
	go s.watchUnauthenticated(ctx)

	select {
	case <-ctx.Done():
		return nil
	case err := <-readErr:
		return err
	}
}

func (s *HCIGATTServer) readLoop(ctx context.Context) error {
	r := bufio.NewReaderSize(s.transport, 4096)
	for {
		if ctx.Err() != nil {
			return nil
		}
		pktType, err := r.ReadByte()
		if err != nil {
			return err
		}
		switch pktType {
		case h4Event:
			var hdr [2]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return err
			}
			evCode, plen := hdr[0], int(hdr[1])
			payload := make([]byte, plen)
			if _, err := io.ReadFull(r, payload); err != nil {
				return err
			}
			s.guarded("hci event", func() { s.handleHCIEvent(ctx, evCode, payload) })
		case h4ACLData:
			var hdr [4]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return err
			}
			handleFlags := binary.LittleEndian.Uint16(hdr[0:2])
			dlen := int(binary.LittleEndian.Uint16(hdr[2:4]))
			payload := make([]byte, dlen)
			if _, err := io.ReadFull(r, payload); err != nil {
				return err
			}
			s.guarded("acl data", func() { s.handleACLData(handleFlags, payload) })
		case h4SCOData:
			var hdr [3]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return err
			}
			payload := make([]byte, int(hdr[2]))
			if _, err := io.ReadFull(r, payload); err != nil {
				return err
			}
			if c := s.classic.Load(); c != nil {
				s.guarded("sco data", func() { c.HandleSCO(binary.LittleEndian.Uint16(hdr[0:2]), payload) })
			}
		default:
			// Ignore ISO or noise bytes.
		}
	}
}

func (s *HCIGATTServer) handleHCIEvent(ctx context.Context, evCode byte, payload []byte) {
	btFrames.evt.Add(1)
	if evCode != hciEvtCmdComplete && evCode != hciEvtCmdStatus {
		if c := s.classic.Load(); c != nil && c.HandleEvent(evCode, payload) {
			return
		}
	}
	switch evCode {
	case hciEvtCmdComplete:
		if len(payload) < 4 {
			return
		}
		opcode := binary.LittleEndian.Uint16(payload[1:3])
		status := payload[3]
		var params []byte
		if len(payload) > 4 {
			params = append([]byte(nil), payload[4:]...)
		}
		select {
		case s.cmdWaitCh <- hciCmdResp{opcode: opcode, status: status, params: params}:
		default:
		}
	case hciEvtCmdStatus:
		if len(payload) < 4 {
			return
		}
		status := payload[0]
		opcode := binary.LittleEndian.Uint16(payload[2:4])
		select {
		case s.cmdWaitCh <- hciCmdResp{opcode: opcode, status: status}:
		default:
		}
	case hciEvtLEMeta:
		if len(payload) < 4 {
			return
		}
		sub := payload[0]
		if btFrames.noteLEParams(payload) {
			s.logf("info", "BLE link: interval %.2f ms, latency %d", float64(btFrames.interval.Load())*1.25, btFrames.latency.Load())
		}
		if (sub == hciLESubConnComplete || sub == hciLESubEnhConnComp || sub == hciLESubEnhConnCompV2) && payload[1] == 0x00 {
			handle := binary.LittleEndian.Uint16(payload[2:4]) & 0x0FFF
			s.stateMu.Lock()
			if s.connected && s.connHandle != handle {
				// A second central must not displace the session already in
				// use: it would reset the link state of the phone that is
				// paired, and it could be an attacker. An incumbent that never
				// authenticates is dropped by watchUnauthenticated.
				current := s.connHandle
				s.stateMu.Unlock()
				s.logf("warn", "BLE second connection 0x%04x refused while 0x%04x is connected", handle, current)
				go s.dropConnection(ctx, handle)
				return
			}
			s.connHandle = handle
			s.connected = true
			s.attMTU = 23
			s.notifying = false
			s.resetLinkLocked(time.Now())
			s.unauthSince = time.Now()
			s.authFailures = 0
			s.l2capBuf = nil
			s.l2capWant = 0
			s.l2capSkip = false
			s.stateMu.Unlock()
			s.logf("info", "BLE peer connected (sub=0x%02x handle=0x%04x)", sub, handle)
		} else if sub == hciLESubRemoteConnParamRq && len(payload) >= 11 {
			// Accept peer's LL Connection Parameter Request immediately; ignoring it triggers
			// HCI_ERR_LMP_RESPONSE_TIMEOUT (0x22) after 40s on Android BLE centrals.
			var reply [14]byte
			copy(reply[0:10], payload[1:11]) // handle, interval_min, interval_max, latency, timeout
			go func(params [14]byte) {
				reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				if _, err := s.sendCommand(reqCtx, hciOpLERemoteConnParamReqReply, params[:]); err != nil {
					s.logf("warn", "LE Remote Conn Param Reply failed: %v", err)
				}
			}(reply)
		} else {
			s.logf("info", "HCI LE Meta event sub=0x%02x status=0x%02x len=%d", sub, payload[1], len(payload))
		}
	case hciEvtNumCompPkts:
		// Routine controller TX buffer credit return.
	case hciEvtDisconnComplete:
		if len(payload) < 4 {
			return
		}
		handle := binary.LittleEndian.Uint16(payload[1:3]) & 0x0FFF
		reason := payload[3]
		s.stateMu.Lock()
		if s.connected && s.connHandle == handle {
			s.connected = false
			s.notifying = false
			btFrames.interval.Store(0)
			btFrames.latency.Store(0)
			if s.hub != nil {
				go s.hub.LinkClosed()
			}
			s.resetLinkLocked(time.Time{})
			s.unauthSince = time.Time{}
			s.authFailures = 0
			s.l2capBuf = nil
			s.l2capWant = 0
			s.l2capSkip = false
		}
		s.stateMu.Unlock()
		s.logf("info", "BLE peer disconnected (handle=0x%04x reason=0x%02x); restarting advertising", handle, reason)
		go func() {
			advCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = s.startAdvertising(advCtx)
		}()
	default:
		s.logf("info", "HCI event 0x%02x len=%d", evCode, len(payload))
	}
}

func (s *HCIGATTServer) handleACLData(handleFlags uint16, data []byte) {
	handle := handleFlags & 0x0FFF
	pbFlag := (handleFlags >> 12) & 0x03

	s.stateMu.Lock()
	if !s.connected || handle != s.connHandle {
		s.stateMu.Unlock()
		btFrames.acl.Add(1)
		if c := s.classic.Load(); c != nil {
			c.HandleACL(handleFlags, data)
		}
		return
	}
	btFrames.le.Add(1)
	if pbFlag == 0x00 || pbFlag == 0x02 { // Start of L2CAP PDU
		if len(data) < 4 {
			s.stateMu.Unlock()
			return
		}
		want := int(binary.LittleEndian.Uint16(data[0:2]))
		s.l2capCID = binary.LittleEndian.Uint16(data[2:4])
		s.l2capBuf = s.l2capBuf[:0]
		s.l2capSkip = false
		if want > maxL2CAPPDU || len(data)-4 > want {
			// Oversized, or more data than the header announces: refuse it
			// instead of buffering whatever the peer sends.
			s.l2capWant = 0
			s.l2capBuf = nil
			s.l2capSkip = want > maxL2CAPPDU
			s.stateMu.Unlock()
			return
		}
		s.l2capWant = want
		s.l2capBuf = append(s.l2capBuf, data[4:]...)
	} else if pbFlag == 0x01 { // Continuation fragment
		// Without a PDU in progress, or past its announced length, a
		// continuation is junk and must not grow the buffer.
		if s.l2capWant == 0 || s.l2capSkip || len(s.l2capBuf)+len(data) > s.l2capWant {
			s.l2capWant = 0
			s.l2capBuf = nil
			s.stateMu.Unlock()
			return
		}
		s.l2capBuf = append(s.l2capBuf, data...)
	}
	if s.l2capWant == 0 || len(s.l2capBuf) < s.l2capWant {
		s.stateMu.Unlock()
		return
	}
	cid := s.l2capCID
	pdu := append([]byte(nil), s.l2capBuf[:s.l2capWant]...)
	s.l2capBuf = nil
	s.l2capWant = 0
	s.stateMu.Unlock()

	if cid == l2capCIDATT && len(pdu) > 0 {
		s.handleATTPDU(handle, pdu)
	} else if len(pdu) > 0 {
		s.logf("info", "BLE non-ATT L2CAP cid=0x%04x len=%d op=0x%02x", cid, len(pdu), pdu[0])
	}
}

func (s *HCIGATTServer) sendATTPDU(handle uint16, attPDU []byte) error {
	s.aclMu.Lock()
	defer s.aclMu.Unlock()
	l2cap := make([]byte, 4+len(attPDU))
	binary.LittleEndian.PutUint16(l2cap[0:2], uint16(len(attPDU)))
	binary.LittleEndian.PutUint16(l2cap[2:4], l2capCIDATT)
	copy(l2cap[4:], attPDU)

	s.stateMu.Lock()
	maxACLPayload := s.maxACLPayload
	s.stateMu.Unlock()
	if maxACLPayload < 27 {
		maxACLPayload = 27
	}
	for off := 0; off < len(l2cap); off += maxACLPayload {
		end := min(off+maxACLPayload, len(l2cap))
		chunk := l2cap[off:end]
		pb := uint16(0x0000) // Start non-flushable (controller LE)
		if off > 0 {
			pb = 0x1000 // Continuation fragment (PB=01)
		}
		pkt := make([]byte, 5+len(chunk))
		pkt[0] = h4ACLData
		binary.LittleEndian.PutUint16(pkt[1:3], (handle&0x0FFF)|pb)
		binary.LittleEndian.PutUint16(pkt[3:5], uint16(len(chunk)))
		copy(pkt[5:], chunk)
		if err := s.writeRaw(pkt); err != nil {
			return err
		}
	}
	return nil
}

func (s *HCIGATTServer) sendATTError(handle uint16, reqOp byte, attrHandle uint16, errCode byte) {
	rsp := []byte{attErrorRsp, reqOp, byte(attrHandle), byte(attrHandle >> 8), errCode}
	_ = s.sendATTPDU(handle, rsp)
}

func (s *HCIGATTServer) handleATTPDU(handle uint16, pdu []byte) {
	op := pdu[0]
	switch op {
	case attExchangeMTUReq:
		if len(pdu) < 3 {
			return
		}
		clientMTU := int(binary.LittleEndian.Uint16(pdu[1:3]))
		eff := max(23, min(clientMTU, bleServerMaxMTU))
		s.stateMu.Lock()
		s.attMTU = eff
		s.stateMu.Unlock()
		s.logf("info", "ATT MTU exchanged: client=%d server=%d eff=%d", clientMTU, bleServerMaxMTU, eff)
		rsp := []byte{attExchangeMTURsp, byte(bleServerMaxMTU), byte(bleServerMaxMTU >> 8)}
		_ = s.sendATTPDU(handle, rsp)

	case attReadByGroupTypeReq:
		// Primary Service Discovery (UUID 0x2800)
		if len(pdu) < 7 {
			return
		}
		startH := binary.LittleEndian.Uint16(pdu[1:3])
		endH := binary.LittleEndian.Uint16(pdu[3:5])
		groupUUID := binary.LittleEndian.Uint16(pdu[5:7])
		if groupUUID == 0x2800 {
			if startH <= gattHandleGAPStart && endH >= gattHandleGAPStart {
				rsp := make([]byte, 2+6)
				rsp[0] = attReadByGroupTypeRsp
				rsp[1] = 6 // 2 start + 2 end + 2 UUID (0x1800 GAP)
				binary.LittleEndian.PutUint16(rsp[2:4], gattHandleGAPStart)
				binary.LittleEndian.PutUint16(rsp[4:6], gattHandleGAPEnd)
				binary.LittleEndian.PutUint16(rsp[6:8], 0x1800)
				_ = s.sendATTPDU(handle, rsp)
				return
			}
			if startH <= gattHandleServiceStart && endH >= gattHandleServiceStart {
				rsp := make([]byte, 2+20)
				rsp[0] = attReadByGroupTypeRsp
				rsp[1] = 20 // 2 start + 2 end + 16 UUID
				binary.LittleEndian.PutUint16(rsp[2:4], gattHandleServiceStart)
				binary.LittleEndian.PutUint16(rsp[4:6], gattHandleServiceEnd)
				copy(rsp[6:22], uuidServiceLE[:])
				_ = s.sendATTPDU(handle, rsp)
				return
			}
		}
		s.sendATTError(handle, op, startH, attErrAttrNotFound)

	case attReadByTypeReq:
		// Characteristic Discovery (UUID 0x2803) and GAP Device Name (UUID 0x2A00)
		if len(pdu) < 7 {
			return
		}
		startH := binary.LittleEndian.Uint16(pdu[1:3])
		endH := binary.LittleEndian.Uint16(pdu[3:5])
		if len(pdu) != 7 {
			s.sendATTError(handle, op, startH, attErrAttrNotFound)
			return
		}
		typeUUID := binary.LittleEndian.Uint16(pdu[5:7])
		if typeUUID == 0x2A00 && startH <= gattHandleGAPNameVal && endH >= gattHandleGAPNameVal {
			name := []byte(s.localName)
			rsp := make([]byte, 2+2+len(name))
			rsp[0] = attReadByTypeRsp
			rsp[1] = byte(2 + len(name))
			binary.LittleEndian.PutUint16(rsp[2:4], gattHandleGAPNameVal)
			copy(rsp[4:], name)
			_ = s.sendATTPDU(handle, rsp)
			return
		}
		if typeUUID == 0x2803 {
			if startH <= gattHandleGAPNameDecl && endH >= gattHandleGAPNameDecl {
				rsp := make([]byte, 2+7)
				rsp[0] = attReadByTypeRsp
				rsp[1] = 7 // 2 decl + 1 props + 2 val + 2 UUID (0x2A00)
				binary.LittleEndian.PutUint16(rsp[2:4], gattHandleGAPNameDecl)
				rsp[4] = 0x02 // Read
				binary.LittleEndian.PutUint16(rsp[5:7], gattHandleGAPNameVal)
				binary.LittleEndian.PutUint16(rsp[7:9], 0x2A00)
				_ = s.sendATTPDU(handle, rsp)
				return
			}
			// Return one 21-byte entry at a time (2 decl handle + 1 props + 2 val handle + 16 UUID).
			if startH <= gattHandleWriteDecl && endH >= gattHandleWriteDecl {
				rsp := make([]byte, 2+21)
				rsp[0] = attReadByTypeRsp
				rsp[1] = 21
				binary.LittleEndian.PutUint16(rsp[2:4], gattHandleWriteDecl)
				rsp[4] = 0x08 | 0x04 // Write + Write Without Response
				binary.LittleEndian.PutUint16(rsp[5:7], gattHandleWriteVal)
				copy(rsp[7:23], uuidWriteLE[:])
				_ = s.sendATTPDU(handle, rsp)
				return
			}
			if startH <= gattHandleNotifyDecl && endH >= gattHandleNotifyDecl {
				rsp := make([]byte, 2+21)
				rsp[0] = attReadByTypeRsp
				rsp[1] = 21
				binary.LittleEndian.PutUint16(rsp[2:4], gattHandleNotifyDecl)
				rsp[4] = 0x10 // Notify
				binary.LittleEndian.PutUint16(rsp[5:7], gattHandleNotifyVal)
				copy(rsp[7:23], uuidNotifyLE[:])
				_ = s.sendATTPDU(handle, rsp)
				return
			}
		}
		s.sendATTError(handle, op, startH, attErrAttrNotFound)

	case attFindInfoReq:
		// Descriptor Discovery -> expose CCCD (0x2902) at gattHandleNotifyCCCD.
		if len(pdu) < 5 {
			return
		}
		startH := binary.LittleEndian.Uint16(pdu[1:3])
		endH := binary.LittleEndian.Uint16(pdu[3:5])
		if startH <= gattHandleNotifyCCCD && endH >= gattHandleNotifyCCCD {
			rsp := []byte{
				attFindInfoRsp, 0x01, // Format 1: 16-bit UUID
				byte(gattHandleNotifyCCCD), byte(gattHandleNotifyCCCD >> 8),
				0x02, 0x29, // UUID 0x2902 (CCCD)
			}
			_ = s.sendATTPDU(handle, rsp)
			return
		}
		s.sendATTError(handle, op, startH, attErrAttrNotFound)

	case attReadReq:
		if len(pdu) < 3 {
			return
		}
		attrH := binary.LittleEndian.Uint16(pdu[1:3])
		if attrH == gattHandleGAPNameVal {
			_ = s.sendATTPDU(handle, append([]byte{attReadRsp}, []byte(s.localName)...))
			return
		}
		if attrH == gattHandleNotifyCCCD {
			s.stateMu.Lock()
			en := s.notifying
			s.stateMu.Unlock()
			val := byte(0)
			if en {
				val = 1
			}
			_ = s.sendATTPDU(handle, []byte{attReadRsp, val, 0x00})
			return
		}
		s.sendATTError(handle, op, attrH, attErrInvalidHandle)

	case attWriteReq, attWriteCmd:
		if len(pdu) < 3 {
			return
		}
		attrH := binary.LittleEndian.Uint16(pdu[1:3])
		val := pdu[3:]
		if attrH == gattHandleNotifyCCCD {
			enabled := len(val) >= 2 && (binary.LittleEndian.Uint16(val[0:2])&0x0001) != 0
			s.stateMu.Lock()
			s.notifying = enabled
			s.resetLinkLocked(time.Now())
			s.stateMu.Unlock()
			s.logf("info", "ATT CCCD notifications=%v", enabled)
			if op == attWriteReq {
				_ = s.sendATTPDU(handle, []byte{attWriteRsp})
			}
			return
		}
		if attrH == gattHandleWriteVal {
			if op == attWriteReq {
				_ = s.sendATTPDU(handle, []byte{attWriteRsp})
			}
			s.handleSecureWrite(handle, val)
			return
		}
		if op == attWriteReq {
			s.sendATTError(handle, op, attrH, attErrInvalidHandle)
		}

	default:
		s.sendATTError(handle, op, 0x0000, attErrReqNotSupported)
	}
}

func (s *HCIGATTServer) handleSecureWrite(handle uint16, chunk []byte) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.stateMu.Lock()
	if !s.notifying {
		s.stateMu.Unlock()
		return
	}
	s.pending = append(s.pending, chunk...)
	var replies [][]byte
	for len(s.pending) >= 2 {
		length := int(binary.LittleEndian.Uint16(s.pending[:2]))
		if length < 1 || length > maxPacket {
			wasAuth := s.link.authenticated
			s.resetLinkLocked(time.Now())
			drop := !wasAuth && s.noteAuthFailureLocked()
			current, ctx := s.connHandle, s.runCtx
			s.stateMu.Unlock()
			s.logf("warn", "rejected invalid BLE record length=%d", length)
			if drop && ctx != nil {
				s.logf("warn", "BLE peer 0x%04x sent too many invalid packets; disconnecting", current)
				go s.dropConnection(ctx, current)
			}
			return
		}
		if len(s.pending) < length+2 {
			break
		}
		packet := append([]byte(nil), s.pending[2:length+2]...)
		s.pending = s.pending[length+2:]
		wasAuth := s.link.authenticated
		reply, err := s.safeReply(packet)
		if err != nil {
			s.resetLinkLocked(time.Now())
			drop := !wasAuth && s.noteAuthFailureLocked()
			current, ctx := s.connHandle, s.runCtx
			s.stateMu.Unlock()
			s.logf("warn", "secure link rejected packet: %v", err)
			if drop && ctx != nil {
				s.logf("warn", "BLE peer 0x%04x failed pairing too many times; disconnecting", current)
				go s.dropConnection(ctx, current)
			}
			return
		}
		if !wasAuth && s.link.authenticated {
			s.sessionUp.Store(s.connected)
			s.authFailures = 0
			s.logf("info", "BLE companion session AUTHENTICATED (%s, go_fips140: %s)", protocolSuiteName(s.link.version), fipsModuleSummary())
		}
		if len(reply) > 0 {
			replies = append(replies, reply)
		}
	}
	chunkSize := max(20, s.attMTU-3)
	s.stateMu.Unlock()

	for _, reply := range replies {
		if err := s.notifyRecord(handle, chunkSize, reply); err != nil {
			s.logf("warn", "BLE control response failed: %v", err)
			return
		}
	}
}

func (s *HCIGATTServer) sendMediaCommand(cmd uint8, arg int32) error {
	return s.sendToPhone(msgMediaCmd, binary.LittleEndian.AppendUint32([]byte{cmd}, uint32(arg)))
}

// sendToPhone sends one frame the watch starts (not a reply) to the phone.
func (s *HCIGATTServer) sendToPhone(kind uint8, payload []byte) error {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.stateMu.Lock()
	if !s.connected || !s.notifying || !s.link.authenticated {
		s.stateMu.Unlock()
		return errors.New("companion BLE session unavailable")
	}
	handle, chunkSize := s.connHandle, max(20, s.attMTU-3)
	packet, err := s.link.seal((controlFrame{kind: kind, payload: payload}).encode())
	s.stateMu.Unlock()
	if err != nil {
		return err
	}
	return s.notifyRecord(handle, chunkSize, packet)
}

func (s *HCIGATTServer) notifyRecord(handle uint16, chunkSize int, packet []byte) error {
	wire := binary.LittleEndian.AppendUint16(nil, uint16(len(packet)))
	wire = append(wire, packet...)
	for off := 0; off < len(wire); off += chunkSize {
		part := wire[off:min(off+chunkSize, len(wire))]
		ntf := binary.LittleEndian.AppendUint16([]byte{attHandleValueNotify}, gattHandleNotifyVal)
		if err := s.sendATTPDU(handle, append(ntf, part...)); err != nil {
			return err
		}
	}
	return nil
}
