//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	usfRequest = 1
	usfReply   = 2
	usfFrag    = 3
	usfCompact = 9

	usfEcho          = 1
	usfGetServer     = 3
	usfSensorInfo    = 4
	usfSensorList    = 5
	usfStartSampling = 8
	usfStopSampling  = 9
	usfRegistrySet   = 22
	usfRegistryLoad  = 24
)

// This UUID is present in the stock Watch 3 libusf and the Pixel USF protocol.
var usfSensorManagerUUID = [16]byte{0x6b, 0x31, 0xcb, 0xf0, 0x74, 0x4a, 0x14, 0xa1, 0xd4, 0xe8, 0xae, 0x8a, 0x3e, 0x09, 0xfc, 0x4d}
var usfRegistryUUID = [16]byte{0xd7, 0x6a, 0x14, 0xcc, 0x26, 0x4d, 0xee, 0xa1, 0xc6, 0x40, 0x6f, 0x8b, 0x46, 0x16, 0x82, 0xc0}

// usfTable lays out the small FlatBuffer tables used by the USF host protocol.
// Each field is a uint32 unless vectorSlot points to a trailing byte vector.
func usfTable(fields []uint32, vectorSlot int, vector []byte) []byte {
	vtableSize := 4 + 2*len(fields)
	tableOffset := (4 + vtableSize + 3) &^ 3
	tableSize := 4 + 4*len(fields)
	raw := make([]byte, tableOffset+tableSize)
	binary.LittleEndian.PutUint32(raw, uint32(tableOffset))
	binary.LittleEndian.PutUint16(raw[4:], uint16(vtableSize))
	binary.LittleEndian.PutUint16(raw[6:], uint16(tableSize))
	binary.LittleEndian.PutUint32(raw[tableOffset:], uint32(tableOffset-4))
	for i, value := range fields {
		fieldOffset := 4 + 4*i
		binary.LittleEndian.PutUint16(raw[8+2*i:], uint16(fieldOffset))
		if i == vectorSlot {
			value = uint32(tableSize - fieldOffset)
		}
		binary.LittleEndian.PutUint32(raw[tableOffset+fieldOffset:], value)
	}
	if vectorSlot >= 0 {
		raw = binary.LittleEndian.AppendUint32(raw, uint32(len(vector)))
		raw = append(raw, vector...)
	}
	return raw
}

func usfField(raw []byte, slot int) int {
	if len(raw) < 8 {
		return -1
	}
	t := int(binary.LittleEndian.Uint32(raw))
	if t < 4 || t > len(raw)-4 {
		return -1
	}
	v := t - int(int32(binary.LittleEndian.Uint32(raw[t:])))
	if v < 4 || v > len(raw)-4 {
		return -1
	}
	vsize := int(binary.LittleEndian.Uint16(raw[v:]))
	tsize := int(binary.LittleEndian.Uint16(raw[v+2:]))
	entry := 4 + 2*slot
	if vsize > len(raw)-v || tsize > len(raw)-t || entry+2 > vsize {
		return -1
	}
	off := int(binary.LittleEndian.Uint16(raw[v+entry:]))
	if off < 4 || off > tsize-4 {
		return -1
	}
	return t + off
}

func usfUint32(raw []byte, slot int) uint32 {
	if pos := usfField(raw, slot); pos >= 0 {
		return binary.LittleEndian.Uint32(raw[pos:])
	}
	return 0
}

func usfVector(raw []byte, slot, width int) []byte {
	pos := usfField(raw, slot)
	if pos < 0 {
		return nil
	}
	offset := int(binary.LittleEndian.Uint32(raw[pos:]))
	if offset < 4 || offset > len(raw)-pos-4 {
		return nil
	}
	pos += offset
	count := int(binary.LittleEndian.Uint32(raw[pos:]))
	pos += 4
	if count > (len(raw)-pos)/width {
		return nil
	}
	return raw[pos : pos+count*width]
}

type nanohubUSF struct {
	fd         int
	nextID     uint32
	nextFragID uint32
	frag       []byte
	offset     int
	// keepSamples queues sample frames that arrive while request waits for
	// its reply, so a long-lived session does not lose them; receive
	// returns them first.
	keepSamples bool
	pending     [][]byte
	// onChre, when set, gets the CHRE messages of the hub's nanoapp runtime
	// that arrive at any time, also while request waits for its reply.
	onChre func([]byte)
}

const usfMaxPending = 512

func usfBuildFragments(fragID uint32, msg []byte) [][]byte {
	if len(msg) <= nanohubDatagram {
		return [][]byte{msg}
	}
	// Outer usfTable (28B) + inner usfFrag table (40B) = 68B overhead; 180B payload <= 248B <= 255B.
	const maxChunk = 180
	var frames [][]byte
	for off := 0; off < len(msg); off += maxChunk {
		end := min(off+maxChunk, len(msg))
		inner := usfTable([]uint32{fragID, uint32(len(msg)), uint32(off), 0}, 3, msg[off:end])
		frames = append(frames, usfTable([]uint32{usfFrag, 0}, 1, inner))
	}
	return frames
}

func (u *nanohubUSF) writeDatagram(frame []byte, deadline time.Time) error {
	if len(frame) > nanohubDatagram {
		return errors.New("USF frame exceeds Nanohub datagram size")
	}
	for {
		n, err := syscall.Write(u.fd, frame)
		if (err == syscall.EINTR || err == syscall.EAGAIN) && time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
			continue
		}
		if err != nil {
			return err
		}
		if n != len(frame) {
			return io.ErrShortWrite
		}
		return nil
	}
}

func (u *nanohubUSF) receive(deadline time.Time) (uint32, []byte, error) {
	if len(u.pending) > 0 {
		p := u.pending[0]
		u.pending = u.pending[1:]
		return usfCompact, p, nil
	}
	return u.receiveRaw(deadline)
}

// receiveRaw reads the transport only, bypassing the pending queue.
func (u *nanohubUSF) receiveRaw(deadline time.Time) (uint32, []byte, error) {
	var raw [nanohubDatagram]byte
	for time.Now().Before(deadline) {
		n, err := syscall.Read(u.fd, raw[:])
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN || n == 0 && err == nil {
			time.Sleep(15 * time.Millisecond)
			continue
		}
		if err != nil {
			return 0, nil, err
		}
		msg := raw[:n]
		kind := usfUint32(msg, 0)
		payload := usfVector(msg, 1, 1)
		if kind == usfFrag {
			total := int(usfUint32(payload, 1))
			offset := int(usfUint32(payload, 2))
			part := usfVector(payload, 3, 1)
			if total <= nanohubDatagram || total > 64*1024 || len(part) == 0 || offset > total-len(part) {
				u.frag, u.offset = nil, 0
				continue
			}
			if offset == 0 {
				u.frag, u.offset = make([]byte, total), 0
			}
			if offset != u.offset || len(u.frag) != total {
				u.frag, u.offset = nil, 0
				continue
			}
			copy(u.frag[offset:], part)
			u.offset += len(part)
			if u.offset != total {
				continue
			}
			msg, u.frag, u.offset = u.frag, nil, 0
			kind, payload = usfUint32(msg, 0), usfVector(msg, 1, 1)
		}
		if kind != 0 && payload != nil {
			if kind != usfRequest && kind != usfReply && kind != usfCompact && u.onChre != nil {
				u.onChre(payload)
			}
			return kind, payload, nil
		}
	}
	return 0, nil, syscall.ETIMEDOUT
}

func (u *nanohubUSF) request(messageID, handle uint32, payload []byte) ([]byte, error) {
	return u.requestWithin(messageID, handle, payload, usfRequestTimeout)
}

// usfRequestTimeout is how long a request waits for the hub's answer.
const usfRequestTimeout = 2500 * time.Millisecond

// requestWithin is request with its own limit on the wait for the reply.
func (u *nanohubUSF) requestWithin(messageID, handle uint32, payload []byte, wait time.Duration) ([]byte, error) {
	u.nextID++
	slot := -1
	fields := []uint32{messageID, u.nextID, handle}
	if payload != nil {
		slot = len(fields)
		fields = append(fields, 0)
	}
	req := usfTable([]uint32{usfRequest, 0}, 1, usfTable(fields, slot, payload))
	deadline := time.Now().Add(wait)
	var frames [][]byte
	if len(req) <= nanohubDatagram {
		frames = [][]byte{req}
	} else {
		u.nextFragID++
		frames = usfBuildFragments(u.nextFragID, req)
	}
	for _, frame := range frames {
		if err := u.writeDatagram(frame, deadline); err != nil {
			return nil, fmt.Errorf("send USF request %d: %w", messageID, err)
		}
	}
	for {
		kind, message, err := u.receiveRaw(deadline)
		if err != nil {
			return nil, fmt.Errorf("USF request %d: %w", messageID, err)
		}
		if kind != usfReply || usfUint32(message, 0) != messageID || usfUint32(message, 1) != u.nextID {
			if kind == usfCompact && u.keepSamples && len(u.pending) < usfMaxPending {
				u.pending = append(u.pending, message)
			}
			continue
		}
		if status := usfUint32(message, 2); status != 0 {
			return nil, fmt.Errorf("USF request %d rejected with status %d", messageID, status)
		}
		return usfVector(message, 3, 1), nil
	}
}

func usfLinkVector(raw []byte, slot, count int) []byte {
	raw = append(raw, make([]byte, -len(raw)&3)...)
	field := usfField(raw, slot)
	binary.LittleEndian.PutUint32(raw[field:], uint32(len(raw)-field))
	return binary.LittleEndian.AppendUint32(raw, uint32(count))
}

func usfLoadedProperty() []byte {
	prop := usfTable([]uint32{0, 0}, 0, []byte("loaded\x00"))
	prop = append(usfLinkVector(prop, 1, 2), '1', 0)
	root := usfTable([]uint32{0, 0}, 0, []byte("/\x00"))
	root = usfLinkVector(root, 1, 1)
	root = binary.LittleEndian.AppendUint32(root, 4+binary.LittleEndian.Uint32(prop))
	return append(root, prop...)
}

func (u *nanohubUSF) getServer(uuid [16]byte) (uint32, error) {
	reply, err := u.request(usfGetServer, 1, usfTable([]uint32{0}, 0, uuid[:]))
	if err != nil {
		return 0, err
	}
	handle := usfUint32(reply, 0)
	if handle == 0 {
		return 0, errors.New("USF service returned no handle")
	}
	return handle, nil
}

func collectUSFRegistryFiles(roots []string) []string {
	var files []string
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".reg") {
				files = append(files, path)
			}
			return nil
		})
	}
	sort.Strings(files)
	return files
}

func (u *nanohubUSF) loadStockRegistry(out io.Writer) error {
	if msg, err := mountStockPersistRO(); err != nil {
		fmt.Fprintf(out, "persist RO mount note: %v\n", err)
	} else {
		fmt.Fprintln(out, msg)
	}
	handle, err := u.getServer(usfRegistryUUID)
	if err != nil {
		return err
	}
	roots := []string{
		"/vendor/etc/sensors/registry",
		"/mnt/vendor/persist/sensors/registry",
	}
	regFiles := collectUSFRegistryFiles(roots)
	if len(regFiles) == 0 {
		return errors.New("no stock USF .reg files found under /vendor/etc/sensors/registry or /mnt/vendor/persist/sensors/registry")
	}
	loadedCount := 0
	for _, path := range regFiles {
		script, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(out, "USF skip registry %s: %v\n", path, err)
			continue
		}
		if len(bytes.TrimSpace(script)) == 0 {
			continue
		}
		if _, err := u.request(usfRegistryLoad, handle, usfTable([]uint32{0, 0, 0}, 0, append(script, 0))); err != nil {
			fmt.Fprintf(out, "USF registry load %s (%dB) warn: %v\n", path, len(script), err)
			continue
		}
		loadedCount++
		fmt.Fprintf(out, "USF loaded stock registry %s (%dB) into MCU\n", path, len(script))
	}
	if loadedCount == 0 {
		return errors.New("failed to load any stock USF registry files into MCU")
	}
	if _, err := u.request(usfRegistrySet, handle, usfLoadedProperty()); err != nil {
		return fmt.Errorf("mark MCU registry loaded: %w", err)
	}
	fmt.Fprintf(out, "USF registry marked loaded (%d files)\n", loadedCount)
	return nil
}

func usfStartSamplingPayload(mode uint32, client uint64) []byte {
	return usfStartSamplingPayloadExtra(mode, client, -1, 0)
}

// usfStartSamplingPayloadExtra is the StartSampling request with one more
// 64-bit field in flatbuffer slot extraSlot (none if negative). The stock
// request has slots for mode (0), period (1), client (10) and a flag (15);
// the others are being probed (diag usf-batch).
func usfStartSamplingPayloadExtra(mode uint32, client uint64, extraSlot int, extra int64) []byte {
	return usfStartSamplingPayloadPeriod(mode, time.Second, client, extraSlot, extra)
}

// usfStartSamplingPayloadPeriod is usfStartSamplingPayloadExtra with the
// sampling period (slot 1) given; the stock request asks for one second.
func usfStartSamplingPayloadPeriod(mode uint32, period time.Duration, client uint64, extraSlot int, extra int64) []byte {
	const vtableSize, tableOffset = 38, 48
	tableSize := 32
	flagAt := 24
	if extraSlot >= 0 {
		tableSize, flagAt = 40, 32
	}
	data := make([]byte, tableOffset+tableSize)
	binary.LittleEndian.PutUint32(data, tableOffset)
	binary.LittleEndian.PutUint16(data[4:], vtableSize)
	binary.LittleEndian.PutUint16(data[6:], uint16(tableSize))
	binary.LittleEndian.PutUint16(data[8:], 4)                   // slot 0: mode
	binary.LittleEndian.PutUint16(data[10:], 8)                  // slot 1: period
	binary.LittleEndian.PutUint16(data[8+10*2:], 16)             // slot 10: client ID
	binary.LittleEndian.PutUint16(data[8+15*2:], uint16(flagAt)) // slot 15: stock request flag
	if extraSlot >= 0 {
		binary.LittleEndian.PutUint16(data[8+extraSlot*2:], 24)
	}
	binary.LittleEndian.PutUint32(data[tableOffset:], tableOffset-4)
	binary.LittleEndian.PutUint32(data[tableOffset+4:], mode)
	binary.LittleEndian.PutUint64(data[tableOffset+8:], uint64(period))
	binary.LittleEndian.PutUint64(data[tableOffset+16:], client)
	if extraSlot >= 0 {
		binary.LittleEndian.PutUint64(data[tableOffset+24:], uint64(extra))
	}
	binary.LittleEndian.PutUint32(data[tableOffset+flagAt:], 1)
	return data
}

type usfFitnessSensor struct {
	handle   uint32
	kind     uint32
	sampling uint32
	feature  byte
	name     string
	mode     uint32
}

func (u *nanohubUSF) streamFitness(out io.Writer, sensors []usfFitnessSensor, duration time.Duration, rt *osRuntime) error {
	const client = uint64(0x53424654)
	active := make(map[uint32]usfFitnessSensor)
	defer func() {
		for id, sensor := range active {
			if _, err := u.request(usfStopSampling, sensor.handle, usfTable([]uint32{id}, -1, nil)); err != nil {
				fmt.Fprintf(out, "stop USF sample %d: %v\n", id, err)
			}
		}
	}()
	for _, sensor := range sensors {
		if sensor.feature != 0 && rt != nil && rt.sensors != nil && !rt.sensors.IsFeatureEnabled(sensor.feature) {
			continue
		}
		mode := sensor.mode
		if mode == 0 {
			// Android reports heart rate, step counter, and off-body detect as on-change (2).
			mode = 2
		}
		reply, err := u.request(usfStartSampling, sensor.handle, usfStartSamplingPayload(mode, client))
		if err != nil {
			fmt.Fprintf(out, "subscribe handle=%d (%s) mode=%d: %v\n", sensor.handle, sensor.name, mode, err)
			continue
		}
		sensor.sampling = usfUint32(reply, 0)
		if sensor.sampling == 0 {
			return errors.New("USF did not assign a sampling ID")
		}
		active[sensor.sampling] = sensor
		fmt.Fprintf(out, "USF subscribed handle=%d (%s) mode=%d sampling=%d\n", sensor.handle, sensor.name, mode, sensor.sampling)
	}
	if len(active) == 0 {
		return errors.New("no heart-rate or step-counter subscription opened")
	}
	count, dumped, ppgSamples := 0, 0, 0
	// Bounded hex dump of frames the decoder does not accept, so new USF
	// sample layouts (for example heart rate or PPG) can be identified on hardware.
	dump := func(reason string, payload []byte) {
		if dumped < 20 {
			dumped++
			fmt.Fprintf(out, "  USF unparsed %s len=%d %x\n", reason, len(payload), payload[:min(len(payload), 96)])
		}
	}
	for deadline := time.Now().Add(duration); time.Now().Before(deadline); {
		kind, payload, err := u.receive(deadline)
		if err == syscall.ETIMEDOUT {
			break
		}
		if err != nil {
			return err
		}
		if kind != usfCompact {
			dump(fmt.Sprintf("kind=%d", kind), payload)
			continue
		}
		if len(payload) < 16 || binary.LittleEndian.Uint32(payload) != 1 ||
			binary.LittleEndian.Uint32(payload[4:]) != uint32(client) {
			dump("compact-header", payload)
			continue
		}
		sensor, ok := active[binary.LittleEndian.Uint32(payload[8:])]
		meta := binary.LittleEndian.Uint32(payload[12:])
		samples, values := int((meta>>16)&0x3ff), int(meta>>26)
		if !ok || (meta&0xffff) != sensor.kind {
			dump(fmt.Sprintf("compact-sensor ok=%v kind=%d values=%d samples=%d", ok, meta&0xffff, values, samples), payload)
			continue
		}
		// Off-body detect and raw PPG sensors can have 1..N float values per sample.
		if sensor.feature == 0 {
			sampleSize := 8 + values*4
			if sampleSize > 8 && len(payload) == 16+samples*sampleSize {
				ppgSamples += samples
				if obs := usfSampleObserver.Load(); obs != nil {
					for off := 16; off < len(payload); off += sampleSize {
						vals := make([]float32, values)
						for i := range vals {
							vals[i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[off+8+i*4:]))
						}
						(*obs)(sensor, binary.LittleEndian.Uint64(payload[off:]), vals)
					}
				}
				if ppgSamples <= 12 || sensor.kind == 50 {
					v0 := math.Float32frombits(binary.LittleEndian.Uint32(payload[24:]))
					fmt.Fprintf(out, "  USF %s (type=%d) samples=%d values=%d v0=%.3f\n", sensor.name, sensor.kind, samples, values, v0)
				}
			} else {
				dump(fmt.Sprintf("%s values=%d samples=%d", sensor.name, values, samples), payload)
			}
			continue
		}
		if values != 2 || len(payload) != 16+samples*16 {
			dump(fmt.Sprintf("compact-layout sensor=%s values=%d samples=%d", sensor.name, values, samples), payload)
			continue
		}
		for off := 16; off < len(payload); off += 16 {
			words := payload[off+8 : off+16]
			switch sensor.feature {
			case sensorFeatureHR:
				accuracy := binary.LittleEndian.Uint64(payload[off:]) >> 60
				bpm := math.Float32frombits(binary.LittleEndian.Uint32(words))
				if obs := usfSampleObserver.Load(); obs != nil {
					(*obs)(sensor, binary.LittleEndian.Uint64(payload[off:]), []float32{bpm})
				}
				if accuracy == 1 || !(bpm > 0 && bpm < 260) {
					fmt.Fprintf(out, "  USF heart_rate rejected accuracy=%d bpm=%.1f\n", accuracy, bpm)
					continue
				}
				count++
				fmt.Fprintf(out, "  USF heart_rate=%.1f bpm (accuracy=%d)\n", bpm, accuracy)
				if rt != nil && rt.sensors != nil {
					rt.sensors.ingestNanohubFitness(sensorFeatureHR, uint32(math.Round(float64(bpm))))
				}
			case sensorFeatureSteps:
				steps := binary.LittleEndian.Uint64(words)
				if steps >= math.MaxUint32 {
					continue
				}
				count++
				if obs := usfSampleObserver.Load(); obs != nil {
					(*obs)(sensor, binary.LittleEndian.Uint64(payload[off:]), []float32{float32(steps)})
				}
				fmt.Fprintf(out, "  USF step_counter=%d\n", steps)
				if rt != nil && rt.sensors != nil {
					rt.sensors.ingestNanohubFitness(sensorFeatureSteps, uint32(steps))
				}
			}
		}
	}
	fmt.Fprintf(out, "USF valid fitness samples=%d aux_samples=%d\n", count, ppgSamples)
	return nil
}

// usfSampleObserver, when set, receives every decoded USF sample: the raw
// 64-bit sample word (accuracy in the top 4 bits, timestamp below) and its
// float values. The RAM-only field test uses it to drive the display.
var usfSampleObserver atomic.Pointer[func(sensor usfFitnessSensor, stamp uint64, values []float32)]

// usfLastRun keeps the output of the latest background USF stream in RAM so
// it can be read after the USB console was disconnected (for example to free
// the optical heart-rate sensor from the charging cradle).
var usfLastRun struct {
	sync.Mutex
	buf     bytes.Buffer
	running bool
}

type usfLastWriter struct{}

func (usfLastWriter) Write(b []byte) (int, error) {
	usfLastRun.Lock()
	defer usfLastRun.Unlock()
	if usfLastRun.buf.Len() < 256*1024 {
		usfLastRun.buf.Write(b)
	}
	return len(b), nil
}

func runDiagNanohubUSF(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) == 1 && args[0] == "--last" {
		usfLastRun.Lock()
		defer usfLastRun.Unlock()
		fmt.Fprintf(out, "background USF running=%v\n", usfLastRun.running)
		_, err := out.Write(usfLastRun.buf.Bytes())
		return err
	}
	if len(args) > 0 && args[0] == "--background" {
		usfLastRun.Lock()
		if usfLastRun.running {
			usfLastRun.Unlock()
			return errors.New("a background USF stream is already running")
		}
		usfLastRun.running = true
		usfLastRun.buf.Reset()
		usfLastRun.Unlock()
		rest := append([]string(nil), args[1:]...)
		go func() {
			err := runDiagNanohubUSF(usfLastWriter{}, rest, rt)
			if err != nil {
				fmt.Fprintf(usfLastWriter{}, "error: %v\n", err)
			}
			usfLastRun.Lock()
			usfLastRun.running = false
			usfLastRun.Unlock()
		}()
		fmt.Fprintln(out, "background USF stream started; read it with: diag nanohub-usf --last")
		return nil
	}
	var initRegistry bool
	var allPPG bool
	var hrMode uint32 = 2
	var duration time.Duration
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--init-registry" {
			initRegistry = true
		} else if arg == "--all-ppg" {
			allPPG = true
		} else if arg == "--hr-mode" && i+1 < len(args) {
			i++
			m, err := strconv.Atoi(args[i])
			if err != nil || (m != 1 && m != 2) {
				return errors.New("--hr-mode must be 1 (continuous) or 2 (on-change)")
			}
			hrMode = uint32(m)
		} else if sec, err := strconv.Atoi(arg); err == nil && sec >= 1 && sec <= 1800 {
			duration = time.Duration(sec) * time.Second
		} else {
			return errors.New("usage: diag nanohub-usf [--background] [--init-registry] [--all-ppg] [--hr-mode 1|2] [stream-seconds] | --last")
		}
	}
	// The fitness service yields its USF session while this one runs.
	release := usfAcquireExclusive()
	defer release()
	fd, err := syscall.Open("/dev/nanohub", syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open Nanohub USF transport: %w", err)
	}
	defer syscall.Close(fd)
	u := nanohubUSF{fd: fd}

	// The stock WAC client sends a single W byte in an Echo request on connect.
	echo, err := u.request(usfEcho, 1, usfTable([]uint32{0}, 0, []byte{'W'}))
	if err != nil {
		fmt.Fprintf(out, "USF echo: %v\n", err)
	} else if bytes.Equal(usfVector(echo, 0, 1), []byte{'W'}) {
		fmt.Fprintln(out, "USF echo verified")
	}

	if initRegistry {
		if err := u.loadStockRegistry(out); err != nil {
			return err
		}
		time.Sleep(2 * time.Second)
	}
	handle, err := u.getServer(usfSensorManagerUUID)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "USF sensor manager handle=%d\n", handle)
	reply, err := u.request(usfSensorList, handle, nil)
	if err != nil {
		return err
	}
	handles := usfVector(reply, 0, 4)
	fmt.Fprintf(out, "USF sensor handlers=%d\n", len(handles)/4)
	if len(handles) > 256*4 {
		return errors.New("USF sensor list exceeds device limits")
	}
	var fitness []usfFitnessSensor
	for len(handles) >= 4 {
		sensor := binary.LittleEndian.Uint32(handles)
		handles = handles[4:]
		info, err := u.request(usfSensorInfo, sensor, nil)
		if err != nil {
			return err
		}
		name := bytes.TrimRight(usfVector(info, 0, 1), "\x00")
		kind := usfUint32(info, 1)
		fmt.Fprintf(out, "  handle=%d type=%d index=%d name=%q\n", sensor, kind, usfUint32(info, 11), name)
		switch strings.ToLower(string(name)) {
		case "heart rate", "heartrate", "heart_rate":
			fitness = append(fitness, usfFitnessSensor{handle: sensor, kind: kind, feature: sensorFeatureHR, name: string(name), mode: hrMode})
		case "step counter", "stepcounter", "step_counter":
			fitness = append(fitness, usfFitnessSensor{handle: sensor, kind: kind, feature: sensorFeatureSteps, name: string(name), mode: 2})
		case "low latency off body detect":
			if allPPG {
				fitness = append(fitness, usfFitnessSensor{handle: sensor, kind: kind, name: string(name), mode: 2})
			}
		case "ppg sensor":
			if allPPG {
				fitness = append(fitness, usfFitnessSensor{handle: sensor, kind: kind, name: string(name), mode: 1})
			}
		case "ppg controller":
			if allPPG {
				fitness = append(fitness, usfFitnessSensor{handle: sensor, kind: kind, name: string(name), mode: 2})
			}
		}
	}
	if duration > 0 {
		return u.streamFitness(out, fitness, duration, rt)
	}
	return nil
}
