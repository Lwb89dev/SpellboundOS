//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The fitness service keeps one USF session open on the sensor hub. The
// hub's step counter (its own low-power algorithm, no LEDs) is subscribed
// all the time, and the raw PPG is added for a heart-rate window every
// hrInterval. /dev/nanohub is a single channel, and request IDs restart in
// every session, so a diagnostic session (diag nanohub-usf, field test)
// takes usfSessionMu and the service yields to it.
var (
	usfSessionMu      sync.Mutex
	usfSessionWaiters atomic.Int32
)

// usfAcquireExclusive waits until no other USF session is open.
func usfAcquireExclusive() func() {
	usfSessionWaiters.Add(1)
	usfSessionMu.Lock()
	return func() {
		usfSessionMu.Unlock()
		usfSessionWaiters.Add(-1)
	}
}

const (
	fitnessClient   = uint64(0x53424653)
	stepsStateFile  = "steps/today.json"
	stepsSaveEvery  = time.Minute
	stepsMaxJump    = 20000
	fitnessRetry    = 30 * time.Second
	fitnessIdlePoll = 2 * time.Second
	// stepsBatchLatency is the step counter's maximum report latency (slot 2
	// of the request, as for the PPG). Without it the on-change counter
	// reported about every second step (2,286 reports for a day total of
	// 4,536 on 2026-12-19) and each report could wake the watch: up to 525
	// hub wakes in ten minutes of walking on 2026-12-18. The total on the screen
	// may lag the steps by this much.
	stepsBatchLatency = 30 * time.Second
)

// hrWindowSensors are the USF sensors the stock stack enables for a PPG
// measurement; the PPG controller drives the LEDs.
var hrWindowSensors = []struct {
	name string
	mode uint32
}{
	{"ppg sensor", 1},
	{"ppg controller", 2},
	{"low latency off body detect", 2},
}

type usfSample struct {
	stamp uint64
	body  []byte
}

// usfParseCompact splits a compact sample frame addressed to client.
func usfParseCompact(payload []byte, client uint32) (sampling, kind uint32, values int, samples []usfSample, ok bool) {
	if len(payload) < 16 || binary.LittleEndian.Uint32(payload) != 1 ||
		binary.LittleEndian.Uint32(payload[4:]) != client {
		return 0, 0, 0, nil, false
	}
	sampling = binary.LittleEndian.Uint32(payload[8:])
	meta := binary.LittleEndian.Uint32(payload[12:])
	kind, n, values := meta&0xffff, int((meta>>16)&0x3ff), int(meta>>26)
	size := 8 + values*4
	if values == 0 || len(payload) != 16+n*size {
		return 0, 0, 0, nil, false
	}
	for off := 16; off < len(payload); off += size {
		samples = append(samples, usfSample{binary.LittleEndian.Uint64(payload[off:]), payload[off+8 : off+size]})
	}
	return sampling, kind, values, samples, true
}

// stepTracker turns the hub's step counter, which restarts with every
// subscription and every boot, into a daily total kept on userdata.
type stepTracker struct {
	mu       sync.Mutex
	path     string
	local    func(time.Time) time.Time
	publish  func(uint32)
	date     string
	total    uint32
	last     uint64
	haveLast bool
	dirty    bool
	lastSave time.Time
	events   int
}

func newStepTracker(path string, local func(time.Time) time.Time, publish func(uint32)) *stepTracker {
	if local == nil {
		local = func(t time.Time) time.Time { return t.UTC() }
	}
	t := &stepTracker{path: path, local: local, publish: publish}
	t.load(time.Now())
	return t
}

type stepsRecord struct {
	Date  string `json:"date"`
	Steps uint32 `json:"steps"`
}

func (t *stepTracker) today(now time.Time) (string, bool) {
	l := t.local(now)
	return l.Format("2006-01-02"), l.Year() >= 2025
}

func (t *stepTracker) load(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path != "" {
		if raw, err := os.ReadFile(t.path); err == nil {
			var rec stepsRecord
			if json.Unmarshal(raw, &rec) == nil {
				t.date, t.total = rec.Date, rec.Steps
			}
		}
	}
	t.rolloverLocked(now)
	t.publishLocked()
}

// rolloverLocked starts a new day at local midnight. Without a plausible
// clock the current day is kept.
func (t *stepTracker) rolloverLocked(now time.Time) {
	day, ok := t.today(now)
	if !ok || day == t.date {
		return
	}
	if t.date != "" {
		t.total = 0
	}
	t.date, t.dirty = day, true
	t.publishLocked()
}

func (t *stepTracker) publishLocked() {
	if t.publish != nil {
		t.publish(t.total)
	}
}

// resetBaseline is called on every new subscription: the next counter
// value is only a baseline.
func (t *stepTracker) resetBaseline() {
	t.mu.Lock()
	t.haveLast = false
	t.mu.Unlock()
}

func (t *stepTracker) observe(counter uint64, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events++
	t.rolloverLocked(now)
	if !t.haveLast {
		t.last, t.haveLast = counter, true
		return
	}
	delta := counter
	if counter >= t.last {
		delta = counter - t.last
	}
	t.last = counter
	if delta == 0 || delta > stepsMaxJump {
		return
	}
	t.total += uint32(delta)
	t.dirty = true
	healthLog.addSteps(now, uint32(delta))
	t.publishLocked()
}

// tick handles midnight and saves at most once per stepsSaveEvery, or
// always when force is set.
func (t *stepTracker) tick(now time.Time, force bool) {
	healthLog.flushSteps(now, force)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rolloverLocked(now)
	if !t.dirty || t.path == "" || (!force && now.Sub(t.lastSave) < stepsSaveEvery) {
		return
	}
	raw, _ := json.Marshal(stepsRecord{Date: t.date, Steps: t.total})
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return
	}
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil && os.Rename(tmp, t.path) == nil {
		t.dirty, t.lastSave = false, now
	}
}

// currentStepTotal is today's total of the running tracker.
func currentStepTotal() (uint32, bool) {
	t := activeStepTracker.Load()
	if t == nil {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.total, true
}

func (t *stepTracker) status() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	persist := "RAM only"
	if t.path != "" {
		persist = "saved on userdata"
	}
	return fmt.Sprintf("Steps today (%s): %d; counter events=%d; %s", t.date, t.total, t.events, persist)
}

var activeStepTracker atomic.Pointer[stepTracker]

func formatStepsStatus() string {
	if t := activeStepTracker.Load(); t != nil {
		return t.status()
	}
	return "Steps: fitness service not running"
}

type fitnessSession struct {
	u       *nanohubUSF
	sensors map[string]usfFitnessSensor
	active  map[uint32]usfFitnessSensor
}

func openFitnessSession(initRegistry bool) (*fitnessSession, error) {
	fd, err := syscall.Open("/dev/nanohub", syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open Nanohub USF transport: %w", err)
	}
	s := &fitnessSession{u: &nanohubUSF{fd: fd, keepSamples: true}, sensors: map[string]usfFitnessSensor{}, active: map[uint32]usfFitnessSensor{}}
	fail := func(err error) (*fitnessSession, error) {
		syscall.Close(fd)
		return nil, err
	}
	_, _ = s.u.request(usfEcho, 1, usfTable([]uint32{0}, 0, []byte{'W'}))
	if initRegistry {
		if err := s.u.loadStockRegistry(io.Discard); err != nil {
			return fail(err)
		}
		time.Sleep(2 * time.Second)
	}
	handle, err := s.u.getServer(usfSensorManagerUUID)
	if err != nil {
		return fail(err)
	}
	reply, err := s.u.request(usfSensorList, handle, nil)
	if err != nil {
		return fail(err)
	}
	handles := usfVector(reply, 0, 4)
	if len(handles) > 256*4 {
		return fail(errors.New("USF sensor list exceeds device limits"))
	}
	for ; len(handles) >= 4; handles = handles[4:] {
		sensor := binary.LittleEndian.Uint32(handles)
		info, err := s.u.request(usfSensorInfo, sensor, nil)
		if err != nil {
			return fail(err)
		}
		name := string(bytesTrimNUL(usfVector(info, 0, 1)))
		s.sensors[strings.ToLower(name)] = usfFitnessSensor{handle: sensor, kind: usfUint32(info, 1), name: name}
	}
	return s, nil
}

func bytesTrimNUL(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

func (s *fitnessSession) start(name string, mode uint32) (uint32, error) {
	return s.startWith(name, mode, -1, 0)
}

// startWith is start with one extra 64-bit request field (see
// usfStartSamplingPayloadExtra); extraSlot < 0 sends the stock request.
func (s *fitnessSession) startWith(name string, mode uint32, extraSlot int, extra int64) (uint32, error) {
	return s.startPeriod(name, mode, time.Second, extraSlot, extra)
}

// startPeriod is startWith with the sampling period given.
func (s *fitnessSession) startPeriod(name string, mode uint32, period time.Duration, extraSlot int, extra int64) (uint32, error) {
	sensor, ok := s.sensors[name]
	if !ok {
		return 0, fmt.Errorf("USF sensor %q not found", name)
	}
	reply, err := s.u.request(usfStartSampling, sensor.handle, usfStartSamplingPayloadPeriod(mode, period, fitnessClient, extraSlot, extra))
	if err != nil {
		return 0, err
	}
	id := usfUint32(reply, 0)
	if id == 0 {
		return 0, errors.New("USF did not assign a sampling ID")
	}
	sensor.sampling, sensor.mode = id, mode
	s.active[id] = sensor
	return id, nil
}

// usfStopReplyWait is how long stop waits for an answer. The hub ends the
// sampling but sends no reply to the request, so waiting the full request
// timeout only kept the processor awake for 2.5 s per sensor.
const usfStopReplyWait = 150 * time.Millisecond

// stop ends one subscription and reports how long it took, in boot time
// (suspended time counts: a stop that straddles a sleep is slow). A missing
// reply is the normal case, not an error.
func (s *fitnessSession) stop(id uint32) (time.Duration, error) {
	sensor, ok := s.active[id]
	if !ok {
		return 0, nil
	}
	began := bootTime()
	_, err := s.u.requestWithin(usfStopSampling, sensor.handle, usfTable([]uint32{id}, -1, nil), usfStopReplyWait)
	delete(s.active, id)
	if errors.Is(err, syscall.ETIMEDOUT) {
		err = nil
	}
	return bootTime().Sub(began), err
}

func (s *fitnessSession) close() {
	for id := range s.active {
		s.stop(id)
	}
	syscall.Close(s.u.fd)
}

// fitnessOnCharger reports USB power. The charging cradle covers the PPG
// window and the watch cannot be on the wrist, so, as on Wear OS, no
// heart-rate window runs while charging (it measured false pulses there).
var fitnessOnCharger = func() bool { return readBatteryInfo(defaultPowerSupplyDir).ChargerOnline }

const hrChargerRecheck = time.Minute

func fitnessFeatureOn(rt *osRuntime, feature byte) bool {
	return rt == nil || rt.sensors == nil || rt.sensors.IsFeatureEnabled(feature)
}

func fitnessMustYield(ctx context.Context) bool {
	return ctx.Err() != nil || usfSessionWaiters.Load() > 0 || activeFieldTest.Load() != nil
}

// runFitnessService runs until ctx ends.
func runFitnessService(ctx context.Context, rt *osRuntime) {
	path := ""
	if userdataMounted {
		path = filepath.Join(defaultStateDir, stepsStateFile)
		hrWindowLogPath = filepath.Join(defaultStateDir, "fitness", "hr_windows.log")
		healthLog.setPath(filepath.Join(defaultStateDir, "fitness", "history.bin"))
		heartMon.setPath(filepath.Join(defaultStateDir, "fitness", heartAlertStateFile))
	}
	var local func(time.Time) time.Time
	var publish func(uint32)
	if rt != nil && rt.clock != nil {
		local = rt.clock.LocalTime
	}
	if rt != nil && rt.sensors != nil {
		publish = func(n uint32) { rt.sensors.ingestNanohubFitness(sensorFeatureSteps, n) }
	}
	steps := newStepTracker(path, local, publish)
	activeStepTracker.Store(steps)
	defer steps.tick(time.Now(), true)

	logf := func(level, format string, args ...any) {
		if rt != nil && rt.logs != nil {
			rt.logs.Log(level, "fitness", format, args...)
		}
	}
	registryLoaded, lastErr := false, ""
	generation := hubGeneration.Load()
	nextHR := bootTime()
	for ctx.Err() == nil {
		if fitnessMustYield(ctx) || (!fitnessFeatureOn(rt, sensorFeatureHR) && !fitnessFeatureOn(rt, sensorFeatureSteps)) {
			steps.tick(time.Now(), false)
			sleepCtx(ctx, fitnessIdlePoll)
			continue
		}
		usfSessionMu.Lock()
		if g := hubGeneration.Load(); g != generation {
			generation, registryLoaded = g, false // the hub was started again
		}
		opened, err := runFitnessSession(ctx, rt, !registryLoaded, steps, &nextHR, logf)
		usfSessionMu.Unlock()
		steps.tick(time.Now(), true)
		if opened {
			registryLoaded = true
			hubOpenFails.Store(0)
		} else if err != nil {
			hubOpenFails.Add(1)
		}
		if err != nil {
			if err.Error() != lastErr {
				logf("warn", "USF session ended: %v; retrying every %s", err, fitnessRetry)
				lastErr = err.Error()
			}
			sleepCtx(ctx, fitnessRetry)
		} else {
			lastErr = ""
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func runFitnessSession(ctx context.Context, rt *osRuntime, initRegistry bool, steps *stepTracker,
	nextHR *time.Time, logf func(string, string, ...any)) (bool, error) {
	sess, err := openFitnessSession(initRegistry)
	if err != nil {
		return false, err
	}
	defer sess.close()

	// The stock nanoapps go before anything of ours starts; what they leave
	// on is looked for a little later, and again after every window.
	unloadStockNanoapps(sess, logf)
	hubCheckAt := bootTime().Add(hubCheckDelay)
	var hubOn string

	var stepID, tiltID, gazeID, gravID uint32
	// tiltRetryAt is the boot time before which the tilt sensor is not
	// subscribed again after a refusal or after it reported too fast.
	var tiltRetryAt time.Time
	// holdLock keeps the SoC awake after a tilt until the gaze sensor speaks.
	var holdLock string
	releaseHold := func() {
		if holdLock != "" && rt != nil && rt.power != nil {
			rt.power.ReleaseWakeLock(holdLock)
		}
		holdLock = ""
	}
	// faceLock keeps the SoC awake while a raise waits for a gravity vector.
	var faceLock string
	stopGravity := func() {
		if gravID != 0 {
			sess.stop(gravID)
			gravID = 0
		}
		if faceLock != "" && rt != nil && rt.power != nil {
			rt.power.ReleaseWakeLock(faceLock)
		}
		faceLock = ""
	}
	lightForRaise := func(kind string) {
		if rt != nil && rt.sensors != nil {
			rt.sensors.WristRaised("sensor:" + kind)
		}
	}
	// beginFace starts the screen-facing check of a raise; false means no
	// check can run and the caller lights the screen at once.
	beginFace := func(kind string, probe bool) bool {
		if _, ok := sess.sensors[gravitySensorName]; !ok {
			return false
		}
		if gravID == 0 {
			id, err := sess.startPeriod(gravitySensorName, 1, wristFacePeriod, -1, 0)
			if err != nil {
				wristFace.fail(err)
				logf("warn", "wrist raise: gravity sensor not subscribed: %v; lighting without the check", err)
				return false
			}
			gravID = id
		}
		wristFace.begin(bootTime(), kind, probe)
		if faceLock == "" && rt != nil && rt.power != nil {
			faceLock = rt.power.AcquireWakeLock("wrist", "screen-facing check", wristFaceWait+time.Second)
		}
		return true
	}
	stopWrist := func() {
		releaseHold()
		if _, waiting := wristFace.waiting(); waiting {
			wristFace.timeout()
		}
		stopGravity()
		if tiltID != 0 {
			sess.stop(tiltID)
		}
		if gazeID != 0 {
			sess.stop(gazeID)
		}
		tiltID, gazeID = 0, 0
		wristWatch.setSubscribed(false, 0, nil)
		gazeWatch.setSubscribed(false, 0, nil)
		wristDecider.setGaze(false)
	}
	var win *hrWindowState
	var winIDs []uint32
	// winStart and nextHR are boot time, which keeps running in suspend.
	var winStart time.Time
	// winLen is how long the running window lasts once it has found a wrist:
	// hrWindow, or hrWindowNow when the wearer asked for the measurement.
	winLen := hrWindow
	// hrBenchRun lets one window run on the charger (sensors hr-window force
	// or probe). A forced window is a bench run for the full length; a probe
	// run looks for a wrist like a normal window.
	hrBenchRun := hrBenchNone
	// probeDone is set once the window has found a wrist (or does not need to).
	probeDone := true
	// stepRaw is the last step counter value, to tell a step from a baseline.
	var stepRaw uint64
	haveStepRaw := false
	setNextHR := func(at time.Time) {
		*nextHR = at
		hrNextAt.Store(at.UnixNano())
	}
	// The window does not hold a wake lock: the hub batches the PPG samples
	// and the watch may sleep between the bursts; the RTC wakes it for the
	// end (hrEndAt).
	stopWindow := func(what string) {
		// Closing the window takes the hub a few round trips: do not let
		// the watch fall asleep halfway (a data wake lasts well under a second).
		if rt != nil && rt.power != nil {
			lock := rt.power.AcquireWakeLock("heart-rate", "window end", 5*time.Second)
			defer rt.power.ReleaseWakeLock(lock)
		}
		began := bootTime()
		for _, id := range winIDs {
			if took, err := sess.stop(id); err != nil || took > 300*time.Millisecond {
				logf("warn", "heart-rate window: stop of sampling %d took %s (%v)", id, took.Truncate(time.Millisecond), err)
			}
		}
		hubCheckAt = bootTime().Add(hubCheckDelay)
		logf("info", "heart-rate %s ended %s after its start; stopping took %s", what,
			began.Sub(winStart).Truncate(time.Millisecond), bootTime().Sub(began).Truncate(time.Millisecond))
	}
	endWindow := func(report bool) {
		hrLiveEnd()
		stopWindow("window")
		if report {
			finishHRWindow(rt, win)
		} else {
			hrNowFinish(hrNowNoWrist, 0) // on the charger: nothing in front of the sensor
		}
		win, winIDs, hrBenchRun, probeDone = nil, nil, hrBenchNone, true
		hrEndAt.Store(0)
		setNextHR(winStart.Add(hrPeriod(bootTime())))
	}
	// endSearch stops a window that found no wrist. With a motion sensor
	// subscribed the heart-rate sensor then rests until motion; without one
	// the next window stays on its schedule.
	endSearch := func(detail string) {
		hrLiveEnd()
		stopWindow("search")
		win, winIDs, hrBenchRun, probeDone = nil, nil, hrBenchNone, true
		hrEndAt.Store(0)
		hrNowFinish(hrNowNoWrist, 0)
		if stepID != 0 || tiltID != 0 {
			hrRestMiss(bootTime())
			setNextHR(bootTime().Add(hrNever))
			finishHRProbe(rt, detail, true)
			return
		}
		setNextHR(winStart.Add(hrInterval))
		finishHRProbe(rt, detail, false)
	}
	defer func() {
		if win != nil {
			hrNowFinish(hrNowBusy, 0) // the session was cut short: not "no wrist"
			endWindow(false)
			setNextHR(bootTime()) // the window was cut short: measure again soon
		}
	}()

	for {
		if fitnessMustYield(ctx) {
			return true, nil
		}
		now, boot := time.Now(), bootTime()
		if wristFace.expired(boot) {
			light, kind := wristFace.timeout()
			stopGravity()
			if light {
				lightForRaise(kind)
			}
		}
		if wristFaceProbe.Swap(false) && !beginFace("probe", true) {
			logf("warn", "wrist raise: no gravity sensor to probe")
		}
		if hrCancel.Swap(false) && (win != nil || hrBenchRun == hrBenchNow) {
			if win != nil {
				hrLiveEnd()
				stopWindow("window, cancelled by the wearer,")
			}
			win, winIDs, hrBenchRun, probeDone = nil, nil, hrBenchNone, true
			hrEndAt.Store(0)
			setNextHR(boot.Add(hrInterval))
		}
		switch stepsOn := fitnessFeatureOn(rt, sensorFeatureSteps); {
		case stepsOn && stepID == 0:
			batching := fmt.Sprintf("batched, latency %s", stepsBatchLatency)
			id, err := sess.startWith("step counter", 2, hrBatchSlot, int64(stepsBatchLatency))
			if err != nil {
				logf("warn", "step counter: batching refused (%v); plain request", err)
				batching = "not batched"
				id, err = sess.start("step counter", 2)
			}
			if err != nil {
				return true, fmt.Errorf("subscribe step counter: %w", err)
			}
			stepID = id
			haveStepRaw = false
			steps.resetBaseline()
			logf("info", "step counter subscribed (sampling=%d, %s)", id, batching)
		case !stepsOn && stepID != 0:
			sess.stop(stepID)
			stepID = 0
		}
		switch tiltOn := fitnessFeatureOn(rt, sensorFeatureIMU); {
		case tiltOn && tiltID == 0 && !boot.Before(tiltRetryAt):
			id, mode, err := startWristSensor(sess, wristSensorName)
			wristWatch.setSubscribed(err == nil, mode, err)
			if err != nil {
				logf("warn", "wrist raise: tilt sensor not subscribed: %v; retry in %s", err, wristRetry)
				tiltRetryAt = boot.Add(wristRetry)
				break
			}
			tiltID = id
			logf("info", "wrist raise: tilt sensor subscribed (sampling=%d mode=%d)", id, mode)
			gid, gmode, gerr := startWristSensor(sess, gazeSensorName)
			gazeWatch.setSubscribed(gerr == nil, gmode, gerr)
			wristDecider.setGaze(gerr == nil)
			if gerr != nil {
				logf("warn", "wrist raise: gaze sensor not subscribed (%v): the tilt alone lights the screen", gerr)
			} else {
				gazeID = gid
				logf("info", "wrist raise: gaze sensor subscribed (sampling=%d mode=%d)", gid, gmode)
			}
		case !tiltOn && tiltID != 0:
			stopWrist()
		}
		hrOn := fitnessFeatureOn(rt, sensorFeatureHR)
		if win == nil {
			if delay, bench, ok := takeHRRequest(); ok && (bench != hrBenchNow || hrNowWanted()) {
				setNextHR(boot.Add(delay))
				hrBenchRun = bench
				hrRestStop()
			}
			// Motion ends the rest of a sensor that found no wrist.
			if hrRestDue(boot) {
				setNextHR(boot)
			}
			// A workout has just come on screen: do not wait for the slow clock.
			if soon := winStart.Add(hrWorkoutInterval); !hrIsResting() && phoneWorkoutLive(boot) && (*nextHR).After(soon) && (*nextHR).Before(boot.Add(hrNever/2)) && !fitnessOnCharger() {
				setNextHR(soon)
			}
		}
		if win == nil && hrOn && !boot.Before(*nextHR) && hrBenchRun == hrBenchNone && fitnessOnCharger() {
			hrStatus.Lock()
			hrStatus.chargerSkips++
			hrStatus.Unlock()
			if stepID != 0 || tiltID != 0 {
				// The cradle covers the sensor: wait for motion, not for the clock.
				hrRestPark(boot)
				setNextHR(boot.Add(hrNever))
			} else {
				setNextHR(boot.Add(hrChargerRecheck))
			}
		}
		if win == nil && hrOn && !boot.Before(*nextHR) {
			win, winStart = &hrWindowState{}, boot
			win.stepsAtStart, win.haveSteps = currentStepTotal()
			probeDone = hrBenchRun == hrBenchForce
			winLen = hrWindow
			if hrBenchRun == hrBenchNow {
				winLen = hrWindowNow
			}
			hrNowBegin(boot, winLen)
			hrLiveBegin()
			if probeDone {
				hrLiveFound()
			}
			if probeDone {
				hrEndAt.Store(boot.Add(winLen).UnixNano())
			} else {
				hrEndAt.Store(boot.Add(hrProbe).UnixNano())
			}
			for _, s := range hrWindowSensors {
				var id uint32
				var err error
				if s.name == "ppg sensor" {
					id, err = sess.startWith(s.name, s.mode, hrBatchSlot, int64(hrBatchLatency))
					if err != nil {
						logf("warn", "heart-rate window: PPG batching refused (%v); plain request", err)
						id, err = sess.start(s.name, s.mode)
					}
				} else {
					id, err = sess.start(s.name, s.mode)
				}
				if err == nil {
					winIDs = append(winIDs, id)
				} else {
					logf("warn", "heart-rate window: subscribe %s: %v", s.name, err)
				}
			}
			if len(winIDs) == 0 {
				hrLiveEnd()
				win, hrBenchRun, probeDone = nil, hrBenchNone, true
				hrEndAt.Store(0)
				hrNowFinish(hrNowBusy, 0)
				setNextHR(boot.Add(hrInterval))
			}
		}
		if win != nil && hrOn && probeDone && hrBenchRun == hrBenchNow && winLen < hrWindowNowMax &&
			boot.Sub(winStart) >= winLen && !win.settled() {
			winLen = hrWindowNowMax // no value yet: the wearer may still come to rest
			hrNowExtend(winLen)
			hrEndAt.Store(winStart.Add(winLen).UnixNano())
		}
		if win != nil && (!hrOn || boot.Sub(winStart) >= winLen) {
			// Put on the charger during the window: not on the wrist.
			endWindow(hrOn && (hrBenchRun != hrBenchNone || !fitnessOnCharger()))
		}
		if win != nil && !probeDone && boot.Sub(winStart) >= hrProbe {
			found, enough, detail := win.wristVerdict()
			switch {
			case found:
				// A wrist: the window runs its full length.
				win.setProbe(detail)
				logf("info", "heart-rate search: wrist found %s after the start (%s)", boot.Sub(winStart).Truncate(time.Millisecond), detail)
				probeDone = true
				hrRestFound()
				hrNowFound()
				hrLiveFound()
				hrEndAt.Store(winStart.Add(winLen).UnixNano())
			case enough || boot.Sub(winStart) >= hrProbeLate:
				endSearch(detail)
			}
		}
		steps.tick(now, false)
		if win == nil && !hubCheckAt.IsZero() && !boot.Before(hubCheckAt) {
			hubCheckAt = time.Time{}
			on, err := stopOrphanSamplings(sess, logf)
			switch {
			case err != nil:
				logf("warn", "hub: check of the active sensors: %v", err)
			case on != hubOn:
				hubOn = on
				logf("info", "hub: sensors on (period/latency): %s", on)
			}
		}

		deadline := now.Add(time.Second)
		if win != nil {
			limit := winLen
			if !probeDone {
				limit = hrProbe
				if boot.Sub(winStart) >= hrProbe {
					limit = hrProbeLate
				}
			}
			if left := limit - boot.Sub(winStart); left < time.Second {
				deadline = now.Add(max(left, 0))
			}
		}
		if until, waiting := wristFace.waiting(); waiting {
			if left := until.Sub(boot); now.Add(left).Before(deadline) {
				deadline = now.Add(max(left, 0))
			}
		}
		kind, payload, err := sess.u.receive(deadline)
		if err == syscall.ETIMEDOUT {
			continue
		}
		if err != nil {
			return true, err
		}
		if kind != usfCompact {
			continue
		}
		sampling, _, values, samples, ok := usfParseCompact(payload, uint32(fitnessClient))
		if !ok {
			continue
		}
		sensor, known := sess.active[sampling]
		hubFrames.note(hubFrameKind(sampling, stepID, tiltID, gazeID, gravID, known, sensor.name))
		switch {
		case sampling == gravID && gravID != 0:
			for i := len(samples) - 1; i >= 0; i-- {
				x, y, z, ok := gravityVector(samples[i].body)
				if !ok {
					continue
				}
				light, kind, line := wristFace.answer(bootTime(), x, y, z)
				stopGravity()
				if line != "" {
					appendBatteryLog(rt, line)
					logf("info", "%s", line)
				}
				if light {
					lightForRaise(kind)
				}
				break
			}
		case sampling == stepID && stepID != 0:
			for _, s := range samples {
				if c := binary.LittleEndian.Uint64(s.body); c < math.MaxUint32 {
					steps.observe(c, time.Now())
					if haveStepRaw && c != stepRaw {
						hrMotion()
					}
					stepRaw, haveStepRaw = c, true
				}
			}
		case (sampling == tiltID && tiltID != 0) || (sampling == gazeID && gazeID != 0):
			tracker, kind := wristWatch, "tilt"
			if sampling == gazeID {
				tracker, kind = gazeWatch, "gaze"
			}
			hrMotion() // any report of a motion sensor, a raise or a lowering
			if win != nil {
				win.noteMotion()
			}
			for _, smp := range samples {
				on, logRaw := tracker.observe(time.Now(), smp.body)
				wake, hold := false, false
				switch {
				case !on:
				case kind == "tilt":
					wake, hold = wristDecider.tilt(time.Now())
				default:
					wake = wristDecider.gaze(time.Now())
				}
				if logRaw {
					appendBatteryLog(rt, fmt.Sprintf("wrist %s event: stamp=%d words=[%s] wake=%v hold=%v",
						kind, smp.stamp, wristWords(smp.body), wake, hold))
				}
				if hold && rt != nil && rt.power != nil {
					releaseHold() // an earlier hold may have expired on its own
					holdLock = rt.power.AcquireWakeLock("wrist", "tilt waits for gaze", wristGazeWait)
				}
				if wake && fitnessOnCharger() {
					// On the cradle a raise is the cradle being moved.
					wake = false
					wristChargerSkips.Add(1)
				}
				if wake {
					releaseHold()
					if !beginFace(kind, false) {
						lightForRaise(kind)
					}
				}
			}
			if wristWatch.chatty() || gazeWatch.chatty() {
				logf("warn", "wrist raise: a gesture sensor reports too fast; off for %s", wristRetry)
				stopWrist()
				tiltRetryAt = bootTime().Add(wristRetry)
				wristWatch.setSubscribed(false, 0, errors.New("reported too fast"))
			}
		case win != nil && known && strings.EqualFold(sensor.name, "ppg sensor"):
			for _, s := range samples {
				vals := make([]float32, values)
				for i := range vals {
					vals[i] = math.Float32frombits(binary.LittleEndian.Uint32(s.body[i*4:]))
				}
				win.addStamped(time.Now(), s.stamp, vals)
			}
		case win != nil && known && strings.EqualFold(sensor.name, "low latency off body detect"):
			for _, s := range samples {
				if len(s.body) >= 4 {
					win.setOffBody(math.Float32frombits(binary.LittleEndian.Uint32(s.body)))
				}
			}
		case !known:
			hrStatus.Lock()
			hrStatus.strayFrames++
			hrStatus.Unlock()
		}
	}
}
