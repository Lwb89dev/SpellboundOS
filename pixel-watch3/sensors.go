//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultIIODir = "/sys/bus/iio/devices"

	// Feature bitmask matching Protocol.java / kernel/proto.h.
	// Bit 4 (0x10) is reserved for CAPABILITY_WATCH_FACE.
	sensorFeatureHR         byte = 1 << 0
	sensorFeatureSteps      byte = 1 << 1
	sensorFeatureGNSS       byte = 1 << 2
	sensorFeatureAutoBright byte = 1 << 3
	sensorFeatureIMU        byte = 1 << 5
	sensorFeatureBaro       byte = 1 << 6
	sensorFeatureMag        byte = 1 << 7

	// All watch sensors default ON when hardware-present; each can be toggled off
	// individually from the SpellboundFit companion app or the watch CLI.
	sensorFeatureAll byte = sensorFeatureHR | sensorFeatureSteps | sensorFeatureGNSS |
		sensorFeatureAutoBright | sensorFeatureIMU | sensorFeatureBaro | sensorFeatureMag
)

// AccelSample holds a 3-axis vector reading (accel m/s^2, gyro rad/s, mag uT).
type AccelSample struct {
	Valid bool    `json:"valid"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Z     float64 `json:"z"`
}

// SensorSnapshot summarizes current Linux IIO, ADSP SSC, Cortex-M33 MCU, and GNSS telemetry.
type SensorSnapshot struct {
	Devices        []string    `json:"devices,omitempty"`
	SupportedMask  byte        `json:"supported_mask"`
	EnabledMask    byte        `json:"enabled_mask"`
	Steps          uint32      `json:"steps"`
	HasSteps       bool        `json:"has_steps"`
	HeartRateBPM   uint16      `json:"heart_rate_bpm"`
	HasHeartRate   bool        `json:"has_heart_rate"`
	AmbientLux     float64     `json:"ambient_lux"`
	HasAmbientLux  bool        `json:"has_ambient_lux"`
	Accel          AccelSample `json:"accel"`
	Gyro           AccelSample `json:"gyro"`
	Mag            AccelSample `json:"mag"`
	PressureHPa    float64     `json:"pressure_hpa"`
	HasPressure    bool        `json:"has_pressure"`
	HasGNSSFix     bool        `json:"has_gnss_fix"`
	GNSSLat        float64     `json:"gnss_lat,omitempty"`
	GNSSLon        float64     `json:"gnss_lon,omitempty"`
	GNSSSatellites int         `json:"gnss_satellites,omitempty"`
	WristWakeCount uint64      `json:"wrist_wake_count"`
}

func readFloatAttr(dir, name string) (float64, bool) {
	raw := readAttribute(dir, name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// luxToBrightness maps ambient light in lux to a comfortable circular OLED brightness percentage.
func luxToBrightness(lux float64) int {
	switch {
	case lux < 0:
		return 20
	case lux <= 10:
		return 15
	case lux <= 100:
		return 25 + int((lux-10)*30/90) // 25..55%
	case lux <= 1000:
		return 55 + int((lux-100)*30/900) // 55..85%
	case lux <= 5000:
		return 85 + int((lux-1000)*15/4000) // 85..100%
	default:
		return 100
	}
}

// detectWristRaise triggers when the watch transitions from resting side/down to face-up viewing angle.
func detectWristRaise(prev, cur AccelSample) bool {
	if !prev.Valid || !cur.Valid {
		return false
	}
	wasDown := prev.Z < 4.5
	nowFaceUp := cur.Z >= 7.5 && math.Abs(cur.X) <= 4.5 && math.Abs(cur.Y) <= 4.5
	return wasDown && nowFaceUp
}

// SensorManager polls Linux IIO devices and integrates Cortex-M33 MCU, ADSP SSC, and GNSS sensors.
// All hardware-present sensors default ON and can be individually toggled off/on via the companion app.
type SensorManager struct {
	mu             sync.Mutex
	rt             *osRuntime
	iioDir         string
	supported      byte
	hwSupported    byte
	enabled        byte
	steps          uint32
	hasSteps       bool
	heartRate      uint16
	hasHR          bool
	heartRateAt    time.Time
	heartRateTTL   time.Duration // 0 = streaming default (12 s)
	lux            float64
	hasLux         bool
	accel          AccelSample
	prevAccel      AccelSample
	gyro           AccelSample
	mag            AccelSample
	pressureHPa    float64
	hasPressure    bool
	hasGNSSFix     bool
	gnssFixAt      time.Time
	gnssLat        float64
	gnssLon        float64
	gnssSatellites int
	iioDevices     []string
	hwSources      []string
	wristWakeCount uint64
	pollInterval   time.Duration
}

func newSensorManager(rt *osRuntime, iioDir string) *SensorManager {
	if iioDir == "" {
		iioDir = defaultIIODir
	}
	sm := &SensorManager{
		rt:           rt,
		iioDir:       iioDir,
		enabled:      sensorFeatureAll,
		pollInterval: 2 * time.Second,
	}
	sm.SampleOnce()
	return sm
}

// RegisterHardwareCapabilities marks sensor features discovered on non-IIO buses
// (Cortex-M33 Nanohub MCU, ADSP QMI SSC, MSS QMI_LOC GNSS) as supported without
// overwriting user enable/disable preferences.
func (s *SensorManager) RegisterHardwareCapabilities(mask byte, source string) {
	mask &= featureMask
	s.mu.Lock()
	defer s.mu.Unlock()
	if mask != 0 {
		s.hwSupported |= mask
		s.supported |= mask
	}
	if source != "" {
		for _, existing := range s.hwSources {
			if existing == source {
				return
			}
		}
		s.hwSources = append(s.hwSources, source)
	}
}

// IsFeatureEnabled reports whether a given sensor feature bit is currently enabled.
func (s *SensorManager) IsFeatureEnabled(feature byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled&feature != 0
}

// UpdateGNSSState records live GNSS satellite/fix telemetry when GNSS is enabled.
func (s *SensorManager) UpdateGNSSState(hasFix bool, lat, lon float64, sats int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hwSupported |= sensorFeatureGNSS
	s.supported |= sensorFeatureGNSS
	if s.enabled&sensorFeatureGNSS == 0 {
		return
	}
	s.hasGNSSFix = hasFix
	if hasFix {
		s.gnssLat = lat
		s.gnssLon = lon
		s.gnssFixAt = time.Now()
	} else {
		s.gnssLat, s.gnssLon = 0, 0
	}
	if sats >= 0 {
		s.gnssSatellites = sats
	}
}

func (s *SensorManager) SetFeature(feature byte, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.supported&feature == 0 {
		return errors.New("sensor feature unsupported on current hardware")
	}
	if on {
		s.enabled |= feature
	} else {
		s.enabled &^= feature
		switch feature {
		case sensorFeatureHR:
			s.hasHR = false
		case sensorFeatureSteps:
			s.hasSteps = false
		case sensorFeatureGNSS:
			s.hasGNSSFix = false
			s.gnssLat, s.gnssLon, s.gnssSatellites = 0, 0, 0
		}
	}
	return nil
}

// SampleOnce reads all available Linux IIO sensor channels and triggers auto-brightness / wrist-raise hooks.
func (s *SensorManager) SampleOnce() SensorSnapshot {
	entries, err := os.ReadDir(s.iioDir)
	var devNames []string
	var supported byte
	var steps uint32
	var hasSteps bool
	var hr uint16
	var hasHR bool
	var lux float64
	var hasLux bool
	var accel AccelSample
	var gyro AccelSample
	var mag AccelSample
	var pressureHPa float64
	var hasPressure bool

	if err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "iio:device") {
				continue
			}
			dir := filepath.Join(s.iioDir, e.Name())
			name := nonEmpty(readAttribute(dir, "name"), e.Name())
			devNames = append(devNames, name)

			if v, ok := readFloatAttr(dir, "in_steps_input"); ok && v >= 0 {
				steps = uint32(v)
				hasSteps = true
				supported |= sensorFeatureSteps
			}
			if v, ok := readFloatAttr(dir, "in_heart_rate_input"); ok && v > 0 && v < 260 {
				hr = uint16(v)
				hasHR = true
				supported |= sensorFeatureHR
			}
			if v, ok := readFloatAttr(dir, "in_illuminance_input"); ok && v >= 0 {
				lux = v
				hasLux = true
				supported |= sensorFeatureAutoBright
			} else if raw, ok := readFloatAttr(dir, "in_illuminance_raw"); ok && raw >= 0 {
				scale, hasScale := readFloatAttr(dir, "in_illuminance_scale")
				if !hasScale || scale <= 0 {
					scale = 1.0
				}
				lux = raw * scale
				hasLux = true
				supported |= sensorFeatureAutoBright
			}
			if ax, okX := readFloatAttr(dir, "in_accel_x_raw"); okX {
				ay, okY := readFloatAttr(dir, "in_accel_y_raw")
				az, okZ := readFloatAttr(dir, "in_accel_z_raw")
				if okY && okZ {
					scale, hasScale := readFloatAttr(dir, "in_accel_scale")
					if !hasScale || scale <= 0 {
						scale = 1.0
					}
					accel = AccelSample{Valid: true, X: ax * scale, Y: ay * scale, Z: az * scale}
					supported |= sensorFeatureIMU
				}
			}
			if gx, okX := readFloatAttr(dir, "in_anglvel_x_raw"); okX {
				gy, okY := readFloatAttr(dir, "in_anglvel_y_raw")
				gz, okZ := readFloatAttr(dir, "in_anglvel_z_raw")
				if okY && okZ {
					scale, hasScale := readFloatAttr(dir, "in_anglvel_scale")
					if !hasScale || scale <= 0 {
						scale = 1.0
					}
					gyro = AccelSample{Valid: true, X: gx * scale, Y: gy * scale, Z: gz * scale}
					supported |= sensorFeatureIMU
				}
			}
			if mx, okX := readFloatAttr(dir, "in_magn_x_raw"); okX {
				my, okY := readFloatAttr(dir, "in_magn_y_raw")
				mz, okZ := readFloatAttr(dir, "in_magn_z_raw")
				if okY && okZ {
					scale, hasScale := readFloatAttr(dir, "in_magn_scale")
					if !hasScale || scale <= 0 {
						scale = 1.0
					}
					mag = AccelSample{Valid: true, X: mx * scale, Y: my * scale, Z: mz * scale}
					supported |= sensorFeatureMag
				}
			}
			if p, ok := readFloatAttr(dir, "in_pressure_input"); ok && p > 0 {
				// Linux IIO pressure is typically kPa; convert to hPa when < 200.
				if p < 200 {
					p *= 10.0
				}
				pressureHPa = p
				hasPressure = true
				supported |= sensorFeatureBaro
			} else if raw, ok := readFloatAttr(dir, "in_pressure_raw"); ok && raw > 0 {
				scale, hasScale := readFloatAttr(dir, "in_pressure_scale")
				if !hasScale || scale <= 0 {
					scale = 1.0
				}
				p := raw * scale
				if p < 200 {
					p *= 10.0
				}
				pressureHPa = p
				hasPressure = true
				supported |= sensorFeatureBaro
			}
		}
	}

	s.mu.Lock()
	s.iioDevices = devNames
	s.supported = (supported | s.hwSupported) & featureMask
	if hasSteps && s.enabled&sensorFeatureSteps != 0 {
		s.steps = steps
		s.hasSteps = true
	}
	if hasHR && s.enabled&sensorFeatureHR != 0 {
		s.heartRate = hr
		s.hasHR = true
		s.heartRateAt = time.Now()
		s.heartRateTTL = 0
	}
	if hasLux && s.enabled&sensorFeatureAutoBright != 0 {
		s.lux = lux
		s.hasLux = true
	}
	wristWake := false
	if accel.Valid && s.enabled&sensorFeatureIMU != 0 {
		wristWake = detectWristRaise(s.prevAccel, accel)
		s.prevAccel = accel
		s.accel = accel
		if wristWake {
			s.wristWakeCount++
		}
	}
	if gyro.Valid && s.enabled&sensorFeatureIMU != 0 {
		s.gyro = gyro
	}
	if mag.Valid && s.enabled&sensorFeatureMag != 0 {
		s.mag = mag
	}
	if hasPressure && s.enabled&sensorFeatureBaro != 0 {
		s.pressureHPa = pressureHPa
		s.hasPressure = true
	}
	autoBright := hasLux && (s.enabled&sensorFeatureAutoBright != 0)
	snap := s.snapshotLocked()
	s.mu.Unlock()

	if wristWake {
		s.notifyWristRaise("sensor:wrist-raise")
	}
	if autoBright && s.rt != nil && s.rt.power != nil {
		_ = s.rt.power.SetActiveBrightness(luxToBrightness(lux))
	}
	return snap
}

// IngestSSCSample updates real sensor state from a live Qualcomm ADSP SSC QMI indication.
func (s *SensorManager) IngestSSCSample(samp SNSSensorSample) {
	if len(samp.Values) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch strings.ToLower(samp.DataType) {
	case "accel":
		s.hwSupported |= sensorFeatureIMU
		s.supported |= sensorFeatureIMU
		if len(samp.Values) >= 3 && s.enabled&sensorFeatureIMU != 0 {
			s.accel = AccelSample{
				Valid: true,
				X:     float64(samp.Values[0]),
				Y:     float64(samp.Values[1]),
				Z:     float64(samp.Values[2]),
			}
			s.prevAccel = s.accel
		}
	case "gyro":
		s.hwSupported |= sensorFeatureIMU
		s.supported |= sensorFeatureIMU
		if len(samp.Values) >= 3 && s.enabled&sensorFeatureIMU != 0 {
			s.gyro = AccelSample{
				Valid: true,
				X:     float64(samp.Values[0]),
				Y:     float64(samp.Values[1]),
				Z:     float64(samp.Values[2]),
			}
		}
	case "mag":
		s.hwSupported |= sensorFeatureMag
		s.supported |= sensorFeatureMag
		if len(samp.Values) >= 3 && s.enabled&sensorFeatureMag != 0 {
			s.mag = AccelSample{
				Valid: true,
				X:     float64(samp.Values[0]),
				Y:     float64(samp.Values[1]),
				Z:     float64(samp.Values[2]),
			}
		}
	case "pressure":
		s.hwSupported |= sensorFeatureBaro
		s.supported |= sensorFeatureBaro
		if samp.Values[0] > 0 && s.enabled&sensorFeatureBaro != 0 {
			s.pressureHPa = float64(samp.Values[0])
			s.hasPressure = true
		}
	case "ambient_light":
		s.hwSupported |= sensorFeatureAutoBright
		s.supported |= sensorFeatureAutoBright
		if s.enabled&sensorFeatureAutoBright != 0 {
			s.lux = float64(samp.Values[0])
			s.hasLux = true
		}
	case "heart_rate":
		s.hwSupported |= sensorFeatureHR
		s.supported |= sensorFeatureHR
		if samp.Values[0] > 0 && samp.Values[0] < 260 && s.enabled&sensorFeatureHR != 0 {
			s.heartRate = uint16(math.Round(float64(samp.Values[0])))
			s.hasHR = true
			s.heartRateAt = time.Now()
			s.heartRateTTL = 0
		}
	case "step_counter", "pedometer":
		s.hwSupported |= sensorFeatureSteps
		s.supported |= sensorFeatureSteps
		if samp.Values[0] >= 0 && s.enabled&sensorFeatureSteps != 0 {
			s.steps = uint32(math.Round(float64(samp.Values[0])))
			s.hasSteps = true
		}
	}
	tag := "qmi-ssc:" + samp.DataType
	for _, existing := range s.hwSources {
		if existing == tag {
			return
		}
	}
	s.hwSources = append(s.hwSources, tag)
}

func (s *SensorManager) Snapshot() SensorSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *SensorManager) heartRateValidity() time.Duration {
	if s.heartRateTTL > 0 {
		return s.heartRateTTL
	}
	return 12 * time.Second
}

// ingestPeriodicHeartRate stores a duty-cycled measurement that stays valid
// until the next one is due.
func (s *SensorManager) ingestPeriodicHeartRate(bpm uint16, validFor time.Duration) {
	s.RegisterHardwareCapabilities(sensorFeatureHR, "spellbound:ppg-estimate")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled&sensorFeatureHR == 0 {
		return
	}
	s.heartRate, s.hasHR, s.heartRateAt, s.heartRateTTL = bpm, true, time.Now(), validFor
}

// notifyWristRaise wakes the screen and tells the bus.
func (s *SensorManager) notifyWristRaise(source string) {
	if s.rt == nil {
		return
	}
	if s.rt.power != nil {
		s.rt.power.NotifyActivity(source)
	}
	if s.rt.bus != nil {
		s.rt.bus.Publish(OSEvent{
			Topic:  "sensor",
			Type:   "wrist_raise",
			Source: "sensor-mgr",
		})
	}
}

// WristRaised handles a raise reported by the sensor hub's tilt detector.
func (s *SensorManager) WristRaised(source string) {
	s.mu.Lock()
	on := s.enabled&sensorFeatureIMU != 0
	if on {
		s.wristWakeCount++
	}
	s.mu.Unlock()
	if on {
		s.notifyWristRaise(source)
	}
}

func (s *SensorManager) ingestNanohubFitness(feature byte, sample uint32) {
	s.RegisterHardwareCapabilities(feature, "nanohub:usf")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled&feature == 0 {
		return
	}
	switch feature {
	case sensorFeatureHR:
		s.heartRate, s.hasHR, s.heartRateAt, s.heartRateTTL = uint16(sample), true, time.Now(), 0
	case sensorFeatureSteps:
		s.steps, s.hasSteps = sample, true
	}
}

func (s *SensorManager) snapshotLocked() SensorSnapshot {
	now := time.Now()
	devs := make([]string, 0, len(s.iioDevices)+len(s.hwSources))
	devs = append(devs, s.iioDevices...)
	devs = append(devs, s.hwSources...)
	return SensorSnapshot{
		Devices:        devs,
		SupportedMask:  s.supported,
		EnabledMask:    s.enabled & s.supported,
		Steps:          s.steps,
		HasSteps:       s.hasSteps,
		HeartRateBPM:   s.heartRate,
		HasHeartRate:   s.hasHR && now.Sub(s.heartRateAt) <= s.heartRateValidity(),
		AmbientLux:     s.lux,
		HasAmbientLux:  s.hasLux,
		Accel:          s.accel,
		Gyro:           s.gyro,
		Mag:            s.mag,
		PressureHPa:    s.pressureHPa,
		HasPressure:    s.hasPressure,
		HasGNSSFix:     s.hasGNSSFix && now.Sub(s.gnssFixAt) <= 5*time.Second,
		GNSSLat:        s.gnssLat,
		GNSSLon:        s.gnssLon,
		GNSSSatellites: s.gnssSatellites,
		WristWakeCount: s.wristWakeCount,
	}
}

func (s *SensorManager) Run(ctx context.Context) error {
	if s.rt != nil && s.rt.logs != nil {
		s.rt.logs.Log("info", "sensor-mgr", "IIO sensor monitor started (devices=%d)", len(s.Snapshot().Devices))
	}
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			snapshot := s.SampleOnce()
			if s.rt != nil && s.rt.workouts != nil {
				if err := s.rt.workouts.recordSensorSnapshot(snapshot); err != nil && s.rt.logs != nil {
					s.rt.logs.Log("warn", "sensor-mgr", "workout sample checkpoint failed: %v", err)
				}
			}
		}
	}
}

func formatSensorFeatureMask(mask byte) string {
	type entry struct {
		bit  byte
		name string
	}
	all := []entry{
		{sensorFeatureHR, "hr"},
		{sensorFeatureSteps, "steps"},
		{sensorFeatureGNSS, "gnss"},
		{sensorFeatureAutoBright, "autobright"},
		{sensorFeatureIMU, "imu"},
		{sensorFeatureBaro, "baro"},
		{sensorFeatureMag, "mag"},
	}
	var names []string
	for _, e := range all {
		if mask&e.bit != 0 {
			names = append(names, e.name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ",")
}

func parseSensorFeatureName(name string) (byte, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "hr", "heart_rate", "heartrate":
		return sensorFeatureHR, true
	case "steps", "step", "pedometer":
		return sensorFeatureSteps, true
	case "gnss", "gps":
		return sensorFeatureGNSS, true
	case "autobright", "als", "ambient_light", "brightness":
		return sensorFeatureAutoBright, true
	case "imu", "accel", "gyro":
		return sensorFeatureIMU, true
	case "baro", "barometer", "pressure":
		return sensorFeatureBaro, true
	case "mag", "magnetometer", "compass":
		return sensorFeatureMag, true
	default:
		return 0, false
	}
}

func runSensorsCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.sensors == nil {
		return errors.New("sensor manager unavailable")
	}
	if len(args) == 1 && args[0] == "hr" {
		fmt.Fprintln(out, formatHRStatus())
		return nil
	}
	if len(args) >= 1 && args[0] == "wrist" {
		if len(args) == 3 && args[1] == "policy" {
			p, ok := parseWristPolicy(args[2])
			if !ok {
				return errors.New("usage: sensors wrist [policy both|gaze|tilt]")
			}
			wristDecider.setPolicy(p)
		} else if len(args) != 1 {
			return errors.New("usage: sensors wrist [policy both|gaze|tilt]")
		}
		fmt.Fprintf(out, "Wrist raise wake: policy %s; %s; %s; unpaired gaze=%d charger_skips=%d; %s\n", wristDecider.current(),
			wristWatch.status(), gazeWatch.status(), wristDecider.unpairedCount(), wristChargerSkips.Load(), wristFace.status())
		return nil
	}
	if len(args) == 1 && args[0] == "hub-restart" {
		began := time.Now()
		if err := restartSensorHub(rt); err != nil {
			return err
		}
		fmt.Fprintf(out, "Sensor hub restarted in %s; the sensors are subscribed again in a few seconds\n", time.Since(began).Truncate(time.Millisecond))
		return nil
	}
	if len(args) == 1 && args[0] == "gravity" {
		// One vector from the hub's gravity sensor, read by the fitness
		// session as for a raise; the screen stays as it is.
		wristFaceProbe.Store(true)
		time.Sleep(wristFaceWait + 1500*time.Millisecond)
		fmt.Fprintln(out, wristFace.status())
		return nil
	}
	if len(args) >= 1 && args[0] == "hr-now" {
		if len(args) != 1 {
			return errors.New("usage: sensors hr-now")
		}
		if !rt.sensors.IsFeatureEnabled(sensorFeatureHR) {
			return errors.New("the heart sensor is off: sensors set hr on")
		}
		if !hrNowAsk(bootTime()) {
			fmt.Fprintln(out, "a measurement is already running")
			return nil
		}
		fmt.Fprintf(out, "measuring now (%s after the wrist is found); result in: sensors hr\n", hrWindowNow)
		return nil
	}
	if len(args) >= 1 && args[0] == "hr-window" {
		const usage = "usage: sensors hr-window [delay seconds 0-600 [force|probe]]  (force and probe also run on the charger; probe looks for a wrist and stops after 5 s without one)"
		var delay time.Duration
		if len(args) >= 2 {
			sec, err := strconv.Atoi(args[1])
			if err != nil || sec < 0 || sec > 600 {
				return errors.New(usage)
			}
			delay = time.Duration(sec) * time.Second
		}
		bench := hrBenchNone
		if len(args) == 3 {
			switch args[2] {
			case "force":
				bench = hrBenchForce
			case "probe":
				bench = hrBenchProbe
			default:
				return errors.New(usage)
			}
		}
		if len(args) > 3 {
			return errors.New(usage)
		}
		requestHRWindow(delay, bench)
		fmt.Fprintf(out, "heart-rate window in %s (bench=%s); result in: sensors hr-log\n", delay, [...]string{"none", "force", "probe"}[bench])
		return nil
	}
	if len(args) == 1 && args[0] == "rhythm" {
		fmt.Fprint(out, formatHeartAlertStatus())
		return nil
	}
	if len(args) == 1 && args[0] == "hr-log" {
		if hrWindowLogPath == "" {
			return errors.New("heart-rate window log needs userdata")
		}
		raw, err := os.ReadFile(hrWindowLogPath)
		if err != nil {
			return err
		}
		_, err = out.Write(raw)
		return err
	}
	if len(args) >= 1 && args[0] == "hr-raw" {
		// The raw PPG of the last windows, kept in RAM only (hr_raw.go).
		const usage = "usage: sensors hr-raw [n]  (no n: the list; 0 = the newest)"
		n := -1
		if len(args) > 2 {
			return errors.New(usage)
		}
		if len(args) == 2 {
			v, err := strconv.Atoi(args[1])
			if err != nil || v < 0 {
				return errors.New(usage)
			}
			n = v
		}
		return writeHRRaw(out, n)
	}
	if len(args) == 1 && args[0] == "steps" {
		fmt.Fprintln(out, formatStepsStatus())
		return nil
	}
	var snap SensorSnapshot
	if len(args) == 3 && args[0] == "set" {
		onVal := strings.ToLower(strings.TrimSpace(args[2]))
		if onVal != "on" && onVal != "off" && onVal != "1" && onVal != "0" {
			return errors.New("usage: sensors set <hr|steps|gnss|autobright|imu|baro|mag|all> <on|off>")
		}
		enable := onVal == "on" || onVal == "1"
		if strings.EqualFold(args[1], "all") {
			cur := rt.sensors.Snapshot()
			for _, bit := range []byte{sensorFeatureHR, sensorFeatureSteps, sensorFeatureGNSS, sensorFeatureAutoBright, sensorFeatureIMU, sensorFeatureBaro, sensorFeatureMag} {
				if cur.SupportedMask&bit != 0 {
					_ = rt.sensors.SetFeature(bit, enable)
				}
			}
			snap = rt.sensors.Snapshot()
		} else {
			bit, ok := parseSensorFeatureName(args[1])
			if !ok {
				return errors.New("usage: sensors set <hr|steps|gnss|autobright|imu|baro|mag|all> <on|off>")
			}
			if err := rt.sensors.SetFeature(bit, enable); err != nil {
				return err
			}
			snap = rt.sensors.Snapshot()
		}
	} else if len(args) == 1 && args[0] == "sample" {
		snap = rt.sensors.SampleOnce()
	} else if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		snap = rt.sensors.Snapshot()
	} else {
		return errors.New("usage: sensors status | sensors sample | sensors hr | sensors wrist | sensors set <hr|steps|gnss|autobright|imu|baro|mag|all> <on|off>")
	}
	fmt.Fprintf(out, "Sensors: sources=%v supported=0x%02x (%s) enabled=0x%02x (%s) wrist_wakes=%d\n",
		snap.Devices, snap.SupportedMask, formatSensorFeatureMask(snap.SupportedMask),
		snap.EnabledMask, formatSensorFeatureMask(snap.EnabledMask), snap.WristWakeCount)
	if snap.HasSteps {
		fmt.Fprintf(out, "  Steps: %d\n", snap.Steps)
	}
	if snap.HasHeartRate {
		fmt.Fprintf(out, "  Heart rate: %d bpm\n", snap.HeartRateBPM)
	}
	if snap.HasAmbientLux {
		fmt.Fprintf(out, "  Ambient light: %.1f lux (target brightness %d%%)\n", snap.AmbientLux, luxToBrightness(snap.AmbientLux))
	}
	if snap.Accel.Valid {
		fmt.Fprintf(out, "  Accel: (%.2f, %.2f, %.2f) m/s^2\n", snap.Accel.X, snap.Accel.Y, snap.Accel.Z)
	}
	if snap.Gyro.Valid {
		fmt.Fprintf(out, "  Gyro: (%.2f, %.2f, %.2f) rad/s\n", snap.Gyro.X, snap.Gyro.Y, snap.Gyro.Z)
	}
	if snap.Mag.Valid {
		fmt.Fprintf(out, "  Mag: (%.2f, %.2f, %.2f) uT\n", snap.Mag.X, snap.Mag.Y, snap.Mag.Z)
	}
	if snap.HasPressure {
		fmt.Fprintf(out, "  Barometer: %.2f hPa\n", snap.PressureHPa)
	}
	if snap.HasGNSSFix || snap.GNSSSatellites > 0 {
		fmt.Fprintf(out, "  GNSS: fix=%v sats=%d lat=%.6f lon=%.6f\n", snap.HasGNSSFix, snap.GNSSSatellites, snap.GNSSLat, snap.GNSSLon)
	}
	return nil
}
