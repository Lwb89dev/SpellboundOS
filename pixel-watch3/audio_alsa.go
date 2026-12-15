//go:build linux

package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Pure-Go Linux ALSA Control (/dev/snd/controlC0) and PCM (/dev/snd/pcmC0D0p) driver
// for Pixel Watch 3 (SW5100 LPASS + besbev SoundWire speaker amplifier).
// Struct layouts and ioctl numbers match 64-bit Linux kernel 6.6 UAPI <sound/asound.h>.

const (
	sndrvCtlIoctlElemList  = uintptr(0xc0505510)
	sndrvCtlIoctlElemInfo  = uintptr(0xc1105511)
	sndrvCtlIoctlElemRead  = uintptr(0xc4c85512)
	sndrvCtlIoctlElemWrite = uintptr(0xc4c85513)

	sndrvPCMIoctlHWRefine    = uintptr(0xc2604110)
	sndrvPCMIoctlHWParams    = uintptr(0xc2604111)
	sndrvPCMIoctlSWParams    = uintptr(0xc0884113)
	sndrvPCMIoctlPrepare     = uintptr(0x4140)
	sndrvPCMIoctlDrain       = uintptr(0x4144)
	sndrvPCMIoctlWriteIFrame = uintptr(0x40184150)

	sndrvCtlElemTypeBoolean    = uint32(1)
	sndrvCtlElemTypeInteger    = uint32(2)
	sndrvCtlElemTypeEnumerated = uint32(3)

	sndrvPCMAccessRWInterleaved = 3
	sndrvPCMFormatS16LE         = 2
	sndrvPCMSubformatStd        = 0

	sndrvPCMHWParamAccess     = 0
	sndrvPCMHWParamFormat     = 1
	sndrvPCMHWParamSubformat  = 2
	sndrvPCMHWParamFirstInt   = 8
	sndrvPCMHWParamSampleBits = 8
	sndrvPCMHWParamFrameBits  = 9
	sndrvPCMHWParamChannels   = 10
	sndrvPCMHWParamRate       = 11
	sndrvPCMHWParamPeriodSize = 13
	sndrvPCMHWParamPeriods    = 15
	sndrvPCMHWParamBufferSize = 17
)

type alsaElemID struct {
	NumID uint32
	Iface uint32
	Name  string
}

type alsaControlInfo struct {
	ID         alsaElemID
	Type       uint32
	Count      uint32
	IntMin     int64
	IntMax     int64
	EnumItems  []string
	CurrentInt int64
	CurrentStr string
}

func alsaCString(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

func alsaListElemIDs(fd int) ([]alsaElemID, error) {
	// Query total control count first.
	var listBuf [80]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemList, uintptr(unsafe.Pointer(&listBuf[0]))); errno != 0 {
		return nil, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_LIST(count): %w", errno)
	}
	total := binary.LittleEndian.Uint32(listBuf[12:16])
	if total == 0 {
		return nil, nil
	}
	if total > 4096 {
		total = 4096
	}
	idsRaw := make([]byte, int(total)*64)
	binary.LittleEndian.PutUint32(listBuf[0:4], 0)
	binary.LittleEndian.PutUint32(listBuf[4:8], total)
	binary.LittleEndian.PutUint32(listBuf[8:12], 0)
	binary.LittleEndian.PutUint64(listBuf[16:24], uint64(uintptr(unsafe.Pointer(&idsRaw[0]))))
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemList, uintptr(unsafe.Pointer(&listBuf[0]))); errno != 0 {
		return nil, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_LIST(read): %w", errno)
	}
	used := binary.LittleEndian.Uint32(listBuf[8:12])
	if used > total {
		used = total
	}
	out := make([]alsaElemID, 0, used)
	for i := uint32(0); i < used; i++ {
		off := int(i) * 64
		out = append(out, alsaElemID{
			NumID: binary.LittleEndian.Uint32(idsRaw[off : off+4]),
			Iface: binary.LittleEndian.Uint32(idsRaw[off+4 : off+8]),
			Name:  alsaCString(idsRaw[off+16 : off+60]),
		})
	}
	return out, nil
}

func alsaQueryControlInfo(fd int, id alsaElemID) (alsaControlInfo, error) {
	var infoBuf [272]byte
	binary.LittleEndian.PutUint32(infoBuf[0:4], id.NumID)
	binary.LittleEndian.PutUint32(infoBuf[4:8], id.Iface)
	copy(infoBuf[16:60], id.Name)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemInfo, uintptr(unsafe.Pointer(&infoBuf[0]))); errno != 0 {
		return alsaControlInfo{}, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_INFO(%q): %w", id.Name, errno)
	}
	ci := alsaControlInfo{
		ID:    id,
		Type:  binary.LittleEndian.Uint32(infoBuf[64:68]),
		Count: binary.LittleEndian.Uint32(infoBuf[72:76]),
	}
	switch ci.Type {
	case sndrvCtlElemTypeBoolean:
		ci.IntMin, ci.IntMax = 0, 1
	case sndrvCtlElemTypeInteger:
		ci.IntMin = int64(binary.LittleEndian.Uint64(infoBuf[80:88]))
		ci.IntMax = int64(binary.LittleEndian.Uint64(infoBuf[88:96]))
	case sndrvCtlElemTypeEnumerated:
		items := binary.LittleEndian.Uint32(infoBuf[80:84])
		if items > 128 {
			items = 128
		}
		for idx := uint32(0); idx < items; idx++ {
			binary.LittleEndian.PutUint32(infoBuf[84:88], idx)
			if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemInfo, uintptr(unsafe.Pointer(&infoBuf[0]))); errno != 0 {
				break
			}
			ci.EnumItems = append(ci.EnumItems, alsaCString(infoBuf[88:152]))
		}
	}

	var valBuf [1224]byte
	binary.LittleEndian.PutUint32(valBuf[0:4], id.NumID)
	binary.LittleEndian.PutUint32(valBuf[4:8], id.Iface)
	copy(valBuf[16:60], id.Name)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemRead, uintptr(unsafe.Pointer(&valBuf[0]))); errno == 0 {
		switch ci.Type {
		case sndrvCtlElemTypeBoolean, sndrvCtlElemTypeInteger:
			ci.CurrentInt = int64(binary.LittleEndian.Uint64(valBuf[72:80]))
			ci.CurrentStr = strconv.FormatInt(ci.CurrentInt, 10)
		case sndrvCtlElemTypeEnumerated:
			idx := binary.LittleEndian.Uint32(valBuf[72:76])
			ci.CurrentInt = int64(idx)
			if int(idx) < len(ci.EnumItems) {
				ci.CurrentStr = ci.EnumItems[idx]
			} else {
				ci.CurrentStr = strconv.FormatUint(uint64(idx), 10)
			}
		}
	}
	return ci, nil
}

func alsaSetControlValue(fd int, id alsaElemID, value string) error {
	ci, err := alsaQueryControlInfo(fd, id)
	if err != nil {
		return err
	}
	var valBuf [1224]byte
	binary.LittleEndian.PutUint32(valBuf[0:4], id.NumID)
	binary.LittleEndian.PutUint32(valBuf[4:8], id.Iface)
	copy(valBuf[16:60], id.Name)
	// Read current values first so multi-channel elements keep sane defaults.
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemRead, uintptr(unsafe.Pointer(&valBuf[0])))

	count := ci.Count
	if count == 0 {
		count = 1
	}
	if count > 64 {
		count = 64
	}
	switch ci.Type {
	case sndrvCtlElemTypeBoolean, sndrvCtlElemTypeInteger:
		var v int64
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "on", "true":
			v = 1
		case "off", "false":
			v = 0
		default:
			parsed, pErr := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if pErr != nil {
				return fmt.Errorf("control %q expects integer/bool, got %q", id.Name, value)
			}
			v = parsed
		}
		if ci.Type == sndrvCtlElemTypeInteger && (v < ci.IntMin || v > ci.IntMax) {
			if v < ci.IntMin {
				v = ci.IntMin
			} else if v > ci.IntMax {
				v = ci.IntMax
			}
		}
		for i := uint32(0); i < count; i++ {
			binary.LittleEndian.PutUint64(valBuf[72+int(i)*8:80+int(i)*8], uint64(v))
		}
	case sndrvCtlElemTypeEnumerated:
		idx := -1
		for i, item := range ci.EnumItems {
			if strings.EqualFold(item, strings.TrimSpace(value)) {
				idx = i
				break
			}
		}
		if idx < 0 {
			if parsed, pErr := strconv.Atoi(strings.TrimSpace(value)); pErr == nil && parsed >= 0 && parsed < len(ci.EnumItems) {
				idx = parsed
			} else {
				return fmt.Errorf("control %q enum value %q not in %v", id.Name, value, ci.EnumItems)
			}
		}
		for i := uint32(0); i < count; i++ {
			binary.LittleEndian.PutUint32(valBuf[72+int(i)*4:76+int(i)*4], uint32(idx))
		}
	default:
		return fmt.Errorf("control %q unsupported type %d", id.Name, ci.Type)
	}

	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvCtlIoctlElemWrite, uintptr(unsafe.Pointer(&valBuf[0]))); errno != 0 {
		return fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_WRITE(%q=%q): %w", id.Name, value, errno)
	}
	return nil
}

// alsaConfigurePW3Speaker applies Pixel Watch 3 mixer_paths_monaco_idp_google.xml speaker routing.
func alsaConfigurePW3Speaker(ctlPath string, enable bool, out io.Writer) (int, error) {
	if ctlPath == "" {
		ctlPath = "/dev/snd/controlC0"
	}
	fd, err := syscall.Open(ctlPath, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", ctlPath, err)
	}
	defer syscall.Close(fd)

	ids, err := alsaListElemIDs(fd)
	if err != nil {
		return 0, err
	}
	byName := make(map[string]alsaElemID, len(ids))
	for _, id := range ids {
		byName[id.Name] = id
	}

	type kv struct{ k, v string }
	var seq []kv
	if enable {
		// "RX INT2_1 INTERP" is a virtual (SND_SOC_NOPM) DAPM mux that boots
		// on ZERO: unless it selects MIX1 the INT2 interpolator and the BESBEV
		// SoundWire port never power up, so AGM streams into a dead path.
		seq = []kv{
			{"RX_MACRO RX0 MUX", "AIF1_PB"},
			{"RX INT2_1 MIX1 INP0", "RX0"},
			{"RX INT2_1 INTERP", "RX INT2_1 MIX1"},
			{"RX_RX2 Digital Volume", "84"},
			{"BESBEV MODE", "speaker"},
			{"BESBEV PA Mute", "0"},
			{"SWR DAC_Port Switch", "1"},
			{"VISENSE Switch", "1"},
		}
	} else {
		seq = []kv{
			{"SWR DAC_Port Switch", "0"},
			{"VISENSE Switch", "0"},
			{"RX INT2_1 INTERP", "ZERO"},
			{"RX INT2_1 MIX1 INP0", "ZERO"},
			{"RX_MACRO RX0 MUX", "ZERO"},
		}
	}
	applied := 0
	for _, item := range seq {
		id, ok := byName[item.k]
		if !ok {
			if out != nil {
				fmt.Fprintf(out, "  mixer %q missing on card, skipped\n", item.k)
			}
			continue
		}
		if err := alsaSetControlValue(fd, id, item.v); err != nil {
			if out != nil {
				fmt.Fprintf(out, "  mixer %q=%q warn: %v\n", item.k, item.v, err)
			}
		} else {
			applied++
			if out != nil {
				fmt.Fprintf(out, "  mixer %q -> %s\n", item.k, item.v)
			}
		}
	}
	return applied, nil
}

// hwParamsBuffer helpers for 608-byte struct snd_pcm_hw_params.
func hwParamsSetAll(p *[608]byte) {
	for i := range p {
		p[i] = 0
	}
	// Masks 0..2 (32 bytes each starting at offset 4): set all bits to 0xFF.
	for m := 0; m < 3; m++ {
		base := 4 + m*32
		for j := 0; j < 32; j++ {
			p[base+j] = 0xFF
		}
	}
	// Intervals 0..11 (12 bytes each starting at offset 260): min=0, max=0xFFFFFFFF.
	for iv := 0; iv < 12; iv++ {
		base := 260 + iv*12
		binary.LittleEndian.PutUint32(p[base:base+4], 0)
		binary.LittleEndian.PutUint32(p[base+4:base+8], math.MaxUint32)
		binary.LittleEndian.PutUint32(p[base+8:base+12], 0)
	}
	binary.LittleEndian.PutUint32(p[512:516], math.MaxUint32) // rmask = ~0
}

func hwParamsSetMaskBit(p *[608]byte, param int, bit uint) {
	base := 4 + param*32
	for j := 0; j < 32; j++ {
		p[base+j] = 0
	}
	word := int(bit / 32)
	if word < 8 {
		binary.LittleEndian.PutUint32(p[base+word*4:base+word*4+4], 1<<(bit%32))
	}
}

func hwParamsSetIntervalExact(p *[608]byte, param int, val uint32) {
	idx := param - sndrvPCMHWParamFirstInt
	if idx < 0 || idx >= 12 {
		return
	}
	base := 260 + idx*12
	binary.LittleEndian.PutUint32(p[base:base+4], val)
	binary.LittleEndian.PutUint32(p[base+4:base+8], val)
	binary.LittleEndian.PutUint32(p[base+8:base+12], 1<<2) // integer=1
}

func hwParamsSetIntervalRange(p *[608]byte, param int, minVal, maxVal uint32) {
	idx := param - sndrvPCMHWParamFirstInt
	if idx < 0 || idx >= 12 {
		return
	}
	base := 260 + idx*12
	binary.LittleEndian.PutUint32(p[base:base+4], minVal)
	binary.LittleEndian.PutUint32(p[base+4:base+8], maxVal)
	binary.LittleEndian.PutUint32(p[base+8:base+12], 1<<2) // integer=1
}

func hwParamsGetIntervalMin(p *[608]byte, param int) uint32 {
	idx := param - sndrvPCMHWParamFirstInt
	if idx < 0 || idx >= 12 {
		return 0
	}
	base := 260 + idx*12
	return binary.LittleEndian.Uint32(p[base : base+4])
}

// generateSineTonePCM generates a click-free 16-bit mono sine tone with 15ms cosine fade edges.
func generateSineTonePCM(freqHz float64, durationMs, sampleRate int, amp float64) []int16 {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	if durationMs <= 0 {
		durationMs = 350
	}
	if amp <= 0 || amp > 0.9 {
		amp = 0.25
	}
	n := sampleRate * durationMs / 1000
	fade := sampleRate * 15 / 1000
	if fade*2 > n {
		fade = n / 2
	}
	out := make([]int16, n)
	omega := 2.0 * math.Pi * freqHz / float64(sampleRate)
	for i := 0; i < n; i++ {
		env := 1.0
		if fade > 0 && i < fade {
			env = 0.5 * (1.0 - math.Cos(math.Pi*float64(i)/float64(fade)))
		} else if fade > 0 && i >= n-fade {
			env = 0.5 * (1.0 - math.Cos(math.Pi*float64(n-1-i)/float64(fade)))
		}
		v := math.Sin(omega*float64(i)) * amp * env * 32767.0
		out[i] = int16(math.Round(v))
	}
	return out
}

// alsaPlayPCMMono16 writes mono S16_LE PCM frames directly to an ALSA playback node.
func alsaPlayPCMMono16(pcmPath string, sampleRate int, samples []int16) (writtenFrames int, err error) {
	if pcmPath == "" {
		pcmPath = "/dev/snd/pcmC0D0p"
	}
	if len(samples) == 0 {
		return 0, nil
	}
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	fd, err := syscall.Open(pcmPath, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", pcmPath, err)
	}
	defer syscall.Close(fd)

	var hw [608]byte
	hwParamsSetAll(&hw)
	hwParamsSetMaskBit(&hw, sndrvPCMHWParamAccess, sndrvPCMAccessRWInterleaved)
	hwParamsSetMaskBit(&hw, sndrvPCMHWParamFormat, sndrvPCMFormatS16LE)
	hwParamsSetMaskBit(&hw, sndrvPCMHWParamSubformat, sndrvPCMSubformatStd)
	hwParamsSetIntervalExact(&hw, sndrvPCMHWParamChannels, 1)
	hwParamsSetIntervalExact(&hw, sndrvPCMHWParamRate, uint32(sampleRate))
	hwParamsSetIntervalRange(&hw, sndrvPCMHWParamPeriodSize, 256, 2048)
	hwParamsSetIntervalRange(&hw, sndrvPCMHWParamPeriods, 2, 8)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlHWParams, uintptr(unsafe.Pointer(&hw[0]))); errno != 0 {
		return 0, fmt.Errorf("SNDRV_PCM_IOCTL_HW_PARAMS(%s): %w", pcmPath, errno)
	}
	periodSize := hwParamsGetIntervalMin(&hw, sndrvPCMHWParamPeriodSize)
	if periodSize == 0 {
		periodSize = 1024
	}
	bufSize := hwParamsGetIntervalMin(&hw, sndrvPCMHWParamBufferSize)
	if bufSize == 0 {
		bufSize = periodSize * 4
	}

	var sw [136]byte
	binary.LittleEndian.PutUint32(sw[4:8], 1)                    // period_step = 1
	binary.LittleEndian.PutUint64(sw[16:24], uint64(periodSize)) // avail_min
	binary.LittleEndian.PutUint64(sw[32:40], uint64(periodSize)) // start_threshold
	binary.LittleEndian.PutUint64(sw[40:48], uint64(bufSize))    // stop_threshold
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlSWParams, uintptr(unsafe.Pointer(&sw[0]))); errno != 0 {
		return 0, fmt.Errorf("SNDRV_PCM_IOCTL_SW_PARAMS(%s): %w", pcmPath, errno)
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlPrepare, 0); errno != 0 {
		return 0, fmt.Errorf("SNDRV_PCM_IOCTL_PREPARE(%s): %w", pcmPath, errno)
	}

	raw := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(raw[i*2:i*2+2], uint16(s))
	}

	offsetFrames := 0
	totalFrames := len(samples)
	for offsetFrames < totalFrames {
		chunk := int(periodSize)
		if offsetFrames+chunk > totalFrames {
			chunk = totalFrames - offsetFrames
		}
		var xferi [24]byte
		binary.LittleEndian.PutUint64(xferi[8:16], uint64(uintptr(unsafe.Pointer(&raw[offsetFrames*2]))))
		binary.LittleEndian.PutUint64(xferi[16:24], uint64(chunk))
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlWriteIFrame, uintptr(unsafe.Pointer(&xferi[0])))
		if errno == syscall.EPIPE {
			_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlPrepare, 0)
			continue
		}
		if errno != 0 {
			return offsetFrames, fmt.Errorf("SNDRV_PCM_IOCTL_WRITEI_FRAMES(%s): %w", pcmPath, errno)
		}
		res := int(int64(binary.LittleEndian.Uint64(xferi[0:8])))
		if res <= 0 {
			break
		}
		offsetFrames += res
	}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sndrvPCMIoctlDrain, 0)
	return offsetFrames, nil
}

func runDiagAudioMixer(out io.Writer, args []string) error {
	if len(args) >= 3 && args[0] == "set" {
		return runDiagAudioMixerSet(out, args[1], strings.Join(args[2:], " "))
	}
	filter := ""
	if len(args) >= 1 {
		filter = strings.ToLower(args[0])
	}
	fd, err := syscall.Open("/dev/snd/controlC0", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open /dev/snd/controlC0: %w", err)
	}
	defer syscall.Close(fd)
	ids, err := alsaListElemIDs(fd)
	if err != nil {
		return err
	}
	shown := 0
	for _, id := range ids {
		if filter != "" && !strings.Contains(strings.ToLower(id.Name), filter) {
			continue
		}
		ci, qErr := alsaQueryControlInfo(fd, id)
		if qErr != nil {
			continue
		}
		fmt.Fprintf(out, "  [%3d] %-36s = %s", id.NumID, id.Name, ci.CurrentStr)
		if ci.Type == sndrvCtlElemTypeInteger {
			fmt.Fprintf(out, " (range %d..%d)", ci.IntMin, ci.IntMax)
		} else if ci.Type == sndrvCtlElemTypeEnumerated && len(ci.EnumItems) <= 8 {
			fmt.Fprintf(out, " %v", ci.EnumItems)
		}
		fmt.Fprintln(out)
		shown++
		if shown >= 50 {
			break
		}
	}
	fmt.Fprintf(out, "ALSA mixer controls: total=%d shown=%d\n", len(ids), shown)
	return nil
}

// runDiagAudioMixerSet handles "diag audio-mixer set <value> <control name...>".
// The value comes first because control names contain spaces; enum values
// with spaces can be given by index.
func runDiagAudioMixerSet(out io.Writer, value, name string) error {
	fd, err := syscall.Open("/dev/snd/controlC0", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open /dev/snd/controlC0: %w", err)
	}
	defer syscall.Close(fd)
	ids, err := alsaListElemIDs(fd)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id.Name != name {
			continue
		}
		if err := alsaSetControlValue(fd, id, value); err != nil {
			return err
		}
		ci, qErr := alsaQueryControlInfo(fd, id)
		if qErr != nil {
			return qErr
		}
		fmt.Fprintf(out, "  [%3d] %-36s = %s\n", id.NumID, id.Name, ci.CurrentStr)
		return nil
	}
	return fmt.Errorf("control %q not found", name)
}

func runDiagAudioTone(out io.Writer, args []string) error {
	freq := 880.0
	durMs := 350
	if len(args) >= 1 {
		if f, err := strconv.ParseFloat(args[0], 64); err == nil && f >= 100 && f <= 8000 {
			freq = f
		}
	}
	if len(args) >= 2 {
		if d, err := strconv.Atoi(args[1]); err == nil && d >= 50 && d <= 3000 {
			durMs = d
		}
	}
	fmt.Fprintf(out, "Routing PW3 speaker mixer path (/dev/snd/controlC0)...\n")
	applied, err := alsaConfigurePW3Speaker("/dev/snd/controlC0", true, out)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = alsaConfigurePW3Speaker("/dev/snd/controlC0", false, nil)
	}()
	fmt.Fprintf(out, "Applied %d speaker mixer controls; playing %.0fHz chime (%dms, 48kHz S16_LE mono) on /dev/snd/pcmC0D0p...\n",
		applied, freq, durMs)
	pcm := generateSineTonePCM(freq, durMs, 48000, 0.30)
	written, err := alsaPlayPCMMono16("/dev/snd/pcmC0D0p", 48000, pcm)
	if err != nil {
		return errors.New("PCM playback failed: " + err.Error())
	}
	fmt.Fprintf(out, "Speaker PCM playback COMPLETE: wrote %d/%d frames (%.1fms)\n",
		written, len(pcm), float64(written)*1000.0/48000.0)
	return nil
}

// Pure-Go Qualcomm AudioReach GPR packet framing for /dev/aud_pasthru_adsp
// matching kernel 6.6 include/linux/soc/qcom/apr.h (24-byte struct gpr_hdr).

const (
	gprDomainADSP        = uint8(2)
	gprDomainAPPS        = uint8(3)
	gprPortAPM           = uint32(0x00000001)
	gprSrcPortSPFState   = uint32(0x00002003)
	apmCmdGetSPFState    = uint32(0x01001021)
	apmCmdRspGetSPFState = uint32(0x02001007)
	gprBasicRspResult    = uint32(0x02001005)
)

type gprPacket struct {
	Version    uint8
	HdrWords   uint8
	PktSize    uint32
	DestDomain uint8
	SrcDomain  uint8
	SrcPort    uint32
	DestPort   uint32
	Token      uint32
	Opcode     uint32
	Payload    []byte
}

func buildGPRPacket(destDomain, srcDomain uint8, srcPort, destPort, token, opcode uint32, payload []byte) []byte {
	pktSize := uint32(24 + len(payload))
	buf := make([]byte, pktSize)
	// word 0: version:4 (0) | hdr_size:4 (6 words = 24B) | pkt_size:24
	w0 := (uint32(6) << 4) | ((pktSize & 0xFFFFFF) << 8)
	binary.LittleEndian.PutUint32(buf[0:4], w0)
	buf[4] = destDomain
	buf[5] = srcDomain
	binary.LittleEndian.PutUint32(buf[8:12], srcPort)
	binary.LittleEndian.PutUint32(buf[12:16], destPort)
	binary.LittleEndian.PutUint32(buf[16:20], token)
	binary.LittleEndian.PutUint32(buf[20:24], opcode)
	copy(buf[24:], payload)
	return buf
}

func parseGPRPacket(raw []byte) (gprPacket, error) {
	if len(raw) < 24 {
		return gprPacket{}, errors.New("short GPR packet")
	}
	w0 := binary.LittleEndian.Uint32(raw[0:4])
	p := gprPacket{
		Version:    uint8(w0 & 0x0F),
		HdrWords:   uint8((w0 >> 4) & 0x0F),
		PktSize:    (w0 >> 8) & 0xFFFFFF,
		DestDomain: raw[4],
		SrcDomain:  raw[5],
		SrcPort:    binary.LittleEndian.Uint32(raw[8:12]),
		DestPort:   binary.LittleEndian.Uint32(raw[12:16]),
		Token:      binary.LittleEndian.Uint32(raw[16:20]),
		Opcode:     binary.LittleEndian.Uint32(raw[20:24]),
	}
	hdrBytes := int(p.HdrWords) * 4
	end := int(p.PktSize)
	if p.Version != 0 || hdrBytes < 24 || end < hdrBytes || end != len(raw) {
		return gprPacket{}, errors.New("invalid GPR header version or lengths")
	}
	p.Payload = append([]byte(nil), raw[hdrBytes:end]...)
	return p, nil
}

// runDiagGPR sends one raw command to the DSP's graph manager and prints the
// answers: `diag gpr <opcode hex> <payload hex>`. It is a bench tool, used to
// open graphs of a single module and see which one the DSP refuses.
func runDiagGPR(out io.Writer, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("usage: diag gpr <opcode hex> [payload hex]")
	}
	opcode, err := strconv.ParseUint(args[0], 16, 32)
	if err != nil {
		return err
	}
	var payload []byte
	if len(args) == 2 {
		if payload, err = hex.DecodeString(args[1]); err != nil {
			return err
		}
	}
	fd, err := syscall.Open("/dev/aud_pasthru_adsp", syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	const token = 0x5b0f
	if _, err := syscall.Write(fd, buildGPRPacket(gprDomainADSP, gprDomainAPPS, gprSrcPortSPFState, gprPortAPM, token, uint32(opcode), payload)); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		n, err := syscall.Read(fd, buf)
		if n <= 0 || err != nil {
			if err != nil && err != syscall.EAGAIN && err != syscall.EINTR {
				return err
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		p, err := parseGPRPacket(buf[:n])
		if err != nil || p.Token != token {
			continue
		}
		fmt.Fprintf(out, "answer opcode=%08x %s\n", p.Opcode, hex.EncodeToString(p.Payload))
		return nil
	}
	return errors.New("no answer")
}

// runDiagAudioGPR sends a live APM_CMD_GET_SPF_STATE (0x01001021) GPR packet over
// /dev/aud_pasthru_adsp (src=APPS(3):0x2003 -> dst=ADSP(2):APM(1)) to verify direct
// userspace <-> ADSP AudioReach SPF communication.
func runDiagAudioGPR(out io.Writer) error {
	fd, err := syscall.Open("/dev/aud_pasthru_adsp", syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open /dev/aud_pasthru_adsp: %w", err)
	}
	defer syscall.Close(fd)

	req := buildGPRPacket(gprDomainADSP, gprDomainAPPS, gprSrcPortSPFState, gprPortAPM, 1, apmCmdGetSPFState, nil)
	n, err := syscall.Write(fd, req)
	if err != nil {
		return fmt.Errorf("send ADSP SPF state query: %w", err)
	}
	if n != len(req) {
		return io.ErrShortWrite
	}
	fmt.Fprintf(out, "GPR -> ADSP SPF state query (%dB)\n", n)

	buf := make([]byte, 4096)
	for deadline := time.Now().Add(1500 * time.Millisecond); time.Now().Before(deadline); {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN || n == 0 && err == nil {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		if err != nil {
			return fmt.Errorf("read ADSP SPF state response: %w", err)
		}
		packet, err := parseGPRPacket(buf[:n])
		if err != nil || packet.Token != 1 || packet.SrcDomain != gprDomainADSP ||
			packet.SrcPort != gprPortAPM || packet.DestDomain != gprDomainAPPS ||
			packet.DestPort != gprSrcPortSPFState {
			continue
		}
		switch packet.Opcode {
		case apmCmdRspGetSPFState:
			if len(packet.Payload) != 4 {
				return errors.New("invalid ADSP SPF state response")
			}
			state := binary.LittleEndian.Uint32(packet.Payload)
			if state != 1 {
				return fmt.Errorf("ADSP SPF state=%d (not ready)", state)
			}
			fmt.Fprintln(out, "GPR <- ADSP SPF_STATE=1 (READY)")
			return nil
		case gprBasicRspResult:
			if len(packet.Payload) == 8 && binary.LittleEndian.Uint32(packet.Payload[:4]) == apmCmdGetSPFState {
				if code := binary.LittleEndian.Uint32(packet.Payload[4:]); code != 0 {
					return fmt.Errorf("ADSP rejected SPF state query: 0x%x", code)
				}
			}
		}
	}
	return errors.New("timed out waiting for ADSP SPF state response")
}
