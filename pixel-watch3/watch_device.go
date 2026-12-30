package main

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	msgPing     = 0x01
	msgPong     = 0x02
	msgAck      = 0x03
	msgNack     = 0x04
	msgTime     = 0x10
	msgLanguage = 0x11 // the app's language, a two-letter code
	msgQuery    = 0x60
	msgSet      = 0x61
	msgStatus   = 0x62
	featureMask = 0xEF // HR(1) | Steps(2) | GNSS(4) | AutoBright(8) | IMU(32) | Baro(64) | Mag(128) (bit 4 = watch face)
)

type watchStatus struct {
	supported, enabled, battery, charging byte
	steps                                 uint32
	heartRate                             uint16
	uptime                                uint32
}

type watchDevice interface {
	status() watchStatus
	setFeature(feature byte, enabled bool) error
	setTime(seconds int64) error
}

type watchTimeTZSink interface {
	setTimeWithTZ(seconds int64, tzOffsetMin int16) error
}

// watchNotifyMoreSink takes the rest of a long notification body.
type watchNotifyMoreSink interface {
	appendNotificationBody(id uint32, more string) error
}

type watchPhoneSink interface {
	notificationResult(id uint32, index uint8, done bool) error
	setPhoneLanguage(code string) error
}

type watchChunkSink interface {
	receiveChunk(payload []byte) ([]byte, error)
}

func (s watchStatus) encode() []byte {
	out := []byte{s.supported, s.enabled & s.supported, s.battery, s.charging}
	out = binary.LittleEndian.AppendUint32(out, s.steps)
	out = binary.LittleEndian.AppendUint16(out, s.heartRate)
	return binary.LittleEndian.AppendUint32(out, s.uptime)
}

func dispatchControl(device watchDevice, frame controlFrame) controlFrame {
	reply := controlFrame{kind: msgNack, seq: frame.seq}
	switch frame.kind {
	case msgPing:
		if len(frame.payload) == 0 {
			reply.kind = msgPong
		}
	case msgQuery:
		if len(frame.payload) == 0 {
			reply.kind, reply.payload = msgStatus, device.status().encode()
		}
	case msgSet:
		if len(frame.payload) == 2 {
			feature, value := frame.payload[0], frame.payload[1]
			if feature != 0 && feature&(feature-1) == 0 && feature&featureMask != 0 &&
				value <= 1 && device.status().supported&feature != 0 && device.setFeature(feature, value == 1) == nil {
				reply.kind = msgStatus
			}
			reply.payload = device.status().encode()
		}
	case msgTime:
		if len(frame.payload) == 10 {
			seconds := binary.LittleEndian.Uint64(frame.payload)
			tzOffsetMin := int16(binary.LittleEndian.Uint16(frame.payload[8:10]))
			if seconds <= math.MaxInt64 {
				var err error
				if tzSink, ok := device.(watchTimeTZSink); ok {
					err = tzSink.setTimeWithTZ(int64(seconds), tzOffsetMin)
				} else {
					err = device.setTime(int64(seconds))
				}
				if err == nil {
					reply.kind = msgAck
				}
			}
		}
	case msgNotifyPost:
		if notif, err := decodeNotifyPost(frame.payload); err == nil {
			if sink, ok := device.(watchEventSink); !ok || sink.postNotification(notif) == nil {
				reply.kind = msgAck
			}
		}
	case msgNotifyDismiss:
		if len(frame.payload) == 4 {
			id := binary.LittleEndian.Uint32(frame.payload)
			if sink, ok := device.(watchEventSink); !ok || sink.dismissNotification(id) == nil {
				reply.kind = msgAck
			}
		}
	case msgNotifyMore:
		if id, more, err := decodeNotifyMore(frame.payload); err == nil {
			if sink, ok := device.(watchNotifyMoreSink); !ok || sink.appendNotificationBody(id, more) == nil {
				reply.kind = msgAck
			}
		}
	case msgNotifyResult:
		if len(frame.payload) == 6 {
			p := frame.payload
			if sink, ok := device.(watchPhoneSink); !ok || sink.notificationResult(binary.LittleEndian.Uint32(p), p[4], p[5] == 1) == nil {
				reply.kind = msgAck
			}
		}
	case msgLanguage:
		if sink, ok := device.(watchPhoneSink); ok && len(frame.payload) == 2 && sink.setPhoneLanguage(string(frame.payload)) == nil {
			reply.kind = msgAck
		}
	case msgVoiceText:
		if voice.OnText(frame.payload) == nil {
			reply.kind = msgAck
		}
	case msgCallsPair:
		if len(frame.payload) == 0 && callsPairRequest() {
			reply.kind = msgAck
		}
	case msgNavUpdate:
		if nav, err := decodeNavUpdate(frame.payload); err == nil {
			if sink, ok := device.(watchEventSink); !ok || sink.updateNav(nav) == nil {
				reply.kind = msgAck
			}
		}
	case msgNavClear:
		if len(frame.payload) == 0 {
			if sink, ok := device.(watchEventSink); !ok || sink.clearNav() == nil {
				reply.kind = msgAck
			}
		}
	case msgNavMapPos:
		if pos, err := decodeNavPosition(frame.payload); err == nil {
			if sink, ok := device.(watchNavMapSink); ok && sink.navMapPosition(pos) == nil {
				reply.kind = msgAck
			}
		}
	case msgWorkoutStats:
		if stats, err := decodePhoneWorkoutStats(frame.payload); err == nil {
			if sink, ok := device.(watchWorkoutSink); ok && sink.updatePhoneWorkout(stats) == nil {
				reply.kind = msgAck
			}
		}
	case msgCallState:
		if call, err := decodeCallState(frame.payload); err == nil {
			if sink, ok := device.(watchEventSink); !ok || sink.updateCall(call) == nil {
				reply.kind = msgAck
			}
		}
	case msgMediaState:
		if media, err := decodeMediaState(frame.payload); err == nil {
			if sink, ok := device.(watchMediaSink); !ok || sink.updateMedia(media) == nil {
				reply.kind = msgAck
			}
		}
	case msgHealthQuery:
		if out, ok := healthQueryReply(frame.payload); ok {
			reply.kind, reply.payload = msgHealthRecords, out
		}
	case msgAppsQuery:
		if apps, ok := device.(watchAppsSink); ok && len(frame.payload) == 1 {
			if out, err := apps.installedApp(int(frame.payload[0])); err == nil {
				reply.kind, reply.payload = msgAppsEntry, out
			}
		}
	case msgAppRemove:
		if apps, ok := device.(watchAppsSink); ok && apps.removeApp(string(frame.payload)) == nil {
			reply.kind = msgAck
		}
	case msgCardSet:
		if sink, ok := device.(watchCardSink); ok && sink.setPaymentCard(frame.payload) == nil {
			reply.kind = msgAck
		}
	case msgCardQuery:
		if sink, ok := device.(watchCardSink); ok {
			reply.kind, reply.payload = msgCardInfo, sink.paymentCardInfo()
		}
	case msgUpdateQuery, msgUpdateBegin, msgUpdateData, msgUpdateApply, msgUpdateCancel:
		if sink, ok := device.(watchUpdateSink); ok {
			reply.kind, reply.payload = sink.updateMessage(frame.kind, frame.payload)
		}
	case msgChunk:
		if cs, ok := device.(watchChunkSink); ok {
			if ackPayload, err := cs.receiveChunk(frame.payload); err == nil {
				reply.kind = msgChunkAck
				reply.payload = ackPayload
			}
		}
	}
	return reply
}

type linuxWatch struct {
	powerSupply   string
	allowClockSet bool
}

func (device linuxWatch) status() watchStatus {
	s := watchStatus{battery: 255, charging: 255, steps: math.MaxUint32, heartRate: math.MaxUint16}
	var info syscall.Sysinfo_t
	if syscall.Sysinfo(&info) == nil && info.Uptime >= 0 {
		s.uptime = uint32(info.Uptime)
	}
	supplies, _ := os.ReadDir(device.powerSupply)
	for _, entry := range supplies {
		dir := filepath.Join(device.powerSupply, entry.Name())
		if readAttribute(dir, "type") != "Battery" {
			continue
		}
		if value, err := strconv.ParseUint(readAttribute(dir, "capacity"), 10, 8); err == nil && value <= 100 {
			s.battery = byte(value)
		}
		switch readAttribute(dir, "status") {
		case "Charging":
			s.charging = 1
		case "Full", "Not charging", "Discharging":
			s.charging = 0
		}
		break
	}
	return s
}

func (device linuxWatch) setFeature(_ byte, _ bool) error {
	return errors.New("sensor driver unavailable")
}

func (device linuxWatch) setTime(seconds int64) error {
	if !device.allowClockSet {
		return errors.New("clock adjustment is disabled")
	}
	return syscall.Settimeofday(&syscall.Timeval{Sec: seconds})
}

// readAttribute reads a small sysfs attribute; "" when it cannot be read.
//
// Not with os.ReadFile: sysfs files are pollable, so Go reads them through its
// poller, and a driver that answers -EAGAIN (the battery gauge does while it
// is still starting) then parks the reader until a sysfs_notify that never
// comes. On 2026-12-20 that held the power manager's Step for half an hour
// and the screen never went off. A plain blocking read returns the error.
func readAttribute(dir, field string) string {
	fd, err := syscall.Open(filepath.Join(dir, field), syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	defer syscall.Close(fd)
	var data []byte
	buf := make([]byte, 4096)
	for len(data) < 1<<16 {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) {
				return "" // not ready yet: the next read asks again
			}
			break
		}
		if n <= 0 {
			break
		}
		data = append(data, buf[:n]...)
	}
	return strings.TrimSpace(string(data))
}
