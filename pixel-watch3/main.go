//go:build linux

package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

//go:embed demo.json
var demoEvents []byte

type osRuntime struct {
	rootCtx  context.Context
	logs     *RingLog
	privacy  *PrivacyPolicy
	sup      *Supervisor
	store    *StateStore
	bus      *EventBus
	navSteps navStepTracker
	clock    *ClockManager
	alarms   *AlarmManager
	watchdog *WatchdogManager
	power    *PowerManager
	input    *InputManager
	display  *DisplayManager
	haptics  *HapticsManager
	net      *NetworkManager
	usb      *USBGadgetManager
	sensors  *SensorManager
	thermal  *ThermalManager
	media    *MediaManager
	workouts *WorkoutManager
	nav      *RoadstrLiteEngine
	updater  *UpdateManager
	pay      *payManager // the payment card (nfc_pay.go)
	quota    *StorageQuotaManager
	ui       *WatchUIShell
	signer   *NIP46Manager
	relays   *RelayPool
	outbox   *ActionOutbox
	sync     *NostrSyncService
	ipc      *IPCServer
	console  *consoleGuard
	apps     *watchApps  // installed apps
	pairing  *pairingHub // the owner's pairing window for a phone

	// powerCtl restarts or powers off the watch for the power menu. It is only
	// set by the real boot path; tests and host tools leave it nil.
	powerCtl func(off bool) error

	// linkSeenNS is the monotonic time (ns, monoNow) of the last frame received
	// from the companion; 0 = none yet.
	linkSeenNS atomic.Int64
	// ble is the running GATT server, nil until the companion link starts. Its
	// authenticated session is what the UI shows as "phone connected".
	ble atomic.Pointer[HCIGATTServer]

	// bootWaits: the autostart brings the hardware up after the shell
	// starts; the shell's breathing logo waits for it (ui_intro.go).
	bootWaits bool
	bootDone  atomic.Bool // the autostart reached the usable point
}

// touchLink records inbound companion traffic.
func (rt *osRuntime) touchLink() {
	if rt != nil {
		rt.linkSeenNS.Store(int64(monoNow()) + 1)
	}
}

// companionLinked reports whether the phone holds an authenticated session, or
// (no server, e.g. tests) sent anything within window. The app is silent while
// it is in the background, so traffic alone said "not connected" on 2026-12-12
// while the link had been up for hours.
func (rt *osRuntime) companionLinked(window time.Duration) bool {
	if rt == nil {
		return false
	}
	if srv := rt.ble.Load(); srv != nil && srv.Authenticated() {
		return true
	}
	seen := rt.linkSeenNS.Load()
	return seen != 0 && monoNow()-time.Duration(seen-1) <= window
}

func newOSRuntime(ctx context.Context, kmsg string) *osRuntime {
	return newOSRuntimeWithLogs(ctx, newRingLog(defaultLogCap, kmsg))
}

// ensureAutoSleepAtBoot returns the stored config with auto sleep on. Auto sleep
// is only ever turned off for a while (see PowerManager), so a stored "off"
// from before the last boot does not carry over: a day without it cost about
// half the battery on 2026-12-12.
func ensureAutoSleepAtBoot(store *StateStore, logs *RingLog) OSConfig {
	cfg := store.Config()
	if cfg.AutoSuspend {
		return cfg
	}
	next, err := store.UpdateConfig(func(c *OSConfig) error { c.AutoSuspend = true; return nil })
	if err != nil {
		return cfg
	}
	if logs != nil {
		logs.Log("notice", "power", "auto sleep was left off: switched back on at boot to save the battery")
	}
	return next
}

func newOSRuntimeWithLogs(ctx context.Context, logs *RingLog) *osRuntime {
	if logs == nil {
		logs = newRingLog(defaultLogCap, "")
	}
	sup := newSupervisor(ctx, logs)
	privacy := newPrivacyPolicy(logs)
	store := newStateStore(defaultStateDir, fallbackStateDir, logs)
	bus := newEventBus(defaultBusHistoryCap, logs)
	cfg := store.Config()
	cfg = ensureAutoSleepAtBoot(store, logs)
	clock := newClockManager(defaultRTCDevice, defaultNTPServer, os.Getpid() == 1, logs)
	clock.SetPrivacyPolicy(privacy)
	clock.SetEventBus(bus)
	power := newPowerManager(cfg.toPowerConfig(), defaultPowerSupplyDir, defaultBacklightDir, nil, logs)
	power.SetAutoSleepLapsedHook(func(time.Duration) {
		// The power manager switched it back on in memory; keep the stored setting in step.
		_, _ = store.UpdateConfig(func(c *OSConfig) error { c.AutoSuspend = true; return nil })
	})
	input := newInputManager(defaultInputDir, defaultSysInputDir, power, logs)
	input.crownOn = func() bool {
		mode := store.CrownMode()
		return mode != "" && mode != crownOff
	}
	display := newDisplayManager(defaultFBDevice, logs)
	haptics := newHapticsManager(defaultVibratorDir, defaultInputDir, defaultSysInputDir, !cfg.HapticsMuted, logs)
	haptics.SetStrength(cfg.hapticsStrength())
	rt := &osRuntime{
		rootCtx: ctx,
		logs:    logs,
		privacy: privacy,
		sup:     sup,
		store:   store,
		bus:     bus,
		clock:   clock,
		power:   power,
		input:   input,
		display: display,
		haptics: haptics,
		signer:  newNIP46Manager(store),
		relays:  newRelayPool(),
		pairing: newPairingHub(),
	}
	rt.alarms = newAlarmManager(rt)
	rt.net = newNetworkManager(rt, defaultSysNetDir, defaultResolvConf)
	rt.usb = newUSBGadgetManager(defaultConfigFSDir, defaultUDCDir, "/dev")
	rt.sensors = newSensorManager(rt, defaultIIODir)
	rt.thermal = newThermalManager(rt, defaultThermalDir)
	rt.media = newMediaManager(rt, filepath.Join(defaultStateDir, "media"), defaultMediaQuotaB)
	rt.workouts = newWorkoutManager(rt)
	rt.nav = newRoadstrLiteEngine(rt, filepath.Join(defaultStateDir, mapsDirName), defaultMapQuotaB)
	rt.updater = newUpdateManager(rt, filepath.Join(defaultStateDir, updateStagingDirName), updateBoard(), "seluna-5.28-15165501", osVersion, osVersionCode(osVersion), updateKey(rt.logs))
	rt.pay = newPayManager(defaultStateDir, rt.logs)
	rt.quota = newStorageQuotaManager(defaultStateDir, 0, 0)
	rt.watchdog = newWatchdogManager(rt, defaultPstoreDir, watchdogCmdlineEnabled())
	rt.outbox = newActionOutbox(rt)
	rt.apps = &watchApps{rt: rt}
	rt.ui = newWatchUIShell(rt)
	rt.pay.onEvent = rt.ui.payEvent
	rt.ui.boost = newCPUBooster(cpufreqDir)
	// Voice: dictation and calls report to the screen; audio logs to the ring.
	watchAudio.logs = rt.logs
	voiceLog = func(format string, args ...any) { rt.logs.Log("info", "dictation", format, args...) }
	rt.ui.installCallHooks(phoneCalls)
	callsPairRequest = rt.requestCallsPairing
	ui := rt.ui
	voice.onChange = func() {
		ui.mu.Lock()
		ui.dirty = true
		ui.mu.Unlock()
	}
	rt.sync = newNostrSyncService(rt, defaultSyncInterval)
	rt.ipc = newIPCServer(defaultBusSocketPath, rt)
	rt.console = newConsoleGuard(defaultStateDir)
	rt.wireSubsystems()
	return rt
}

func (rt *osRuntime) wireSubsystems() {
	ctx := rt.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if rt.power != nil {
		rt.power.SetPanelProbe(func() bool { return rt.display != nil && rt.display.Info().Blanked })
		rt.power.SetOnStateChange(func(from, to PowerState) {
			if rt.display != nil {
				// A refused switch is not final: the power manager sees the panel
				// out of step with the state at its next step and asks again.
				if err := rt.display.SetBlank(to == PowerOff || to == PowerSuspended); err != nil && rt.logs != nil {
					rt.logs.Log("warn", "display", "panel switch for state %s failed: %v", to, err)
				}
			}
			if rt.bus != nil {
				rt.bus.Publish(OSEvent{
					Topic:  "power",
					Type:   "state_change",
					Source: "power-mgr",
					Payload: map[string]any{
						"from": string(from),
						"to":   string(to),
					},
				})
			}
		})
	}
	if rt.haptics != nil && rt.store != nil {
		store := rt.store
		rt.haptics.SetNotificationGate(func() bool { return store.Config().DoNotDisturb })
		rt.haptics.SetCallRinging(func() bool { return rt.ui != nil && rt.ui.IncomingCallRinging() })
	}
	if rt.input != nil && rt.ui != nil {
		// The shell takes hardware input straight from the input manager: touch
		// points arrive at 100+ Hz and must not go through the bus.
		rt.input.OnEvent(rt.ui.OnInput)
	}
	if rt.input != nil && rt.bus != nil {
		rt.input.OnEvent(func(ev WatchInputEvent) {
			if ev.Kind.isPointer() {
				return // continuous touch goes straight to the UI, not the bus
			}
			rt.bus.Publish(OSEvent{
				Topic:  "input",
				Type:   string(ev.Kind),
				Source: "input-mgr",
				Payload: map[string]any{
					"device":     ev.Device,
					"x":          ev.X,
					"y":          ev.Y,
					"direction":  ev.Direction,
					"delta":      ev.Delta,
					"button":     ev.Button,
					"long_press": ev.LongPress,
				},
			})
		})
	}
	if rt.bus != nil {
		rt.bus.SetHook("notification-router", func(ev OSEvent) {
			if ev.Topic == "nav" && ev.Type == "update" && navStepIsNew(ev) && rt.power != nil {
				rt.power.NotifyActivity("nav") // a new instruction lights the screen
			}
			if ev.Topic != "notification" || ev.Type == "dismiss" {
				return
			}
			alert := alertFromNotificationEvent(ev)
			if rt.store != nil {
				_ = rt.store.AppendAlert(alert)
			}
			if quietUpdate(ev) {
				return
			}
			// Do Not Disturb keeps the alert (it is in the notification centre) but
			// neither wakes the screen nor buzzes.
			dnd := rt.store != nil && rt.store.Config().DoNotDisturb && alert.Category != "health"
			if rt.power != nil && !dnd {
				rt.power.NotifyActivity("notification:" + alert.Category)
			}
			if rt.ui == nil && rt.display != nil {
				var snap PowerSnapshot
				if rt.power != nil {
					snap = rt.power.Snapshot()
				}
				svcCount := 0
				if rt.sup != nil {
					svcCount = len(rt.sup.Snapshot())
				}
				now := time.Now()
				if rt.clock != nil {
					now = rt.clock.LocalTime(now)
				}
				_ = rt.display.RenderStatusCard(now, snap, svcCount, alert.BadgeText())
			}
		})
		rt.bus.SetHook("ui-shell-router", func(ev OSEvent) {
			if rt.ui != nil {
				rt.ui.HandleBusEvent(ev)
			}
		})
		hapticCh := make(chan OSEvent, 8)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case ev := <-hapticCh:
					if rt.haptics != nil {
						rt.haptics.HandleBusEvent(ev)
					}
				}
			}
		}()
		rt.bus.SetHook("haptics-router", func(ev OSEvent) {
			select {
			case hapticCh <- ev:
			default:
			}
		})
		if rt.privacy.DirectNetworkAllowed() {
			rt.bus.SetHook("clock-net-sync", func(ev OSEvent) {
				if ev.Topic != "network" || ev.Type != "online" {
					return
				}
				if rt.clock != nil && !rt.clock.Status().Synced {
					go func() {
						syncCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
						defer cancel()
						_, _ = rt.clock.SyncSNTP(syncCtx, "")
					}()
				}
				if rt.outbox != nil && len(rt.outbox.List()) > 0 {
					go func() {
						flushCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
						defer cancel()
						_, _, _ = rt.outbox.Flush(flushCtx)
					}()
				}
			})
		}
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == appTrialArg {
		os.Exit(runAppTrial(os.Stdin, os.Stdout))
	}
	if os.Getpid() == 1 {
		runInit()
		return
	}
	rt := newOSRuntime(context.Background(), "")
	if err := runWithRuntime(os.Stdout, os.Args[1:], rt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func watchdogCmdlineEnabled() bool {
	if os.Getpid() != 1 {
		return false
	}
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return false
	}
	for _, field := range strings.Fields(string(cmdline)) {
		if field == "spellbound.watchdog=1" {
			return true
		}
	}
	return false
}

func runInit() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Mount /proc early so first-boot trial mode can inspect /proc/cmdline immediately.
	if err := syscall.Mount("proc", "/proc", "proc", syscall.MS_NOSUID|syscall.MS_NOEXEC|syscall.MS_NODEV, ""); err != nil && !errors.Is(err, syscall.EBUSY) {
		fmt.Fprintln(os.Stderr, "/proc", err)
	}
	var cmdlineStr string
	if cmdline, err := os.ReadFile("/proc/cmdline"); err == nil {
		cmdlineStr = string(cmdline)
		if duration := trialDuration(cmdlineStr); duration > 0 {
			if err := syscall.Mount("sysfs", "/sys", "sysfs", syscall.MS_NOSUID|syscall.MS_NOEXEC|syscall.MS_NODEV, ""); err != nil && !errors.Is(err, syscall.EBUSY) {
				fmt.Fprintln(os.Stderr, "/sys", err)
			}
			runBootTrial(duration)
			for {
				time.Sleep(time.Hour)
			}
		}
	}

	// Mount /proc, /sys, /dev, /run, /tmp, pstore and configfs BEFORE probing
	// display, power, thermal, input, RTC or watchdog devices in newOSRuntime.
	logs := newRingLog(defaultLogCap, kmsgPath)
	bootstrapPID1(logs)
	armAppTrials()
	m2Stage := m2StageFromCmdline(cmdlineStr)
	if m2Stage != "" {
		if safetyDur := safetyRebootDuration(cmdlineStr); safetyDur > 0 {
			logs.Log("notice", "init", "M2 safety auto-reboot armed early for %s", safetyDur)
			go func() {
				timer := time.NewTimer(safetyDur)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
					writeTrialKmsg("SPELLBOUND_M2_SAFETY_REBOOT")
					_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART)
				}
			}()
		}
		loaded, failed, err := loadVendorStageModules(m2Stage, "/lib/modules", func(msg string) {
			logs.Log("warn", "m2-mod", "%s", msg)
		})
		if err != nil {
			logs.Log("warn", "m2-mod", "stage %s: %v", m2Stage, err)
		} else {
			logs.Log("notice", "m2-mod", "loaded stage %s modules: ok=%d fail=%d", m2Stage, loaded, failed)
		}
		// Give newly probed USB/power/DRM devices a brief moment to register in devtmpfs/sysfs.
		time.Sleep(500 * time.Millisecond)
	}

	if autostartEnabled(cmdlineStr) {
		// Mount persistent state before the runtime reads it.
		if err := mountUserdataState(defaultStateDir, func(format string, args ...any) {
			logs.Log("notice", "data", format, args...)
		}); err != nil {
			logs.Log("warn", "data", "persistent state unavailable, staying in RAM: %v", err)
		}
	}
	rt := newOSRuntimeWithLogs(ctx, logs)
	if userdataMounted {
		rt.clock.SetRTCOffsetFile(filepath.Join(defaultStateDir, "clock", "rtc_offset.json"))
		rt.clock.SetWallFloorFiles(
			filepath.Join(defaultStateDir, "clock", "rtc_offset.json"),
			filepath.Join(defaultStateDir, "power", "battery.log"),
		)
	}
	_ = rt.clock.RestoreFromRTC()
	rt.watchdog.RecordBootStart()
	startZombieReaper(ctx, rt.logs)
	rt.bootWaits = autostartEnabled(cmdlineStr)
	registerCoreServices(rt)
	rt.sup.StartAll()
	_ = rt.display.RenderStatusCard(rt.clock.LocalTime(time.Now()), rt.power.Snapshot(), len(rt.sup.Snapshot()), "BOOT OK")

	if m2Stage != "" {
		go serveUSBSerialConsole(ctx, rt)
	}
	if autostartEnabled(cmdlineStr) {
		go runAutostart(rt)
	}

	// Handle shutdown signals cleanly when running as PID 1.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		select {
		case <-ctx.Done():
			return
		case sig := <-sigCh:
			rt.logs.Log("notice", "init", "received signal %s", sig)
			_ = rt.watchdog.Disarm()
			_ = gracefulShutdown(rt.sup, rt.logs, syscall.LINUX_REBOOT_CMD_POWER_OFF)
		}
	}()

	rt.powerCtl = func(off bool) error {
		cmd := syscall.LINUX_REBOOT_CMD_RESTART
		if off {
			cmd = syscall.LINUX_REBOOT_CMD_POWER_OFF
		}
		rt.updater.awaitWrite(time.Minute)
		_ = rt.watchdog.Disarm()
		return gracefulShutdown(rt.sup, rt.logs, cmd)
	}
	rt.updater.restart = func() error { return rt.powerCtl(false) }
	rt.power.SetOnBatteryEmpty(func(bat BatteryInfo) {
		appendBatteryLog(rt, fmt.Sprintf("battery empty at %d mV: powering off", bat.VoltageMV))
		if err := rt.powerCtl(true); err != nil {
			rt.logs.Log("err", "power", "power off failed: %v", err)
		}
	})

	fmt.Println("SpellboundOS / Linux ARM64")
	_ = runWithRuntime(os.Stdout, nil, rt)
	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("spellbound> ")
		if !scanner.Scan() {
			break
		}
		args := strings.Fields(scanner.Text())
		var err error
		if len(args) == 1 && args[0] == "poweroff" {
			_ = rt.watchdog.Disarm()
			err = gracefulShutdown(rt.sup, rt.logs, syscall.LINUX_REBOOT_CMD_POWER_OFF)
		} else if len(args) == 1 && args[0] == "reboot" {
			_ = rt.watchdog.Disarm()
			err = gracefulShutdown(rt.sup, rt.logs, syscall.LINUX_REBOOT_CMD_RESTART)
		} else if len(args) > 0 {
			err = runWithRuntime(os.Stdout, args, rt)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	for {
		// Linux requires PID 1 to stay alive after console EOF.
		time.Sleep(time.Hour)
	}
}

func registerCoreServices(rt *osRuntime) {
	_ = rt.sup.Register(ServiceSpec{
		Name:        "ipc-bus",
		Description: "Local Unix domain socket OS event bus (/run/spellbound/bus.sock)",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.ipc.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "power-mgr",
		Description: "Battery monitor, backlight, wake locks and suspend",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.power.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "input-mgr",
		Description: "Linux evdev touch, crown and side button router",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.input.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "alarm-mgr",
		Description: "Offline standalone watch alarms, countdown timer, and stopwatch",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.alarms.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "ui-shell",
		Description: "Circular OLED watch UI compositor and overlay manager",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.ui.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "nostr-sync",
		Description: "Power-aware Outkast/Mialuna and Roadstr background sync",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.sync.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "net-mgr",
		Description: "Network link monitor and Wi-Fi control manager",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.net.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "sensor-mgr",
		Description: "Linux IIO steps, HR, ambient light and wrist-raise monitor",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.sensors.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "thermal-mgr",
		Description: "Wrist/SoC thermal zone monitor and OLED brightness guard",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.thermal.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "watchdog-mgr",
		Description: "Hardware watchdog keepalive and boot-health tracker",
		Restart:     RestartAlways,
		Autostart:   true,
		Run:         rt.watchdog.Run,
	})
	_ = rt.sup.Register(ServiceSpec{
		Name:        "sys-health",
		Description: "Kernel and memory health monitor",
		Restart:     RestartAlways,
		Autostart:   true,
		Run: func(ctx context.Context) error {
			rt.logs.Log("info", "sys-health", "system monitor ready")
			ticker := time.NewTicker(60 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
					info := readSystemInfo()
					rt.logs.Log("info", "sys-health", "uptime=%s free_ram=%dMiB procs=%d",
						info.Uptime, info.FreeRAMBytes/(1024*1024), info.Procs)
				}
			}
		},
	})
}

func run(out io.Writer, args []string) error {
	if len(args) > 1 && args[0] == "apps" {
		if tool, ok := appTools[args[1]]; ok {
			return tool(out, args[2:]) // a developer's PC: nothing of the watch is needed
		}
	}
	return runWithRuntime(out, args, newOSRuntime(context.Background(), ""))
}

func runWithRuntime(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		fmt.Fprintln(out, "demo | feed <relay> <npub-or-hex> | road <relay> <geohash> [geohash...]")
		fmt.Fprintln(out, "notifications <relay> <Label=npub> [Label=npub...]")
		fmt.Fprintln(out, "companion provision <archive> | companion serve <archive>")
		fmt.Fprintln(out, "sys status | sys log [limit] | svc list | svc start|stop|restart <name>")
		fmt.Fprintln(out, "power status | wake | brightness <1-100> | suspend [--force] | wakelock ...")
		fmt.Fprintln(out, "input devices | recent | inject ... | display info | blank on|off | test-card [ppm]")
		fmt.Fprintln(out, "ui status | screen <home|alerts|road|settings> | render <ppm>")
		fmt.Fprintln(out, "face status | reset | rollback | fx status | play <zap|like|comment|mention> [client] [sats] [ppm]")
		fmt.Fprintln(out, "config show | set <k> <v> | reset | bus history [n] | alerts | publish <topic> <type> [k=v...]")
		fmt.Fprintln(out, "signer status | pair <bunker://...> | clear | connect | ping | pubkey | sync status | now | relay list|add|remove|health")
		fmt.Fprintln(out, "diag hardware [--json] | diag partitions | diag save [path]")
		fmt.Fprintln(out, "haptics status | mute | unmute | play <pattern> [sats] | net status | net wifi ...")
		fmt.Fprintln(out, "audio status | warm | mic-test [seconds] [mic|call] | helper-log | calls status | on | off | pair | forget")
		fmt.Fprintln(out, "clock status | sync [host:port] | rtc | alarm list|add|remove|toggle | timer ... | stopwatch ...")
		fmt.Fprintln(out, "media status | mode | scan | library | play | pause | next | prev | seek | speed | sleep | bookmark")
		fmt.Fprintln(out, "workout status | start | pause | resume | finish | list | export | delete | health status | summary | delete-all")
		fmt.Fprintln(out, "nav status | poi [query] | route <region> <from> <to> [walking|cycling|hiking] | render <ppm>")
		fmt.Fprintln(out, "update status | abort | storage status | cleanup")
		fmt.Fprintln(out, "apps list | info <file> | open <id> | close | remove <id> | load <base64> | install")
		fmt.Fprintln(out, "apps (on a PC) pack | check | shot | events | verify | bundle: docs/WATCH_APPS.md")
		fmt.Fprintln(out, "privacy status | console status | console setup | console pin set <passphrase> | console pin clear | unlock <passphrase> | lock")
		fmt.Fprintln(out, "outbox list | react <id> <pub> [g] | reply <id> <pub> <txt> | vote <id> <still|gone> | flush | clear")
		fmt.Fprintln(out, "sensors status | sample | thermal status | sample | boot status | mark-healthy | pet | crashes | usb status | setup | teardown")
		if os.Getpid() == 1 {
			fmt.Fprintln(out, "reboot | poweroff")
		}
		return nil
	}
	switch args[0] {
	case "apps":
		return runAppsCommand(out, args[1:], rt)
	case "audio":
		return runAudioCommand(out, args[1:])
	case "calls":
		return runCallsCommand(out, rt, args[1:])
	case "companion":
		return runCompanionWithRuntime(out, args[1:], rt)
	case "console":
		var guard *consoleGuard
		if rt != nil {
			guard = rt.console
		}
		if len(args) == 2 && args[1] == "setup" {
			if rt == nil || rt.ui == nil {
				return errors.New("watch screen unavailable")
			}
			if err := rt.ui.OfferConsoleSetup(); err != nil {
				return err
			}
			fmt.Fprintln(out, "The question is on the watch screen.")
			return nil
		}
		return runConsoleCommand(out, args[1:], guard)
	case "sys":
		return runSysCommand(out, args[1:], rt)
	case "svc":
		return runSvcCommand(out, args[1:], rt)
	case "power":
		return runPowerCommand(out, args[1:], rt)
	case "input":
		return runInputCommand(out, args[1:], rt)
	case "display":
		return runDisplayCommand(out, args[1:], rt)
	case "ui":
		return runUICommand(out, args[1:], rt)
	case "face":
		return runFaceCommand(out, args[1:], rt)
	case "fx":
		return runFxCommand(out, args[1:], rt)
	case "config":
		return runConfigCommand(out, args[1:], rt)
	case "bus":
		return runBusCommand(out, args[1:], rt)
	case "signer":
		return runSignerCommand(out, args[1:], rt)
	case "sync":
		return runSyncCommand(out, args[1:], rt)
	case "relay":
		return runRelayCommand(out, args[1:], rt)
	case "diag":
		return runDiagCommandWithRuntime(out, args[1:], rt)
	case "haptics":
		return runHapticsCommand(out, args[1:], rt)
	case "net":
		return runNetCommand(out, args[1:], rt)
	case "clock":
		return runClockCommand(out, args[1:], rt)
	case "alarm":
		return runAlarmCommand(out, args[1:], rt)
	case "timer":
		return runTimerCommand(out, args[1:], rt)
	case "stopwatch":
		return runStopwatchCommand(out, args[1:], rt)
	case "media":
		return runMediaCommand(out, args[1:], rt)
	case "workout":
		return runWorkoutCommand(out, args[1:], rt)
	case "health":
		return runHealthCommand(out, args[1:], rt)
	case "nav":
		return runNavCommand(out, args[1:], rt)
	case "pay":
		return runPayCommand(out, args[1:], rt.pay)
	case "update":
		return runUpdateCommand(out, args[1:], rt)
	case "storage":
		return runStorageCommand(out, args[1:], rt)
	case "privacy":
		return runPrivacyCommand(out, args[1:], rt)
	case "outbox":
		return runOutboxCommand(out, args[1:], rt)
	case "sensors":
		return runSensorsCommand(out, args[1:], rt)
	case "thermal":
		return runThermalCommand(out, args[1:], rt)
	case "boot":
		return runBootCommand(out, args[1:], rt)
	case "usb":
		return runUSBCommand(out, args[1:], rt)
	}

	now := nostr.Timestamp(time.Now().Unix())
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	switch args[0] {
	case "demo":
		if len(args) != 1 {
			return errors.New("usage: demo")
		}
		return showDemo(out)
	case "feed":
		if len(args) != 3 {
			return errors.New("usage: feed <relay> <npub-or-hex>")
		}
		if rt != nil && rt.privacy != nil {
			if err := rt.privacy.CheckDirectNetwork("cli.feed", args[1]); err != nil {
				return err
			}
		}
		author, err := parseAuthor(args[2])
		if err != nil {
			return err
		}
		events, err := queryRelay(ctx, args[1], nostr.Filter{
			Authors: []nostr.PubKey{author}, Kinds: []nostr.Kind{1}, Until: now, Limit: 12,
		})
		if err != nil {
			return err
		}
		showNotes(out, events)
	case "notifications":
		if len(args) < 3 {
			return errors.New("usage: notifications <relay> <Label=npub> [Label=npub...]")
		}
		if rt != nil && rt.privacy != nil {
			if err := rt.privacy.CheckDirectNetwork("cli.notifications", args[1]); err != nil {
				return err
			}
		}
		ids, err := parseIdentities(args[2:])
		if err != nil {
			return err
		}
		items, err := watchNotifications(ctx, args[1], ids, now)
		if err != nil {
			return err
		}
		showNotifications(out, items)
	case "road":
		if len(args) < 3 || len(args) > 11 {
			return errors.New("usage: road <relay> <one to nine geohashes>")
		}
		if rt != nil && rt.privacy != nil {
			if err := rt.privacy.CheckDirectNetwork("cli.road", args[1]); err != nil {
				return err
			}
		}
		for _, cell := range args[2:] {
			if len(cell) < 4 || len(cell) > 6 || strings.ContainsFunc(cell, func(r rune) bool {
				return !strings.ContainsRune("0123456789bcdefghjkmnpqrstuvwxyz", r)
			}) {
				return errors.New("use geohashes of four to six lowercase characters")
			}
		}
		reports, votes, err := fetchRoadEvents(ctx, args[1], args[2:], now)
		if err != nil {
			return err
		}
		showRoad(out, reports, votes, now)
	default:
		return errors.New("unknown command, enter help")
	}
	return nil
}

func runSysCommand(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) == 0 {
		return errors.New("usage: sys status | sys log [limit]")
	}
	switch args[0] {
	case "status":
		if len(args) != 1 {
			return errors.New("usage: sys status")
		}
		var services []ServiceStatus
		if rt != nil && rt.sup != nil {
			services = rt.sup.Snapshot()
		}
		formatSystemStatus(out, readSystemInfo(), services)
		return nil
	case "log":
		limit := 32
		if len(args) == 2 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n <= 0 {
				return errors.New("usage: sys log [positive-limit]")
			}
			limit = n
		} else if len(args) > 2 {
			return errors.New("usage: sys log [limit]")
		}
		if rt == nil || rt.logs == nil {
			return nil
		}
		entries := rt.logs.Entries(limit)
		if len(entries) == 0 {
			fmt.Fprintln(out, "No log entries.")
			return nil
		}
		for _, e := range entries {
			fmt.Fprintf(out, "%s [%s] %s: %s\n",
				e.Timestamp.Format(time.RFC3339), e.Level, e.Source, e.Message)
		}
		return nil
	default:
		return errors.New("usage: sys status | sys log [limit]")
	}
}

func runSvcCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.sup == nil {
		return errors.New("supervisor unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "list") {
		services := rt.sup.Snapshot()
		if len(services) == 0 {
			fmt.Fprintln(out, "No services registered.")
			return nil
		}
		for _, svc := range services {
			fmt.Fprintf(out, "%-18s %-9s restarts=%d %s\n", svc.Name, svc.State, svc.Restarts, svc.Description)
		}
		return nil
	}
	if len(args) != 2 {
		return errors.New("usage: svc list | svc start|stop|restart <name>")
	}
	switch args[0] {
	case "start":
		return rt.sup.Start(args[1])
	case "stop":
		return rt.sup.Stop(args[1], 3*time.Second)
	case "restart":
		return rt.sup.Restart(args[1], 3*time.Second)
	default:
		return errors.New("usage: svc list | svc start|stop|restart <name>")
	}
}

func parseAuthor(input string) (nostr.PubKey, error) {
	if len(input) == 64 {
		return nostr.PubKeyFromHex(input)
	}
	if len(input) == 63 && strings.HasPrefix(strings.ToLower(input), "npub1") {
		_, value, err := nip19.Decode(input)
		if key, ok := value.(nostr.PubKey); err == nil && ok {
			return key, nil
		}
	}
	return nostr.PubKey{}, errors.New("expected a public npub or a hex public key")
}

func preview(content string) string {
	runes := []rune(content)
	if len(runes) > 160 {
		content = string(runes[:160]) + "…"
	}
	return strconv.QuoteToGraphic(content)
}

func showNotes(out io.Writer, notes []nostr.Event) {
	if len(notes) == 0 {
		fmt.Fprintln(out, "No verified notes.")
	}
	for _, note := range notes {
		fmt.Fprintf(out, "Note %s %s\n", note.ID.Hex(), preview(note.Content))
	}
}

func showDemo(out io.Writer) error {
	var events []nostr.Event
	if err := json.Unmarshal(demoEvents, &events); err != nil {
		return err
	}
	fmt.Fprintln(out, "Offline demo / signed synthetic events")
	var notes, reports, votes []nostr.Event
	for _, event := range events {
		if !event.CheckID() || !event.VerifySignature() {
			return errors.New("demo event failed verification")
		}
		switch event.Kind {
		case 1:
			notes = append(notes, event)
		case roadReport:
			reports = append(reports, event)
		case roadVote:
			votes = append(votes, event)
		}
	}
	showNotes(out, notes)
	showRoad(out, reports, votes, 1796400900)
	return nil
}
