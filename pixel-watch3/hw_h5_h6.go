//go:build linux

package main

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Stage H5 (Sensors: ADSP QMI/SSC + Cortex-M33 Nanohub MCU) and
// Stage H6 (ADSP LPASS ALSA Audio + MSS QMI LOC GNSS) pure-Go bring-up helpers.

const (
	afQIPCRTR = 42

	qrtrNodeBcast = uint32(0xffffffff)
	qrtrPortCtrl  = uint32(0xfffffffe)

	qrtrTypeData      = uint32(1)
	qrtrTypeNewServer = uint32(4)
	qrtrTypeNewLookup = uint32(10)

	// Known Qualcomm QMI service IDs on SW5100 (monaco).
	qmiSvcRMTFS     = uint32(14)  // Remote File System Storage (rmt_storage)
	qmiSvcLOC       = uint32(16)  // Location / GNSS
	qmiSvcTS        = uint32(23)  // Thermal sensors
	qmiSvcTMD       = uint32(34)  // Thermal mitigation
	qmiSvcPDR       = uint32(64)  // Protection Domain Registry Locator (0x40 SERVREG_LOC)
	qmiSvcPDRNotif  = uint32(66)  // Protection Domain Registry Notifier (0x42 SERVREG_NOTIF)
	qmiSvcSNSClient = uint32(400) // Qualcomm SSC Sensors Client API

	// QMI LOC message IDs (QMI_LOC_SERVICE v2).
	qmiLocInformClientRevReq = uint16(0x0020)
	qmiLocRegEventsReq       = uint16(0x0021)
	qmiLocStartReq           = uint16(0x0022)
	qmiLocStopReq            = uint16(0x0023)
	qmiLocEventPosReportInd  = uint16(0x0024)
	qmiLocEventGnssSvInfoInd = uint16(0x0025)
	qmiLocEventNmeaInd       = uint16(0x0026)
	qmiLocInjectUTCTimeReq   = uint16(0x0038)
	qmiLocSetEngineLockReq   = uint16(0x003A)
	qmiLocGetEngineLockReq   = uint16(0x003B)
	qmiLocSetOpModeReq       = uint16(0x004A)
	qmiLocRegMasterClientReq = uint16(0x00BA)
	qmiLocMasterClientKey    = uint32(0xBAABCDEF) // Verified from stock libloc_api_v02.so LocApiV02::registerMasterClient

	// QMI DMS operating mode commands (svc=2).
	qmiDMSGetOpModeReq = uint16(0x002D)
	qmiDMSSetOpModeReq = uint16(0x002E)

	// QMI LOC event registration bitmask.
	qmiLocEventMaskPositionReport = uint64(1 << 0)
	qmiLocEventMaskGnssSvInfo     = uint64(1 << 1)
	qmiLocEventMaskNmea           = uint64(1 << 2)
)

// QRTRService describes one live QMI service discovered via Linux AF_QIPCRTR.
type QRTRService struct {
	Service  uint32 `json:"service"`
	Instance uint32 `json:"instance"`
	Node     uint32 `json:"node"`
	Port     uint32 `json:"port"`
	Name     string `json:"name,omitempty"`
}

func qmiServiceName(svc uint32) string {
	switch svc {
	case 1:
		return "WDS"
	case 2:
		return "DMS"
	case 3:
		return "NAS"
	case 5:
		return "WMS"
	case 14:
		return "RMTFS"
	case 15:
		return "TEST"
	case qmiSvcLOC:
		return "LOC(GNSS)"
	case qmiSvcTS:
		return "TS(Thermal)"
	case qmiSvcTMD:
		return "TMD(ThermalMitig)"
	case 41:
		return "RFS_ACCESS"
	case 42:
		return "UIM"
	case 48:
		return "TFTP"
	case qmiSvcPDR:
		return "SERVREG_LOC(PDR)"
	case qmiSvcPDRNotif:
		return "SERVREG_NOTIF(PDR)"
	case qmiSvcSNSClient:
		return "SNS_CLIENT(SSC)"
	case 401:
		return "SNS_REGISTRY"
	case 769:
		return "DIAG"
	default:
		return fmt.Sprintf("SVC_%d", svc)
	}
}

// sockaddrQRTR matches Linux uapi struct sockaddr_qrtr (12 bytes on ARM64).
type sockaddrQRTR struct {
	Family uint16
	Pad    uint16
	Node   uint32
	Port   uint32
}

func encodeQRTRCtrlLookup(service, instance uint32) []byte {
	pkt := make([]byte, 20)
	binary.LittleEndian.PutUint32(pkt[0:4], qrtrTypeNewLookup)
	binary.LittleEndian.PutUint32(pkt[4:8], service)
	binary.LittleEndian.PutUint32(pkt[8:12], instance)
	return pkt
}

func decodeQRTRCtrlNewServer(pkt []byte) (QRTRService, bool) {
	if len(pkt) < 20 {
		return QRTRService{}, false
	}
	cmd := binary.LittleEndian.Uint32(pkt[0:4])
	if cmd != qrtrTypeNewServer {
		return QRTRService{}, false
	}
	svc := binary.LittleEndian.Uint32(pkt[4:8])
	inst := binary.LittleEndian.Uint32(pkt[8:12])
	node := binary.LittleEndian.Uint32(pkt[12:16])
	port := binary.LittleEndian.Uint32(pkt[16:20])
	if svc == 0 && inst == 0 && node == 0 && port == 0 {
		return QRTRService{}, false // end-of-lookup sentinel
	}
	return QRTRService{
		Service:  svc,
		Instance: inst,
		Node:     node,
		Port:     port,
		Name:     qmiServiceName(svc),
	}, true
}

func qrtrOpenSocket() (int, sockaddrQRTR, error) {
	fd, err := syscall.Socket(afQIPCRTR, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, sockaddrQRTR{}, fmt.Errorf("socket(AF_QIPCRTR): %w", err)
	}
	var sa sockaddrQRTR
	saLen := uint32(unsafe.Sizeof(sa))
	_, _, errno := syscall.Syscall(syscall.SYS_GETSOCKNAME, uintptr(fd), uintptr(unsafe.Pointer(&sa)), uintptr(unsafe.Pointer(&saLen)))
	if errno != 0 {
		_ = syscall.Close(fd)
		return -1, sockaddrQRTR{}, fmt.Errorf("getsockname(AF_QIPCRTR): %w", errno)
	}
	return fd, sa, nil
}

func qrtrSendTo(fd int, dst sockaddrQRTR, payload []byte) error {
	for {
		n, _, errno := syscall.Syscall6(syscall.SYS_SENDTO, uintptr(fd),
			uintptr(unsafe.Pointer(unsafe.SliceData(payload))), uintptr(len(payload)), 0,
			uintptr(unsafe.Pointer(&dst)), unsafe.Sizeof(dst))
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 {
			return errno
		}
		if int(n) != len(payload) {
			return io.ErrShortWrite
		}
		return nil
	}
}

func qrtrRecvFrom(fd int, buf []byte, timeout time.Duration) (int, sockaddrQRTR, error) {
	deadline := time.Now().Add(timeout)
	for {
		var src sockaddrQRTR
		srcLen := uint32(unsafe.Sizeof(src))
		flags := 0
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return 0, src, syscall.EAGAIN
			}
			tv := syscall.NsecToTimeval(remaining.Nanoseconds())
			if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
				return 0, src, err
			}
		} else {
			flags = syscall.MSG_DONTWAIT
		}
		n, _, errno := syscall.Syscall6(syscall.SYS_RECVFROM, uintptr(fd),
			uintptr(unsafe.Pointer(unsafe.SliceData(buf))), uintptr(len(buf)), uintptr(flags),
			uintptr(unsafe.Pointer(&src)), uintptr(unsafe.Pointer(&srcLen)))
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 {
			return 0, src, errno
		}
		return int(n), src, nil
	}
}

// qrtrDiscoverServices queries the Linux QRTR name server for all live QMI services.
func qrtrDiscoverServices(timeout time.Duration) ([]QRTRService, error) {
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	fd, local, err := qrtrOpenSocket()
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)

	ctrl := sockaddrQRTR{
		Family: afQIPCRTR,
		Node:   local.Node,
		Port:   qrtrPortCtrl,
	}
	if err := qrtrSendTo(fd, ctrl, encodeQRTRCtrlLookup(0, 0)); err != nil {
		return nil, fmt.Errorf("qrtr lookup send: %w", err)
	}

	var services []QRTRService
	buf := make([]byte, 4096)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		if rem > 400*time.Millisecond {
			rem = 400 * time.Millisecond
		}
		n, src, rErr := qrtrRecvFrom(fd, buf, rem)
		if rErr != nil {
			if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
				break
			}
			return services, rErr
		}
		if src.Port != qrtrPortCtrl {
			continue
		}
		if n >= 20 && binary.LittleEndian.Uint32(buf[0:4]) == qrtrTypeNewServer {
			svc, ok := decodeQRTRCtrlNewServer(buf[:n])
			if !ok {
				break // end of list sentinel
			}
			services = append(services, svc)
		}
	}
	sort.Slice(services, func(i, j int) bool {
		if services[i].Service != services[j].Service {
			return services[i].Service < services[j].Service
		}
		if services[i].Instance != services[j].Instance {
			return services[i].Instance < services[j].Instance
		}
		return services[i].Port < services[j].Port
	})
	return services, nil
}

// QMI TLV encoding/decoding (standard 7-byte QMI message header).
type qmiTLV struct {
	Type  uint8
	Value []byte
}

func buildQMIMessage(ctlFlags uint8, txnID, msgID uint16, tlvs []qmiTLV) []byte {
	payloadLen := 0
	for _, t := range tlvs {
		payloadLen += 3 + len(t.Value)
	}
	msg := make([]byte, 7+payloadLen)
	msg[0] = ctlFlags
	binary.LittleEndian.PutUint16(msg[1:3], txnID)
	binary.LittleEndian.PutUint16(msg[3:5], msgID)
	binary.LittleEndian.PutUint16(msg[5:7], uint16(payloadLen))
	off := 7
	for _, t := range tlvs {
		msg[off] = t.Type
		binary.LittleEndian.PutUint16(msg[off+1:off+3], uint16(len(t.Value)))
		copy(msg[off+3:], t.Value)
		off += 3 + len(t.Value)
	}
	return msg
}

func parseQMIMessage(pkt []byte) (ctlFlags uint8, txnID, msgID uint16, tlvs map[uint8][]byte, err error) {
	if len(pkt) < 7 {
		return 0, 0, 0, nil, errors.New("short QMI packet")
	}
	ctlFlags = pkt[0]
	txnID = binary.LittleEndian.Uint16(pkt[1:3])
	msgID = binary.LittleEndian.Uint16(pkt[3:5])
	plen := int(binary.LittleEndian.Uint16(pkt[5:7]))
	if 7+plen > len(pkt) {
		return 0, 0, 0, nil, fmt.Errorf("truncated QMI payload: need %d have %d", 7+plen, len(pkt))
	}
	tlvs = make(map[uint8][]byte)
	off := 7
	end := 7 + plen
	for off < end {
		if end-off < 3 {
			return 0, 0, 0, nil, errors.New("truncated QMI TLV header")
		}
		t := pkt[off]
		l := int(binary.LittleEndian.Uint16(pkt[off+1 : off+3]))
		off += 3
		if l > end-off {
			return 0, 0, 0, nil, errors.New("truncated QMI TLV value")
		}
		val := make([]byte, l)
		copy(val, pkt[off:off+l])
		tlvs[t] = val
		off += l
	}
	return ctlFlags, txnID, msgID, tlvs, nil
}

// GNSSFixReport holds real satellite / position observations from QMI LOC.
type GNSSFixReport struct {
	SessionStatus uint32  `json:"session_status"`
	HasFix        bool    `json:"has_fix"`
	Latitude      float64 `json:"latitude"`
	Longitude     float64 `json:"longitude"`
	AltitudeM     float32 `json:"altitude_m"`
	HorUncM       float32 `json:"hor_unc_m"`
	SpeedMPS      float32 `json:"speed_mps"`
	Satellites    int     `json:"satellites"`
	LastNMEA      string  `json:"last_nmea,omitempty"`
}

func parseQMILocPositionInd(tlvs map[uint8][]byte) (GNSSFixReport, bool) {
	var rep GNSSFixReport
	status := tlvs[0x01]
	if len(status) != 4 {
		return rep, false
	}
	rep.SessionStatus = binary.LittleEndian.Uint32(status)
	var hasLat, hasLon bool
	if raw, ok := tlvs[0x10]; ok && len(raw) >= 8 {
		rep.Latitude = math.Float64frombits(binary.LittleEndian.Uint64(raw[:8]))
		hasLat = rep.Latitude >= -90 && rep.Latitude <= 90
	}
	if raw, ok := tlvs[0x11]; ok && len(raw) >= 8 {
		rep.Longitude = math.Float64frombits(binary.LittleEndian.Uint64(raw[:8]))
		hasLon = rep.Longitude >= -180 && rep.Longitude <= 180
	}
	if raw, ok := tlvs[0x12]; ok && len(raw) >= 4 {
		rep.HorUncM = math.Float32frombits(binary.LittleEndian.Uint32(raw[:4]))
	}
	if raw, ok := tlvs[0x1A]; ok && len(raw) == 4 {
		rep.AltitudeM = math.Float32frombits(binary.LittleEndian.Uint32(raw[:4]))
	}
	if raw, ok := tlvs[0x18]; ok && len(raw) >= 4 {
		rep.SpeedMPS = math.Float32frombits(binary.LittleEndian.Uint32(raw[:4]))
	}
	// SessionStatus == 0 (eQMI_LOC_SESS_STATUS_SUCCESS_V02) and valid coordinates.
	rep.HasFix = rep.SessionStatus == 0 && hasLat && hasLon
	if tech := tlvs[0x23]; len(tech) == 4 {
		rep.HasFix = rep.HasFix && binary.LittleEndian.Uint32(tech)&1 != 0
	}
	return rep, true
}

func parseQMILocResult(tlvs map[uint8][]byte) (result uint16, errCode uint16, ok bool) {
	raw, exists := tlvs[0x02]
	if !exists || len(raw) < 4 {
		return 0, 0, false
	}
	return binary.LittleEndian.Uint16(raw[0:2]), binary.LittleEndian.Uint16(raw[2:4]), true
}

// qmiLocObserver, when set, sees every QMI_LOC position, SV and NMEA
// indication ("pos", "sv", "nmea") for the RAM-only field test display.
var qmiLocObserver atomic.Pointer[func(kind string, rep GNSSFixReport)]

// gnssUTCHint is a RAM-only UTC time given on the console (diag field-test
// --utc-ms), injected into QMI_LOC when the clock was not synced.
var gnssUTCHint atomic.Pointer[struct {
	base time.Time
	at   time.Time
}]

func runQMILocSession(svc QRTRService, duration time.Duration, out io.Writer, rt *osRuntime) (GNSSFixReport, error) {
	if duration <= 0 {
		duration = 6 * time.Second
	}
	fd, _, err := qrtrOpenSocket()
	if err != nil {
		return GNSSFixReport{}, err
	}
	defer syscall.Close(fd)

	dst := sockaddrQRTR{
		Family: afQIPCRTR,
		Node:   svc.Node,
		Port:   svc.Port,
	}

	sendAndDrain := func(txn uint16, msgID uint16, tlvs []qmiTLV) (uint16, uint16, error) {
		pkt := buildQMIMessage(0x00, txn, msgID, tlvs)
		if err := qrtrSendTo(fd, dst, pkt); err != nil {
			return 1, 0, err
		}
		buf := make([]byte, 4096)
		wDead := time.Now().Add(650 * time.Millisecond)
		gotRes, gotErr := uint16(0), uint16(0)
		gotSyncResp := false
		for time.Now().Before(wDead) {
			wait := 150 * time.Millisecond
			if gotSyncResp {
				wait = 80 * time.Millisecond
			}
			n, src, rErr := qrtrRecvFrom(fd, buf, wait)
			if rErr != nil {
				if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
					if gotSyncResp {
						break
					}
					continue
				}
				return 1, 0, rErr
			}
			if src.Node != dst.Node || src.Port != dst.Port {
				continue
			}
			flags, rTxn, rMsg, rTLVs, pErr := parseQMIMessage(buf[:n])
			if pErr != nil {
				continue
			}
			res, code, hasResult := parseQMILocResult(rTLVs)
			var extra []string
			for t, v := range rTLVs {
				if t != 0x02 {
					extra = append(extra, fmt.Sprintf("0x%02x:%x", t, v))
				}
			}
			sort.Strings(extra)
			fmt.Fprintf(out, "  QMI_LOC rx txn=%d msg=0x%04x flags=0x%02x result=%d err=%d extra=%v\n",
				rTxn, rMsg, flags, res, code, extra)
			if !gotSyncResp && hasResult && rMsg == msgID && flags == 0x02 && rTxn == txn {
				gotRes, gotErr = res, code
				gotSyncResp = true
				if msgID == qmiLocRegEventsReq || msgID == qmiLocStartReq {
					break
				}
			}
		}
		if !gotSyncResp {
			return 1, 0, fmt.Errorf("timed out waiting for QMI response to 0x%04x", msgID)
		}
		return gotRes, gotErr, nil
	}

	// 0. Inform client revision (v2) and register master client (0x00BA, key=0xBAABCDEF),
	// matching stock Pixel Watch 3 libloc_api_v02.so LocApiV02::registerMasterClient().
	revBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(revBuf, 2)
	if _, _, err := sendAndDrain(1, qmiLocInformClientRevReq, []qmiTLV{{Type: 0x01, Value: revBuf}}); err != nil {
		return GNSSFixReport{}, fmt.Errorf("QMI_LOC_INFORM_CLIENT_REV send: %w", err)
	}
	masterKeyBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(masterKeyBuf, qmiLocMasterClientKey)
	_, _, _ = sendAndDrain(2, qmiLocRegMasterClientReq, []qmiTLV{{Type: 0x01, Value: masterKeyBuf}})

	// 0b. Query & clear GNSS engine lock (0x003B / 0x003A, eQMI_LOC_LOCK_NONE_V02 = 1)
	// and set standalone GNSS operation mode (0x004A, eQMI_LOC_OPER_MODE_STANDALONE_V02 = 4).
	_, _, _ = sendAndDrain(3, qmiLocGetEngineLockReq, nil)
	lockBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(lockBuf, 1)
	_, _, _ = sendAndDrain(4, qmiLocSetEngineLockReq, []qmiTLV{{Type: 0x01, Value: lockBuf}})
	opBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(opBuf, 4)
	if res, code, err := sendAndDrain(5, qmiLocSetOpModeReq, []qmiTLV{{Type: 0x01, Value: opBuf}}); err != nil {
		return GNSSFixReport{}, fmt.Errorf("QMI_LOC_SET_OPERATION_MODE: %w", err)
	} else if res != 0 || code != 0 {
		return GNSSFixReport{}, fmt.Errorf("QMI_LOC_SET_OPERATION_MODE rejected: result=%d err=%d", res, code)
	}

	// 1. Register for position report + SV info + NMEA indications (0x0021) using exact
	// stock libloc_api_v02.so locClientRegisterEventMask TLVs:
	//   0x01: eventRegMask (uint64)
	//   0x10: clientName ("HAL")
	//   0x11: client type (uint32 = 1)
	//   0x12: positioning request notifications (uint8 = 0)
	regMasks := []uint64{
		qmiLocEventMaskPositionReport | qmiLocEventMaskGnssSvInfo | qmiLocEventMaskNmea,
		qmiLocEventMaskPositionReport | qmiLocEventMaskGnssSvInfo,
		qmiLocEventMaskPositionReport,
	}
	verOneBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(verOneBuf, 1)
	txn := uint16(6)
	var injectUTC time.Time
	if rt != nil && rt.clock != nil {
		if clock := rt.clock.Status(); clock.Synced {
			injectUTC = clock.Now
		}
	}
	if hint := gnssUTCHint.Load(); injectUTC.IsZero() && hint != nil {
		// RAM-only hint from the host console; never written to the RTC.
		injectUTC = hint.base.Add(time.Since(hint.at))
	}
	if injectUTC.After(time.Unix(1577836800, 0)) {
		// Companion time sync has whole-second resolution on the wire.
		utc := binary.LittleEndian.AppendUint64(nil, uint64(injectUTC.UnixMilli()))
		uncertainty := binary.LittleEndian.AppendUint32(nil, 2000)
		res, code, err := sendAndDrain(txn, qmiLocInjectUTCTimeReq, []qmiTLV{
			{Type: 0x01, Value: utc}, {Type: 0x02, Value: uncertainty},
		})
		fmt.Fprintf(out, "  QMI_LOC UTC injection result=%d code=%d error=%v\n", res, code, err)
		txn++
	}
	var registered bool
	var lastCode uint16
	for _, mask := range regMasks {
		maskBuf := make([]byte, 8)
		binary.LittleEndian.PutUint64(maskBuf, mask)
		tlvs := []qmiTLV{
			{Type: 0x01, Value: maskBuf},
			{Type: 0x10, Value: []byte("HAL")},
			{Type: 0x11, Value: verOneBuf},
			{Type: 0x12, Value: []byte{0}},
		}
		res, code, rErr := sendAndDrain(txn, qmiLocRegEventsReq, tlvs)
		txn++
		if rErr != nil {
			return GNSSFixReport{}, fmt.Errorf("QMI_LOC_REG_EVENTS send: %w", rErr)
		}
		if res == 0 && code == 0 {
			registered = true
			break
		}
		lastCode = code
	}
	if !registered {
		return GNSSFixReport{}, fmt.Errorf("QMI_LOC_REG_EVENTS rejected: err=%d", lastCode)
	}

	// 2. Start periodic GNSS session (0x0022: sessionId=1, fixRecurrence=1,
	// horizontalAccuracy=2(MED), intermediateReport=1(ON), minInterval=1000ms).
	recBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(recBuf, 1)
	accBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(accBuf, 2)
	interBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(interBuf, 1)
	intBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(intBuf, 1000)
	if res, code, err := sendAndDrain(txn, qmiLocStartReq, []qmiTLV{
		{Type: 0x01, Value: []byte{1}},
		{Type: 0x10, Value: recBuf},
		{Type: 0x11, Value: accBuf},
		{Type: 0x12, Value: interBuf},
		{Type: 0x13, Value: intBuf},
	}); err != nil {
		return GNSSFixReport{}, fmt.Errorf("QMI_LOC_START send: %w", err)
	} else if res != 0 || code != 0 {
		return GNSSFixReport{}, fmt.Errorf("QMI_LOC_START rejected: result=%d err=%d", res, code)
	}
	txn++
	defer func() {
		stopReq := buildQMIMessage(0x00, txn, qmiLocStopReq, []qmiTLV{{Type: 0x01, Value: []byte{1}}})
		_ = qrtrSendTo(fd, dst, stopReq)
	}()

	var best GNSSFixReport
	buf := make([]byte, 4096)
	deadline := time.Now().Add(duration)
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		if rem > 500*time.Millisecond {
			rem = 500 * time.Millisecond
		}
		n, src, rErr := qrtrRecvFrom(fd, buf, rem)
		if rErr != nil {
			if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
				continue
			}
			return best, rErr
		}
		if src.Node != dst.Node || src.Port != dst.Port {
			continue
		}
		flags, _, msgID, tlvs, pErr := parseQMIMessage(buf[:n])
		if pErr != nil || flags != 0x04 {
			continue
		}
		switch msgID {
		case qmiLocInformClientRevReq, qmiLocSetEngineLockReq, qmiLocGetEngineLockReq, qmiLocSetOpModeReq, qmiLocRegEventsReq, qmiLocStartReq:
			res, code, _ := parseQMILocResult(tlvs)
			fmt.Fprintf(out, "  QMI_LOC ind/resp msg=0x%04x flags=0x%02x result=%d err=%d\n", msgID, flags, res, code)
		case qmiLocEventPosReportInd:
			if session := tlvs[0x02]; len(session) != 1 || session[0] != 1 {
				continue
			}
			rep, ok := parseQMILocPositionInd(tlvs)
			if ok {
				rep.Satellites = best.Satellites
				rep.LastNMEA = best.LastNMEA
				best = rep
				fmt.Fprintf(out, "  QMI_LOC pos status=%d fix=%v lat=%.6f lon=%.6f alt=%.1fm unc=%.1fm\n",
					rep.SessionStatus, rep.HasFix, rep.Latitude, rep.Longitude, rep.AltitudeM, rep.HorUncM)
				if obs := qmiLocObserver.Load(); obs != nil {
					(*obs)("pos", rep)
				}
				if rep.HasFix && rt != nil && rt.nav != nil {
					_, _ = rt.nav.UpdateGNSSFix(rep.Latitude, rep.Longitude, true)
				}
				if rt != nil && rt.sensors != nil {
					rt.sensors.UpdateGNSSState(rep.HasFix, rep.Latitude, rep.Longitude, rep.Satellites)
				}
			}
		case qmiLocEventGnssSvInfoInd:
			if raw, ok := tlvs[0x10]; ok && len(raw) >= 1 {
				best.Satellites = int(raw[0])
				fmt.Fprintf(out, "  QMI_LOC sv_info visible_sats=%d\n", best.Satellites)
				if obs := qmiLocObserver.Load(); obs != nil {
					(*obs)("sv", best)
				}
				if rt != nil && rt.sensors != nil {
					rt.sensors.UpdateGNSSState(best.HasFix, best.Latitude, best.Longitude, best.Satellites)
				}
			}
		case qmiLocEventNmeaInd:
			if raw, ok := tlvs[0x01]; ok && len(raw) > 0 {
				nmea := strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
				if nmea != "" {
					best.LastNMEA = nmea
					fmt.Fprintf(out, "  QMI_LOC nmea: %s\n", nmea)
					if obs := qmiLocObserver.Load(); obs != nil {
						(*obs)("nmea", best)
					}
				}
			}
		}
	}
	return best, nil
}

// findBlockDeviceByPartname locates /dev/mmcblk*p* by sysfs PARTNAME without touching partitions.
func findBlockDeviceByPartname(partName string) string {
	entries, err := os.ReadDir("/sys/block/mmcblk0")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "mmcblk0p") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/sys/block/mmcblk0", e.Name(), "uevent"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if val, ok := strings.CutPrefix(line, "PARTNAME="); ok && strings.TrimSpace(val) == partName {
				dev := "/dev/" + e.Name()
				if _, err := os.Stat(dev); err == nil {
					return dev
				}
			}
		}
	}
	return ""
}

// mountStockModemRO mounts the active slot's modem partition STRICTLY READ-ONLY at /vendor/firmware_mnt.
func mountStockModemRO() (string, error) {
	mnt := "/vendor/firmware_mnt"
	if isMountPoint(mnt) {
		entries, _ := os.ReadDir(mnt)
		return fmt.Sprintf("%s already mounted RO (%d entries)", mnt, len(entries)), nil
	}
	slot := activeSlotSuffix()
	partName := "modem" + slot
	dev := findBlockDeviceByPartname(partName)
	if dev == "" {
		return "", fmt.Errorf("partition %s not found in /sys/block/mmcblk0", partName)
	}
	if err := os.MkdirAll(mnt, 0o755); err != nil {
		return "", err
	}
	var lastErr error
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NODEV | syscall.MS_NOSUID)
	for _, fsType := range []string{"vfat", "ext4", "erofs"} {
		if err := syscall.Mount(dev, mnt, fsType, flags, ""); err == nil {
			entries, _ := os.ReadDir(mnt)
			return fmt.Sprintf("%s (%s, %s) mounted RO at %s (%d entries)", partName, dev, fsType, mnt, len(entries)), nil
		} else {
			lastErr = err
		}
	}
	return "", fmt.Errorf("mount RO %s (%s) -> %s failed: %w", partName, dev, mnt, lastErr)
}

// mountStockPersistRO mounts the device's unique calibration partition (persist)
// STRICTLY READ-ONLY at /mnt/vendor/persist so stock USF sensor factory calibration
// (.reg files for PPG/HR, accel, gyro, mag, baro, ALS) can be loaded into RAM/MCU
// without ever writing to eMMC.
func mountStockPersistRO() (string, error) {
	mnt := "/mnt/vendor/persist"
	if isMountPoint(mnt) {
		entries, _ := os.ReadDir(mnt)
		return fmt.Sprintf("%s already mounted RO (%d entries)", mnt, len(entries)), nil
	}
	dev := findBlockDeviceByPartname("persist")
	if dev == "" {
		return "", errors.New("partition persist not found in /sys/block/mmcblk0")
	}
	if err := os.MkdirAll(mnt, 0o755); err != nil {
		return "", err
	}
	var lastErr error
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NODEV | syscall.MS_NOSUID)
	for _, fsType := range []string{"ext4", "f2fs", "vfat"} {
		if err := syscall.Mount(dev, mnt, fsType, flags, ""); err == nil {
			entries, _ := os.ReadDir(mnt)
			return fmt.Sprintf("persist (%s, %s) mounted RO at %s (%d entries)", dev, fsType, mnt, len(entries)), nil
		} else {
			lastErr = err
		}
	}
	return "", fmt.Errorf("mount RO persist (%s) -> %s failed: %w", dev, mnt, lastErr)
}

func mountStoredApexRO(apexPath, mnt string) error {
	if isMountPoint(mnt) {
		return nil
	}
	zr, err := zip.OpenReader(apexPath)
	if err != nil {
		return err
	}
	var payloadOff int64
	var payloadSize uint64
	found := false
	for _, zf := range zr.File {
		if zf.Name == "apex_payload.img" {
			if zf.Method != zip.Store {
				_ = zr.Close()
				return fmt.Errorf("apex_payload.img is compressed (method=%d), cannot loop-mount directly", zf.Method)
			}
			off, oErr := zf.DataOffset()
			if oErr != nil {
				_ = zr.Close()
				return oErr
			}
			payloadOff = off
			payloadSize = zf.UncompressedSize64
			found = true
			break
		}
	}
	_ = zr.Close()
	if !found {
		return fmt.Errorf("apex_payload.img not found in %s", apexPath)
	}
	if err := os.MkdirAll(mnt, 0o755); err != nil {
		return err
	}
	ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open /dev/loop-control: %w", err)
	}
	defer ctl.Close()
	idx, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ctl.Fd(), loopCtlGetFree, 0)
	if errno != 0 {
		return fmt.Errorf("LOOP_CTL_GET_FREE: %w", errno)
	}
	loopPath := fmt.Sprintf("/dev/loop%d", int(idx))
	loopF, err := os.OpenFile(loopPath, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer loopF.Close()
	backF, err := os.OpenFile(apexPath, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer backF.Close()
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopSetFD, backF.Fd()); errno != 0 {
		return fmt.Errorf("LOOP_SET_FD %s: %w", loopPath, errno)
	}
	var info loopInfo64
	info.Offset = uint64(payloadOff)
	info.Sizelimit = payloadSize
	info.Flags = loFlagsReadOnly
	copy(info.FileName[:], filepath.Base(apexPath))
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopSetStatus64, uintptr(unsafe.Pointer(&info))); errno != 0 {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopClrFD, 0)
		return fmt.Errorf("LOOP_SET_STATUS64 %s: %w", loopPath, errno)
	}
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
	var mErr error
	mounted := false
	for _, fsType := range []string{"ext4", "erofs", "ext2"} {
		if mErr = syscall.Mount(loopPath, mnt, fsType, flags, ""); mErr == nil {
			mounted = true
			break
		}
	}
	if !mounted {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopClrFD, 0)
		return fmt.Errorf("mount APEX read-only at %s: %w", mnt, mErr)
	}
	return nil
}

// mountAmbientApexRO mounts /vendor/apex/com.google.pixelwatchambient.apex's uncompressed
// apex_payload.img strictly READ-ONLY at /run/spellbound/ambient-apex so Cortex-M33 MCU
// firmware (mcu_luna_evt1_5.bin) can be linked into /lib/firmware without any writes.
func mountAmbientApexRO() (string, []string, error) {
	apexPath := "/vendor/apex/com.google.pixelwatchambient.apex"
	mnt := "/run/spellbound/ambient-apex"
	if err := mountStoredApexRO(apexPath, mnt); err != nil {
		return "", nil, err
	}

	// Discover all firmware binaries inside the mounted APEX and link into /lib/firmware
	// and RAM /data/vendor/mcu_firmware/current so any kernel firmware lookup succeeds.
	_ = os.MkdirAll("/lib/firmware/mcu", 0o755)
	_ = os.MkdirAll("/data/vendor/mcu_firmware/current", 0o755)
	var foundBins []string
	_ = filepath.WalkDir(mnt, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		lower := strings.ToLower(d.Name())
		if strings.HasSuffix(lower, ".bin") || strings.HasSuffix(lower, ".fw") || strings.Contains(lower, "mcu") {
			foundBins = append(foundBins, path)
			for _, dstDir := range []string{"/lib/firmware", "/lib/firmware/mcu", "/data/vendor/mcu_firmware/current"} {
				dst := filepath.Join(dstDir, d.Name())
				if _, lErr := os.Lstat(dst); os.IsNotExist(lErr) {
					_ = os.Symlink(path, dst)
				}
			}
		}
		return nil
	})
	return mnt, foundBins, nil
}

// refreshFirmwareSearchDir populates RAM /lib/firmware with read-only symlinks to all
// stock firmware files under /vendor/firmware and /vendor/firmware_mnt/image so Linux
// request_firmware() resolves ADSP, MSS/GNSS, CS40L26, Touch, and MCU images cleanly.
func refreshFirmwareSearchDir() (int, []string) {
	fwRoot := "/lib/firmware"
	_ = os.MkdirAll(fwRoot, 0o755)
	sources := []string{
		"/vendor/firmware",
		"/vendor/firmware_mnt/image",
		"/vendor/firmware_mnt",
	}
	linked := 0
	var mcuCandidates []string
	for _, src := range sources {
		entries, err := os.ReadDir(src)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			full := filepath.Join(src, e.Name())
			dst := filepath.Join(fwRoot, e.Name())
			if _, err := os.Lstat(dst); os.IsNotExist(err) {
				if err := os.Symlink(full, dst); err == nil {
					linked++
				}
			}
			lower := strings.ToLower(e.Name())
			if strings.HasPrefix(lower, "mcu_") && strings.HasSuffix(lower, ".bin") {
				mcuCandidates = append(mcuCandidates, full)
			}
		}
	}
	// Also scan /vendor/etc and /vendor/apex (bounded depth) for MCU firmware candidates.
	for _, scanRoot := range []string{"/vendor/apex", "/vendor/etc"} {
		_ = filepath.WalkDir(scanRoot, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(scanRoot, path)
			if strings.Count(rel, string(filepath.Separator)) > 3 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				lower := strings.ToLower(d.Name())
				if strings.Contains(lower, "mcu_") || strings.Contains(lower, "pixelwatchambient") || strings.Contains(lower, "nanohub") {
					mcuCandidates = append(mcuCandidates, path)
				}
			}
			return nil
		})
	}
	_ = os.WriteFile("/sys/module/firmware_class/parameters/path", []byte(fwRoot), 0o644)
	return linked, mcuCandidates
}

func findRemoteprocByName(substr string) (dir, name, state string) {
	entries, err := os.ReadDir("/sys/class/remoteproc")
	if err != nil {
		return "", "", ""
	}
	for _, e := range entries {
		d := filepath.Join("/sys/class/remoteproc", e.Name())
		n := readAttribute(d, "name")
		if strings.Contains(strings.ToLower(n), strings.ToLower(substr)) {
			return d, n, readAttribute(d, "state")
		}
	}
	return "", "", ""
}

func bootRemoteproc(substr, altTrigger string, waitTimeout time.Duration) (name, state string, err error) {
	dir, name, cur := findRemoteprocByName(substr)
	if dir == "" {
		return "", "", fmt.Errorf("remoteproc matching %q not found under /sys/class/remoteproc", substr)
	}
	// Always enable graceful subsystem recovery (SSR) before starting any coprocessor
	// so a coprocessor timeout/error never triggers a full SoC panic/reboot.
	_ = os.WriteFile(filepath.Join(dir, "recovery"), []byte("enabled"), 0o644)
	if cur == "running" {
		return name, cur, nil
	}
	if altTrigger != "" {
		if _, sErr := os.Stat(altTrigger); sErr == nil {
			if wErr := os.WriteFile(altTrigger, []byte("1"), 0o644); wErr == nil {
				goto waitLoop
			}
		}
	}
	if wErr := os.WriteFile(filepath.Join(dir, "state"), []byte("start"), 0o644); wErr != nil {
		return name, readAttribute(dir, "state"), fmt.Errorf("start %s (%s): %w", name, dir, wErr)
	}
waitLoop:
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		cur = readAttribute(dir, "state")
		if cur == "running" {
			return name, cur, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return name, readAttribute(dir, "state"), fmt.Errorf("%s did not reach running within %s (state=%s)", name, waitTimeout, readAttribute(dir, "state"))
}

// stageH6ADSPBaseModules are loaded before the ADSP boots. modemsmem.ko belongs
// here despite its name: it copies the board identity from /chosen/plat to
// shared memory item 134, which the ADSP reads once, at its own boot. Without
// it the ADSP takes the watch for an unknown product, never starts its link to
// the MCU, and refuses every microphone graph.
var stageH6ADSPBaseModules = []string{
	"qcom_hwspinlock.ko",
	"socinfo.ko",
	"smem.ko",
	"modemsmem.ko",
	"smp2p.ko",
	"qcom_glink_smem.ko",
	"qrtr.ko",
	"qrtr-smd.ko",
	"qcom_q6v5_pas.ko",
	"adsp_loader_dlkm.ko",
	"frpc-adsprpc.ko",
}

var stageH6AudioModules = []string{
	"nvmem_qfprom.ko",
	"nvmem_qcom-spmi-sdam.ko",
	"pmw5100-spmi_dlkm.ko",
	"cc_dlkm.ko",
	"stub_dlkm.ko",
	"audio_pkt_dlkm.ko",
	"audpkt_ion_dlkm.ko",
	"qcom_dma_heaps.ko",
	"audio_prm_dlkm.ko",
	"audio_cc_ipc_dlkm.ko",
	"pinctrl_lpi_dlkm.ko",
	"swr_dlkm.ko",
	"swr_ctrl_dlkm.ko",
	"bolero_cdc_dlkm.ko",
	"rx_macro_dlkm.ko",
	"tx_macro_dlkm.ko",
	"va_macro_dlkm.ko",
	"wcd_core_dlkm.ko",
	"wcd9xxx_dlkm.ko",
	"besbev-slave_dlkm.ko",
	"besbev_dlkm.ko",
	"wsa883x_dlkm.ko",
	"cs40l26-i2c.ko",
	"snd-soc-cs40l26.ko",
	"mcu_mic_codec.ko",
	"machine_dlkm.ko",
}

// findMCUFirmwarePayloadOffset walks Google's 16-byte TLV container chunks
// (<4-byte ASCII magic><uint32 version><uint64 payload_size>, e.g. TKDB + MNFT)
// inside Pixel Watch 3 Cortex-M33 firmware bundles (mcu_luna_evt1_5.bin) and returns
// the exact byte offset of the raw ARMv8-M vector table payload expected by
// autobahn_frame_1032b.ko's download_firmware("<name> <offset>") sysfs interface.
func findMCUFirmwarePayloadOffset(path string) (uint64, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, nil, err
	}
	fileSize := uint64(st.Size())
	var off uint64
	var chunks []string
	var hdr [16]byte
	for i := 0; i < 16 && off+16 <= fileSize; i++ {
		if _, err := f.ReadAt(hdr[:], int64(off)); err != nil {
			break
		}
		isASCII := true
		for j := 0; j < 4; j++ {
			if hdr[j] < 'A' || hdr[j] > 'Z' {
				isASCII = false
				break
			}
		}
		if !isASCII {
			break
		}
		magic := string(hdr[0:4])
		ver := binary.LittleEndian.Uint32(hdr[4:8])
		sz := binary.LittleEndian.Uint64(hdr[8:16])
		if ver == 0 || ver > 16 || off+16+sz > fileSize {
			break
		}
		chunks = append(chunks, fmt.Sprintf("%s(v%d,%dB)", magic, ver, sz))
		off += 16 + sz
	}
	return off, chunks, nil
}

func runDiagH6Audio(out io.Writer, rt *osRuntime) error {
	if summary, err := mountStockVendorRO(); err != nil {
		fmt.Fprintf(out, "mount-vendor-ro warning: %v\n", err)
	} else {
		for _, l := range summary {
			fmt.Fprintln(out, l)
		}
	}
	if mMsg, err := mountStockModemRO(); err != nil {
		fmt.Fprintf(out, "mount-modem-ro note: %v\n", err)
	} else {
		fmt.Fprintln(out, mMsg)
	}
	linked, _ := refreshFirmwareSearchDir()
	fmt.Fprintf(out, "Firmware search dir /lib/firmware ready (%d new links)\n", linked)

	// Load SPI + Nanohub Autobahn BEFORE LPASS audio so mcu_mic_codec.ko can register
	// its nanohub listener (channel 16) and monaco-asoc-snd does not defer indefinitely.
	var errs []string
	baseWithMCU := append([]string{"spi-msm-geni.ko", "autobahn_frame_1032b.ko"}, stageH6ADSPBaseModules...)
	loaded, failed := loadVendorTargetsWithParams("/vendor_dlkm/lib/modules", baseWithMCU, nil, func(msg string) {
		errs = append(errs, msg)
	})
	fmt.Fprintf(out, "ADSP + Nanohub base modules: loaded=%d failed=%d\n", loaded, failed)
	for _, e := range errs {
		fmt.Fprintf(out, "  %s\n", e)
	}

	var logs *RingLog
	if rt != nil {
		logs = rt.logs
	}
	if pdInfo, pdErr := ensurePDMapperStarted(logs); pdErr != nil {
		fmt.Fprintf(out, "pd-mapper error: %v\n", pdErr)
	} else {
		fmt.Fprintln(out, pdInfo)
	}

	name, state, bErr := bootRemoteproc("adsp", "/sys/kernel/boot_adsp/boot", 8*time.Second)
	if bErr != nil {
		fmt.Fprintf(out, "ADSP remoteproc boot: %v (name=%s state=%s)\n", bErr, name, state)
	} else {
		fmt.Fprintf(out, "ADSP remoteproc ONLINE: name=%s state=%s\n", name, state)
	}
	time.Sleep(800 * time.Millisecond)

	errs = nil
	aLoaded, aFailed := loadVendorTargetsWithParams("/vendor_dlkm/lib/modules", stageH6AudioModules, nil, func(msg string) {
		errs = append(errs, msg)
	})
	fmt.Fprintf(out, "LPASS Audio modules: loaded=%d failed=%d\n", aLoaded, aFailed)
	for _, e := range errs {
		fmt.Fprintf(out, "  %s\n", e)
	}
	time.Sleep(1500 * time.Millisecond)

	if cards, err := os.ReadFile("/proc/asound/cards"); err == nil {
		fmt.Fprintf(out, "ALSA cards:\n%s\n", strings.TrimSpace(string(cards)))
	}
	if pcms, err := os.ReadFile("/proc/asound/pcm"); err == nil && strings.TrimSpace(string(pcms)) != "" {
		fmt.Fprintf(out, "ALSA pcm:\n%s\n", strings.TrimSpace(string(pcms)))
	}
	sndDevs := listDirNames("/dev/snd")
	fmt.Fprintf(out, "/dev/snd: %v\n", sndDevs)
	if rt != nil && rt.media != nil {
		backend := rt.media.RefreshAudioBackend()
		fmt.Fprintf(out, "MediaManager audio backend: %s\n", backend)
	}
	if svcs, qErr := qrtrDiscoverServices(1500 * time.Millisecond); qErr == nil {
		fmt.Fprintf(out, "QRTR QMI services (%d):\n", len(svcs))
		for _, s := range svcs {
			fmt.Fprintf(out, "  svc=%-4d inst=%-4d node=%d port=%-5d %s\n", s.Service, s.Instance, s.Node, s.Port, s.Name)
		}
	} else {
		fmt.Fprintf(out, "QRTR lookup: %v\n", qErr)
	}
	return nil
}

func runDiagH5Sensors(out io.Writer, args []string, rt *osRuntime) error {
	streamSSC := false
	mcuFwArg := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--stream":
			streamSSC = true
		case "--mcu-fw":
			if i+1 < len(args) {
				mcuFwArg = args[i+1]
				i++
			}
		}
	}
	if summary, err := mountStockVendorRO(); err != nil {
		fmt.Fprintf(out, "mount-vendor-ro warning: %v\n", err)
	} else {
		for _, l := range summary {
			fmt.Fprintln(out, l)
		}
	}
	// Mount Google's ambient APEX strictly read-only FIRST so /lib/firmware/mcu_luna_evt1_5.bin
	// is ready before autobahn_frame_1032b.ko probes SPI1 and starts its MCU download thread!
	if apexMnt, bins, aErr := mountAmbientApexRO(); aErr != nil {
		fmt.Fprintf(out, "ambient-apex mount note: %v\n", aErr)
	} else {
		fmt.Fprintf(out, "ambient-apex mounted RO at %s (%d firmware/mcu files)\n", apexMnt, len(bins))
		for _, b := range bins {
			fmt.Fprintf(out, "  fw: %s\n", b)
		}
	}
	if mMsg, err := mountStockModemRO(); err != nil {
		fmt.Fprintf(out, "mount-modem-ro note: %v\n", err)
	} else {
		fmt.Fprintln(out, mMsg)
	}
	linked, _ := refreshFirmwareSearchDir()
	fmt.Fprintf(out, "Firmware search dir /lib/firmware ready (%d new links)\n", linked)

	// The SPI GENI driver requests its GPI DMA channels at probe time.
	// Load the provider before SPI even when display bring-up was skipped.
	var errs []string
	targets := append([]string{"msm_gpi.ko", "spi-msm-geni.ko", "autobahn_frame_1032b.ko", "qti_qmi_sensor.ko"}, stageH6ADSPBaseModules...)
	loaded, failed := loadVendorTargetsWithParams("/vendor_dlkm/lib/modules", targets, nil, func(msg string) {
		errs = append(errs, msg)
	})
	fmt.Fprintf(out, "Stage H5 sensor/MCU modules: loaded=%d failed=%d\n", loaded, failed)
	for _, e := range errs {
		fmt.Fprintf(out, "  %s\n", e)
	}

	fwName := readAttribute("/sys/devices/virtual/nanohub/nanohub_comms", "firmware_name")
	fmt.Fprintf(out, "Nanohub MCU nodes: %v\n", listMatchingNames("/dev", "nanohub"))
	fmt.Fprintf(out, "Nanohub requested firmware_name: %s\n", nonEmpty(fwName, "none"))
	if fwName != "" {
		fwPath := filepath.Join("/lib/firmware", fwName)
		if st, err := os.Stat(fwPath); err == nil {
			payloadOff, chunks, pErr := findMCUFirmwarePayloadOffset(fwPath)
			if pErr == nil && payloadOff > 0 {
				fmt.Fprintf(out, "FOUND %s (%d bytes, chunks=%v, Cortex-M33 payload_offset=%d)\n", fwPath, st.Size(), chunks, payloadOff)
			} else {
				fmt.Fprintf(out, "FOUND %s (%d bytes)\n", fwPath, st.Size())
			}
			if mcuFwArg == "auto" {
				if payloadOff > 0 {
					mcuFwArg = fmt.Sprintf("%s %d\n", fwName, payloadOff)
				} else {
					mcuFwArg = fwName + "\n"
				}
			}
		} else {
			fmt.Fprintf(out, "Note: %s not found yet (%v)\n", fwPath, err)
		}
	}
	if mcuFwArg != "" {
		fmt.Fprintf(out, "Writing %q to /sys/devices/virtual/nanohub/nanohub_comms/download_firmware (25s timeout)...\n", strings.TrimSpace(mcuFwArg))
		done := make(chan error, 1)
		go func(payload string) {
			done <- os.WriteFile("/sys/devices/virtual/nanohub/nanohub_comms/download_firmware", []byte(payload), 0o644)
		}(mcuFwArg)
		select {
		case wErr := <-done:
			if wErr != nil {
				fmt.Fprintf(out, "  download_firmware(%q) err: %v\n", strings.TrimSpace(mcuFwArg), wErr)
			} else {
				fmt.Fprintf(out, "  download_firmware(%q) OK! Waiting 2s for Cortex-M33 Autobahn LLC...\n", strings.TrimSpace(mcuFwArg))
				time.Sleep(2 * time.Second)
				if rt != nil && rt.sensors != nil {
					// Pixel Watch 3 Cortex-M33 MCU owns PPG HR, step counter, ALS, IMU, baro, and compass.
					mcuMask := sensorFeatureHR | sensorFeatureSteps | sensorFeatureAutoBright |
						sensorFeatureIMU | sensorFeatureBaro | sensorFeatureMag
					rt.sensors.RegisterHardwareCapabilities(mcuMask, "nanohub:cortex-m33")
				}
			}
		case <-time.After(25 * time.Second):
			fmt.Fprintf(out, "  download_firmware(%q) still running after 25s (detached)\n", strings.TrimSpace(mcuFwArg))
		}
	}

	var logs *RingLog
	if rt != nil {
		logs = rt.logs
	}
	if pdInfo, pdErr := ensurePDMapperStarted(logs); pdErr != nil {
		fmt.Fprintf(out, "pd-mapper error: %v\n", pdErr)
	} else {
		fmt.Fprintln(out, pdInfo)
	}

	// Ensure ADSP is booted for Qualcomm SSC sensors.
	if name, state, bErr := bootRemoteproc("adsp", "/sys/kernel/boot_adsp/boot", 8*time.Second); bErr != nil {
		fmt.Fprintf(out, "ADSP remoteproc: %v (name=%s state=%s)\n", bErr, name, state)
	} else {
		fmt.Fprintf(out, "ADSP remoteproc ONLINE: name=%s state=%s\n", name, state)
	}
	time.Sleep(1 * time.Second)

	if svcs, qErr := qrtrDiscoverServices(1500 * time.Millisecond); qErr == nil {
		fmt.Fprintf(out, "QRTR QMI services (%d):\n", len(svcs))
		var sscSvc *QRTRService
		for i := range svcs {
			s := svcs[i]
			fmt.Fprintf(out, "  svc=%-4d inst=%-4d node=%d port=%-5d %s\n", s.Service, s.Instance, s.Node, s.Port, s.Name)
			if s.Service == qmiSvcSNSClient && sscSvc == nil {
				sscSvc = &svcs[i]
			}
		}
		if sscSvc != nil {
			fmt.Fprintf(out, "Querying live ADSP QMI_SNS_CLIENT_SVC (node=%d port=%d stream=%v)...\n", sscSvc.Node, sscSvc.Port, streamSSC)
			if discovered, samples, sErr := querySSCSensors(*sscSvc, defaultSSCProbeTypes(), streamSSC, out, rt); sErr != nil {
				fmt.Fprintf(out, "SSC query error: %v\n", sErr)
			} else {
				fmt.Fprintf(out, "SSC live samples captured: %d\n", len(samples))
				if rt != nil && rt.sensors != nil && len(discovered) > 0 {
					var sscMask byte
					for dt := range discovered {
						switch strings.ToLower(dt) {
						case "accel", "gyro", "wrist_tilt_gesture", "device_orient":
							sscMask |= sensorFeatureIMU
						case "pressure":
							sscMask |= sensorFeatureBaro
						case "mag":
							sscMask |= sensorFeatureMag
						case "ambient_light":
							sscMask |= sensorFeatureAutoBright
						case "heart_rate", "ppg":
							sscMask |= sensorFeatureHR
						case "step_counter", "pedometer":
							sscMask |= sensorFeatureSteps
						}
					}
					if sscMask != 0 {
						rt.sensors.RegisterHardwareCapabilities(sscMask, "adsp:qmi-ssc")
					}
				}
			}
		}
	} else {
		fmt.Fprintf(out, "QRTR lookup: %v\n", qErr)
	}

	// Report live IIO devices.
	iioDevs := listDirNames("/sys/bus/iio/devices")
	fmt.Fprintf(out, "IIO devices (%d):\n", len(iioDevs))
	for _, d := range iioDevs {
		fmt.Fprintf(out, "  %s: %s\n", d, readAttribute(filepath.Join("/sys/bus/iio/devices", d), "name"))
	}
	return nil
}

// runDiagModStrings scans a read-only kernel module for printable strings matching a keyword.
func runDiagModStrings(out io.Writer, args []string) error {
	if len(args) < 2 {
		return errors.New("usage: diag modstrings <module.ko> <substr>")
	}
	modPath := args[0]
	if !strings.HasPrefix(modPath, "/") {
		modPath = filepath.Join("/vendor_dlkm/lib/modules", modPath)
	}
	raw, err := os.ReadFile(modPath)
	if err != nil {
		return err
	}
	needle := strings.ToLower(args[1])
	var cur []byte
	count := 0
	flush := func() {
		if len(cur) >= 4 {
			s := string(cur)
			if strings.Contains(strings.ToLower(s), needle) {
				fmt.Fprintln(out, s)
				count++
			}
		}
		cur = cur[:0]
	}
	for _, b := range raw {
		if b >= 32 && b < 127 {
			cur = append(cur, b)
		} else {
			flush()
			if count >= 60 {
				break
			}
		}
	}
	flush()
	if count == 0 {
		fmt.Fprintf(out, "no strings matching %q in %s\n", args[1], modPath)
	}
	return nil
}

func runDiagH6GNSS(out io.Writer, args []string, rt *osRuntime) error {
	dur := 6 * time.Second
	force := false
	for _, a := range args {
		if a == "--force" {
			force = true
			continue
		}
		if sec, err := strconv.Atoi(a); err == nil && sec >= 1 && sec <= 1800 {
			dur = time.Duration(sec) * time.Second
		}
	}
	if !force && rt != nil && rt.sensors != nil && !rt.sensors.IsFeatureEnabled(sensorFeatureGNSS) {
		fmt.Fprintln(out, "GNSS is currently disabled by user sensor toggle (enable via companion app or `sensors set gnss on`, or pass --force).")
		return nil
	}
	if summary, err := mountStockVendorRO(); err != nil {
		fmt.Fprintf(out, "mount-vendor-ro warning: %v\n", err)
	} else {
		for _, l := range summary {
			fmt.Fprintln(out, l)
		}
	}
	if mMsg, err := mountStockModemRO(); err != nil {
		fmt.Fprintf(out, "mount-modem-ro note: %v\n", err)
	} else {
		fmt.Fprintln(out, mMsg)
	}
	linked, _ := refreshFirmwareSearchDir()
	fmt.Fprintf(out, "Firmware search dir /lib/firmware ready (%d new links)\n", linked)
	fmt.Fprintf(out, "/vendor/firmware_mnt/image entries: %d\n", len(listDirNames("/vendor/firmware_mnt/image")))

	var errs []string
	gnssMods := append([]string{"msm_sharedmem.ko", "msm_memshare.ko"}, stageH6ADSPBaseModules...)
	loaded, failed := loadVendorTargetsWithParams("/vendor_dlkm/lib/modules", gnssMods, nil, func(msg string) {
		errs = append(errs, msg)
	})
	fmt.Fprintf(out, "Remoteproc/QRTR/RMTFS modules: loaded=%d failed=%d\n", loaded, failed)
	for _, e := range errs {
		fmt.Fprintf(out, "  %s\n", e)
	}

	var logs *RingLog
	if rt != nil {
		logs = rt.logs
	}
	if pdInfo, pdErr := ensurePDMapperStarted(logs); pdErr != nil {
		fmt.Fprintf(out, "pd-mapper error: %v\n", pdErr)
	} else {
		fmt.Fprintln(out, pdInfo)
	}
	if rmtInfo, rmtErr := ensureRMTFSStarted(logs); rmtErr != nil {
		fmt.Fprintf(out, "rmtfs-ro note: %v\n", rmtErr)
	} else {
		fmt.Fprintln(out, rmtInfo)
	}

	// Boot MSS remoteproc strictly for standalone GNSS QMI LOC (no cellular WWAN).
	name, state, bErr := bootRemoteproc("mss", "", 8*time.Second)
	if bErr != nil {
		fmt.Fprintf(out, "MSS/GNSS remoteproc boot: %v (name=%s state=%s)\n", bErr, name, state)
	} else {
		fmt.Fprintf(out, "MSS/GNSS remoteproc ONLINE: name=%s state=%s (cellular WWAN disabled)\n", name, state)
	}

	// Poll QRTR up to 4s for MSS to finish bringing up QMI_LOC (service 16) via rmtfs-ro.
	var svcs []QRTRService
	var locSvc *QRTRService
	var qErr error
	waitDead := time.Now().Add(4 * time.Second)
	for {
		svcs, qErr = qrtrDiscoverServices(1000 * time.Millisecond)
		if qErr == nil {
			for i := range svcs {
				if svcs[i].Service == qmiSvcLOC {
					locSvc = &svcs[i]
					break
				}
			}
		}
		if locSvc != nil || time.Now().After(waitDead) {
			break
		}
		time.Sleep(350 * time.Millisecond)
	}
	if qErr != nil {
		fmt.Fprintf(out, "QRTR lookup failed: %v\n", qErr)
		return nil
	}
	fmt.Fprintf(out, "QRTR QMI services (%d):\n", len(svcs))
	for i := range svcs {
		s := svcs[i]
		fmt.Fprintf(out, "  svc=%-4d inst=%-4d node=%d port=%-5d %s\n", s.Service, s.Instance, s.Node, s.Port, s.Name)
	}
	if locSvc == nil {
		fmt.Fprintln(out, "QMI_LOC (service 16) not advertised on QRTR yet.")
		return nil
	}
	// Query QMI_DMS operating mode (svc=2). When MSS boots in PERSISTENT_LOW_POWER (5)
	// on Wi-Fi-only sol (zero cellular SIM/WWAN), transition DMS to ONLINE (0) strictly
	// in RAM (rmtfs-ro guarantees zero eMMC NV writes) so the GNSS RF front-end powers up.
	for i := range svcs {
		if svcs[i].Service == 2 {
			if dmsFD, _, dErr := qrtrOpenSocket(); dErr == nil {
				dmsDst := sockaddrQRTR{Family: afQIPCRTR, Node: svcs[i].Node, Port: svcs[i].Port}
				_ = qrtrSendTo(dmsFD, dmsDst, buildQMIMessage(0x00, 1, qmiDMSGetOpModeReq, nil))
				dbuf := make([]byte, 512)
				curMode := byte(255)
				if dn, _, rErr := qrtrRecvFrom(dmsFD, dbuf, 400*time.Millisecond); rErr == nil {
					if _, _, _, dtlvs, pErr := parseQMIMessage(dbuf[:dn]); pErr == nil {
						if mode, ok := dtlvs[0x01]; ok && len(mode) >= 1 {
							curMode = mode[0]
							fmt.Fprintf(out, "QMI_DMS operating_mode=%d (0=ONLINE, 1=LPM, 5=PERSISTENT_LPM)\n", curMode)
						}
					}
				}
				if curMode != 0 {
					_ = qrtrSendTo(dmsFD, dmsDst, buildQMIMessage(0x00, 2, qmiDMSSetOpModeReq, []qmiTLV{{Type: 0x01, Value: []byte{0}}}))
					if dn, _, rErr := qrtrRecvFrom(dmsFD, dbuf, 600*time.Millisecond); rErr == nil {
						if _, _, _, dtlvs, pErr := parseQMIMessage(dbuf[:dn]); pErr == nil {
							res, code, _ := parseQMILocResult(dtlvs)
							fmt.Fprintf(out, "QMI_DMS SET_OPERATING_MODE(ONLINE) -> result=%d err=%d (RAM-only via rmtfs-ro, cellular WWAN disabled)\n", res, code)
						}
					}
					time.Sleep(300 * time.Millisecond)
					_ = qrtrSendTo(dmsFD, dmsDst, buildQMIMessage(0x00, 3, qmiDMSGetOpModeReq, nil))
					if dn, _, rErr := qrtrRecvFrom(dmsFD, dbuf, 400*time.Millisecond); rErr == nil {
						if _, _, _, dtlvs, pErr := parseQMIMessage(dbuf[:dn]); pErr == nil {
							if mode, ok := dtlvs[0x01]; ok && len(mode) >= 1 {
								fmt.Fprintf(out, "QMI_DMS post-set operating_mode=%d\n", mode[0])
							}
						}
					}
				}
				_ = syscall.Close(dmsFD)
			}
			break
		}
	}
	if rt != nil && rt.sensors != nil {
		rt.sensors.RegisterHardwareCapabilities(sensorFeatureGNSS, "mss:qmi-loc")
	}
	fmt.Fprintf(out, "Starting live QMI_LOC GNSS session for %s (node=%d port=%d)...\n", dur, locSvc.Node, locSvc.Port)
	rep, err := runQMILocSession(*locSvc, dur, out, rt)
	if err != nil {
		return fmt.Errorf("QMI_LOC session: %w", err)
	}
	fmt.Fprintf(out, "GNSS summary: fix=%v sats=%d lat=%.6f lon=%.6f alt=%.1fm\n",
		rep.HasFix, rep.Satellites, rep.Latitude, rep.Longitude, rep.AltitudeM)
	return nil
}

func runDiagQRTR(out io.Writer) error {
	svcs, err := qrtrDiscoverServices(1500 * time.Millisecond)
	if err != nil {
		return err
	}
	if len(svcs) == 0 {
		fmt.Fprintln(out, "QRTR: no QMI services advertised.")
		return nil
	}
	fmt.Fprintf(out, "QRTR QMI services (%d):\n", len(svcs))
	for _, s := range svcs {
		fmt.Fprintf(out, "  svc=%-4d inst=%-4d node=%d port=%-5d %s\n", s.Service, s.Instance, s.Node, s.Port, s.Name)
	}
	return nil
}

// runDiagNanohubProbe safely inspects Pixel Watch 3 Cortex-M33 Nanohub sysfs state
// and performs bounded non-blocking reads from /dev/nanohub* endpoints.
func runDiagNanohubProbe(out io.Writer, args []string, rt *osRuntime) error {
	commsDir := "/sys/devices/virtual/nanohub/nanohub_comms"
	entries, err := os.ReadDir(commsDir)
	if err != nil {
		fmt.Fprintf(out, "Nanohub sysfs %s unavailable: %v\n", commsDir, err)
	} else {
		fmt.Fprintf(out, "Nanohub sysfs (%s):\n", commsDir)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, sErr := e.Info()
			if sErr != nil {
				continue
			}
			mode := info.Mode().Perm()
			if mode&0o444 == 0 {
				fmt.Fprintf(out, "  %-28s mode=%04o (write-only)\n", e.Name(), mode)
				continue
			}
			// Never read potentially side-effecting nodes blindly; skip known triggers.
			name := e.Name()
			if strings.Contains(name, "reset") || strings.Contains(name, "download") || strings.Contains(name, "erase") {
				fmt.Fprintf(out, "  %-28s mode=%04o (skipped trigger)\n", name, mode)
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(commsDir, name))
			if rErr != nil {
				fmt.Fprintf(out, "  %-28s mode=%04o err=%v\n", name, mode, rErr)
				continue
			}
			val := strings.TrimSpace(string(raw))
			if len(val) > 96 {
				val = val[:96] + "..."
			}
			fmt.Fprintf(out, "  %-28s mode=%04o val=%q\n", name, mode, val)
		}
	}

	// Optional safe time_sync write when --time-sync is passed.
	for _, a := range args {
		if a == "--time-sync" {
			ts := fmt.Sprintf("%d\n", time.Now().UnixNano())
			if wErr := os.WriteFile(filepath.Join(commsDir, "time_sync"), []byte(ts), 0o644); wErr != nil {
				fmt.Fprintf(out, "time_sync write err: %v\n", wErr)
			} else {
				fmt.Fprintf(out, "time_sync written: %s", ts)
			}
		}
	}

	nodes := listMatchingNames("/dev", "nanohub")
	fmt.Fprintf(out, "Nanohub /dev nodes (%d): %v\n", len(nodes), nodes)
	for _, path := range nodes {
		if !strings.HasPrefix(path, "/") {
			path = filepath.Join("/dev", path)
		}
		type probeRes struct {
			packets [][]byte
			err     error
		}
		ch := make(chan probeRes, 1)
		go func(p string) {
			fd, oErr := syscall.Open(p, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
			if oErr != nil {
				ch <- probeRes{err: oErr}
				return
			}
			defer syscall.Close(fd)
			// autobahn_frame_1032b.ko nanohub_adapter_read enforces 1 <= count <= 255
			// (uint8 datagram length); larger reads return -EINVAL.
			buf := make([]byte, 255)
			var pkts [][]byte
			end := time.Now().Add(250 * time.Millisecond)
			for len(pkts) < 6 && time.Now().Before(end) {
				n, rErr := syscall.Read(fd, buf)
				if rErr != nil {
					if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
						if len(pkts) > 0 {
							break
						}
						time.Sleep(35 * time.Millisecond)
						continue
					}
					ch <- probeRes{packets: pkts, err: rErr}
					return
				}
				if n > 0 {
					cp := make([]byte, n)
					copy(cp, buf[:n])
					pkts = append(pkts, cp)
				}
			}
			ch <- probeRes{packets: pkts}
		}(path)
		select {
		case res := <-ch:
			if res.err != nil && len(res.packets) == 0 {
				fmt.Fprintf(out, "  %-28s read: %v\n", path, res.err)
			} else if len(res.packets) == 0 {
				fmt.Fprintf(out, "  %-28s open OK (no pending datagrams within 250ms)\n", path)
			} else {
				fmt.Fprintf(out, "  %-28s LIVE %d datagram(s):\n", path, len(res.packets))
				for i, pkt := range res.packets {
					preview := make([]byte, 0, len(pkt))
					for _, b := range pkt {
						if b >= 32 && b < 127 {
							preview = append(preview, b)
						} else {
							preview = append(preview, '.')
						}
					}
					hexLen := len(pkt)
					if hexLen > 32 {
						hexLen = 32
					}
					fmt.Fprintf(out, "    [%d] %dB hex=%x txt=%q\n", i, len(pkt), pkt[:hexLen], string(preview))
				}
			}
		case <-time.After(550 * time.Millisecond):
			fmt.Fprintf(out, "  %-28s read: timed out (blocking node)\n", path)
		}
	}
	if rt != nil && rt.sensors != nil {
		snap := rt.sensors.Snapshot()
		fmt.Fprintf(out, "SensorManager state: supported=0x%02x (%s) enabled=0x%02x (%s)\n",
			snap.SupportedMask, formatSensorFeatureMask(snap.SupportedMask),
			snap.EnabledMask, formatSensorFeatureMask(snap.EnabledMask))
	}
	return nil
}

// runDiagAudioPCM probes /dev/snd/pcmC0D0p via Linux ALSA PCM ioctls
// (SNDRV_PCM_IOCTL_PVERSION + SNDRV_PCM_IOCTL_INFO) and reports live soundcard PCM details.
func runDiagAudioPCM(out io.Writer, args []string) error {
	devPath := "/dev/snd/pcmC0D0p"
	if len(args) >= 1 && strings.HasPrefix(args[0], "/dev/snd/") {
		devPath = args[0]
	}
	fd, err := syscall.Open(devPath, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", devPath, err)
	}
	defer syscall.Close(fd)

	const (
		sndrvPCMIoctlPVersion = uintptr(0x80044100) // _IOR('A', 0x00, int)
		sndrvPCMIoctlInfo     = uintptr(0x81204101) // _IOR('A', 0x01, struct snd_pcm_info)
	)
	var pver int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlPVersion, uintptr(unsafe.Pointer(&pver))); errno != 0 {
		return fmt.Errorf("SNDRV_PCM_IOCTL_PVERSION(%s): %w", devPath, errno)
	}
	var info [288]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlInfo, uintptr(unsafe.Pointer(&info[0]))); errno != 0 {
		return fmt.Errorf("SNDRV_PCM_IOCTL_INFO(%s): %w", devPath, errno)
	}
	devIdx := binary.LittleEndian.Uint32(info[0:4])
	subdev := binary.LittleEndian.Uint32(info[4:8])
	stream := binary.LittleEndian.Uint32(info[8:12])
	card := binary.LittleEndian.Uint32(info[12:16])
	cstr := func(b []byte) string {
		if i := strings.IndexByte(string(b), 0); i >= 0 {
			return string(b[:i])
		}
		return string(b)
	}
	id := cstr(info[16:80])
	name := cstr(info[80:160])
	subname := cstr(info[160:192])
	fmt.Fprintf(out, "ALSA PCM %s OPEN OK: protocol=%d.%d.%d card=%d dev=%d subdev=%d stream=%d id=%q name=%q subname=%q\n",
		devPath, (pver>>16)&0xff, (pver>>8)&0xff, pver&0xff, card, devIdx, subdev, stream, id, name, subname)
	return nil
}
