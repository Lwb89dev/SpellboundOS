//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestUIGallery renders the named screenshot set with the real renderer. It
// only runs when SPELLBOUND_UI_GALLERY names an output directory:
//
//	SPELLBOUND_UI_GALLERY=docs/ui/gallery go test -run TestUIGallery .
//
// Each screen is rendered at 456 px (45 mm watch) and 408 px (41 mm), in the
// default orange; SPELLBOUND_UI_GALLERY_ACCENTS=1 also renders a few screens in
// other accent colours.
func TestUIGallery(t *testing.T) {
	outDir := os.Getenv("SPELLBOUND_UI_GALLERY")
	if outDir == "" {
		t.Skip("set SPELLBOUND_UI_GALLERY=<dir> to render the screenshot gallery")
	}
	outDir, _ = filepath.Abs(outDir)
	for _, size := range uiTestSizes {
		fx := newUIFixture(t, size)
		seedGallery(t, fx)
		if lang := os.Getenv("SPELLBOUND_UI_GALLERY_LANG"); lang != "" { // e.g. it: the gallery in another language
			fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.Language = lang; return nil })
		}
		shot := func(name string) {
			t.Helper()
			if err := fx.ui.Render(); err != nil {
				t.Fatal(err)
			}
			fx.rt.display.mu.Lock()
			err := writePNG(filepath.Join(outDir, fmt.Sprint(size), name+".png"), fx.rt.display.canvas)
			fx.rt.display.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, s := range gallerySteps {
			fx.resetForShot()
			s.setup(fx)
			shot(s.name)
		}
		if os.Getenv("SPELLBOUND_UI_GALLERY_ACCENTS") != "" {
			for _, hex := range []string{"#34D399", "#3B82F6", "#E11D48", "#A78BFA"} {
				hex := hex
				fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.AccentColor = hex; return nil })
				for _, name := range []string{"quick-settings", "accent-picker", "launcher"} {
					for _, s := range gallerySteps {
						if s.name == name {
							fx.resetForShot()
							s.setup(fx)
							shot(fmt.Sprintf("accent-%s-%s", hex[1:], name))
						}
					}
				}
			}
			fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.AccentColor = defaultAccentHex; return nil })
		}
	}
}

// resetForShot returns the UI and its configuration to a clean state so one
// screenshot never leaks into the next.
func (f *uiFix) resetForShot() {
	f.rt.store.UpdateConfig(func(c *OSConfig) error {
		c.DoNotDisturb, c.BatterySaver, c.HapticsMuted = false, false, false
		return nil
	})
	f.ui.mu.Lock()
	f.ui.modal, f.ui.touchLocked = nil, false
	f.ui.overlay.active, f.ui.fxAnim = false, nil
	f.ui.onboard.active, f.ui.intro, f.ui.manual = false, introState{}, false
	f.ui.anim.clear()
	f.ui.mu.Unlock()
	f.rt.pairing.Cancel()
	hrLiveEnd()
	heartNow = time.Now
	voice.mu.Lock()
	voice.view, voice.session = dictationView{}, 0
	voice.mu.Unlock()
	phoneCalls.mu.Lock()
	phoneCalls.v = callView{Level: 10}
	phoneCalls.mu.Unlock()
	f.open("home")
}

// introShot freezes the intro in the state set() gives it.
func introShot(fx *uiFix, set func(in *introState)) {
	fx.ui.mu.Lock()
	fx.ui.manual = true
	fx.ui.anim.clear()
	set(&fx.ui.intro)
	fx.ui.dirty = true
	fx.ui.mu.Unlock()
}

// onboardShot opens the first-start guide on one page.
func onboardShot(fx *uiFix, page int) {
	fx.ui.with(func() { fx.ui.startOnboardingLocked(); fx.ui.onboardGoLocked(page) })
}

// popupShot shows a phone notification pop-up (or a ringing call).
func popupShot(fx *uiFix, a CachedAlert) {
	_ = fx.rt.store.AppendAlert(a)
	fx.ui.ShowNotificationOverlay(a)
}

var galleryEmoji = CachedAlert{Timestamp: time.Date(2026, 12, 14, 9, 59, 0, 0, time.UTC), Category: "generic",
	Source: "companion:WhatsApp", SourceClient: "WhatsApp", Author: "Giulia 🌸", PhoneID: 32,
	Summary: "Auguri!! 🎉🎂🥳 Ci vediamo alle 8️⃣ in pizzeria 🍕❤️ 👍🏽 👨‍👩‍👧‍👦 🇮🇹 🏳️‍🌈 🤷🏻‍♀️ 😂😂😂 a dopo ☀️ ©",
	Actions: []string{"Rispondi"}, ReplyMask: 1}

var galleryWhatsApp = CachedAlert{Timestamp: time.Date(2026, 12, 14, 9, 58, 0, 0, time.UTC), Category: "generic",
	Source: "companion:WhatsApp", SourceClient: "WhatsApp", Author: "Anna Bianchi", PhoneID: 31,
	Summary: "Ciao! Stasera alle otto da Marco, porti tu il vino? Lui fa la pizza nel forno a legna e ci sono anche Luca e Giulia. " +
		"Se fai tardi scrivimi, ti teniamo da parte una margherita.",
	Actions: []string{"Rispondi", "Segna come letto"}, ReplyMask: 1}

// liveShot makes a heart-rate window run, with an estimate once it has one.
func liveShot(found bool, bpm float64) {
	hrLiveBegin()
	if found {
		hrLiveFound()
		hrLiveEstimate(bpm)
	}
	stopHeart()
}

// stopHeart freezes the beating heart, so two renders are the same image.
func stopHeart() {
	still := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	heartNow = func() time.Time { return still }
	screenHeart.advance(still, 60)
}

type gallerySetup struct {
	name  string
	setup func(fx *uiFix)
}

var gallerySteps = []gallerySetup{
	{"watch-face", func(fx *uiFix) {}},
	{"tile-activity", func(fx *uiFix) { fx.open("tile1") }},
	{"tile-heart", func(fx *uiFix) { fx.open("tile2") }},
	{"tile-media", func(fx *uiFix) { fx.open("tile3") }},
	{"tile-workout", func(fx *uiFix) { fx.open("tile4") }},
	{"tile-battery", func(fx *uiFix) { fx.open("tile6") }},
	{"quick-settings", func(fx *uiFix) { fx.open("quick") }},
	{"boot-breath", func(fx *uiFix) {
		introShot(fx, func(in *introState) {
			in.waiting, in.shownAt = true, fx.now-breathPeriod/2-time.Second
		})
	}},
	{"boot-open-35", func(fx *uiFix) {
		introShot(fx, func(in *introState) { in.irisOn, in.switched, in.irisP = true, true, 0.35 })
	}},
	{"boot-open-70", func(fx *uiFix) {
		introShot(fx, func(in *introState) { in.irisOn, in.switched, in.irisP = true, true, 0.7 })
	}},
	{"burrow-close", func(fx *uiFix) {
		onboardShot(fx, onboardDone)
		introShot(fx, func(in *introState) { in.irisOn, in.burrow, in.irisP = true, true, 0.2 })
	}},
	{"burrow-dark", func(fx *uiFix) {
		onboardShot(fx, onboardDone)
		introShot(fx, func(in *introState) { in.irisOn, in.burrow, in.irisP = true, true, 0.4 })
	}},
	{"burrow-open", func(fx *uiFix) {
		introShot(fx, func(in *introState) { in.irisOn, in.burrow, in.switched, in.irisP = true, true, true, 0.7 })
	}},
	{"onboard-turn", func(fx *uiFix) {
		onboardShot(fx, onboardApp)
		fx.ui.mu.Lock()
		fx.ui.manual = true
		fx.ui.anim.clear()
		fx.ui.intro.pageOn, fx.ui.intro.pageFrom, fx.ui.intro.pageTo, fx.ui.intro.pageP = true, onboardWelcome, onboardApp, 0.45
		fx.ui.intro.pageX, fx.ui.intro.pageY = float64(fx.size)/2, float64(fx.size)*0.75
		fx.ui.dirty = true
		fx.ui.mu.Unlock()
	}},
	{"onboard-welcome", func(fx *uiFix) { onboardShot(fx, onboardWelcome) }},
	{"onboard-app", func(fx *uiFix) { onboardShot(fx, onboardApp) }},
	{"onboard-pair", func(fx *uiFix) { onboardShot(fx, onboardPair) }},
	{"onboard-done", func(fx *uiFix) { onboardShot(fx, onboardDone) }},
	{"quick-settings-more", func(fx *uiFix) {
		fx.open("quick")
		fx.scrollToItem("qs-power")
	}},
	{"quick-settings-toggled", func(fx *uiFix) {
		fx.open("quick")
		fx.tapItem("qs-dnd")
		fx.tapItem("qs-haptics")
		fx.tapItem("qs-haptics")
	}},
	{"notification-center", func(fx *uiFix) { fx.open("alerts") }},
	{"notification-detail", func(fx *uiFix) {
		fx.open("alerts")
		alerts := fx.rt.store.Alerts()
		fx.tapItem(fmt.Sprintf("notif-%d", alerts[len(alerts)-1].Timestamp.UnixNano()))
	}},
	{"launcher", func(fx *uiFix) { fx.open("launcher") }},
	{"settings", func(fx *uiFix) { fx.open("settings") }},
	{"settings-display", func(fx *uiFix) { fx.open("settings/display") }},
	{"appearance", func(fx *uiFix) { fx.open("settings/appearance") }},
	{"accent-picker", func(fx *uiFix) { fx.open("settings/accent") }},
	{"notifications-settings", func(fx *uiFix) { fx.open("settings/notifications") }},
	{"pay-ready", func(fx *uiFix) { payGallery(fx, payReady) }},
	{"pay-read", func(fx *uiFix) { payGallery(fx, payRead) }},
	{"pay-timeout", func(fx *uiFix) { payGallery(fx, payTimeout) }},
	{"settings-nfc", func(fx *uiFix) { fx.open("settings/nfc") }},
	{"battery-settings", func(fx *uiFix) { fx.open("settings/battery") }},
	{"workout-menu", func(fx *uiFix) { fx.open("workout") }},
	{"workout-menu-more", func(fx *uiFix) {
		fx.open("workout")
		fx.scrollToItem("wk-yoga")
	}},
	{"workout-active", func(fx *uiFix) {
		fx.open("workout")
		fx.tapItem("wk-running")
	}},
	{"media", func(fx *uiFix) { fx.open("media") }},
	{"roadstr-navigation", func(fx *uiFix) {
		fx.ui.SetNav(NavBanner{Active: true, Maneuver: "right", DistanceM: 150, ETAMin: 6, Street: "Via Roma", NextStreet: "Corso Italia"})
	}},
	{"roadstr-map", func(fx *uiFix) {
		fx.open("road")
		b := &osWatchBridge{rt: fx.rt}
		_ = fx.ui.setNavScene(navTestScene(1, 320))
		pos, _ := decodeNavPosition(navPosBytes(1, 0, 0, 0, 1240, 14, 100))
		_ = b.navMapPosition(pos)
	}},
	{"roadstr-map-turned", func(fx *uiFix) {
		fx.open("road")
		fx.ui.SetNav(NavBanner{Active: true, Maneuver: "roundabout", RoundaboutExit: 2, DistanceM: 60, Street: "Viale della Libertà e della Repubblica"})
		b := &osWatchBridge{rt: fx.rt}
		_ = fx.ui.setNavScene(navTestScene(2, 1000))
		pos, _ := decodeNavPosition(navPosBytes(2, 180, 300, 80, 23600, 31, 1240))
		_ = b.navMapPosition(pos)
	}},
	{"roadstr-reports", func(fx *uiFix) {
		fx.ui.mu.Lock()
		fx.ui.navMap = navMapState{}
		fx.ui.mu.Unlock()
		fx.ui.SetNav(NavBanner{})
		fx.open("road")
	}},
	{"clock-app", func(fx *uiFix) { fx.open("clock") }},
	{"health", func(fx *uiFix) { fx.open("health") }},
	{"watch-faces", func(fx *uiFix) { fx.open("faces") }},
	{"power-menu", func(fx *uiFix) { fx.open("power") }},
	{"confirm-dialog", func(fx *uiFix) {
		fx.open("power")
		fx.tapItem("power-off")
	}},
	{"flashlight", func(fx *uiFix) { fx.open("flashlight") }},
	{"pair-start", func(fx *uiFix) { fx.open("settings/pair") }},
	{"pair-waiting", func(fx *uiFix) {
		fx.open("settings/pair")
		fx.tapItem("pair-start")
	}},
	{"pair-compare", func(fx *uiFix) {
		fx.open("settings/pair")
		fx.tapItem("pair-start")
		fx.rt.pairing.mu.Lock()
		fx.rt.pairing.phase, fx.rt.pairing.code = pairComparing, "482917"
		fx.rt.pairing.sess = &pairSession{}
		fx.rt.pairing.mu.Unlock()
		fx.ui.with(func() {})
	}},
	{"pair-done", func(fx *uiFix) {
		fx.open("settings/pair")
		fx.rt.pairing.mu.Lock()
		fx.rt.pairing.phase = pairSucceeded
		fx.rt.pairing.mu.Unlock()
		fx.ui.with(func() {})
	}},
	{"pair-failed", func(fx *uiFix) {
		fx.open("settings/pair")
		fx.rt.pairing.mu.Lock()
		fx.rt.pairing.phase, fx.rt.pairing.reason = pairFailed, "rejected"
		fx.rt.pairing.mu.Unlock()
		fx.ui.with(func() {})
	}},
	{"touch-lock", func(fx *uiFix) {
		fx.open("quick")
		fx.tapItem("qs-touchlock")
	}},
	{"zap-popup", func(fx *uiFix) {
		fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.FxDisabled = true; return nil })
		fx.ui.ShowNotificationOverlay(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000, Source: "nostr"})
		fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.FxDisabled = false; return nil })
	}},
	// Last: these switch the heart sensor on and give it a reading, which the
	// shots before them must not see.
	{"tile-heart-ready", func(fx *uiFix) { heartShot(fx, hrNowIdle, hrNowNone); fx.open("tile2") }},
	{"tile-heart-measuring", func(fx *uiFix) { heartShot(fx, hrNowMeasuring, hrNowNone); fx.open("tile2") }},
	{"tile-heart-no-wrist", func(fx *uiFix) { heartShot(fx, hrNowDone, hrNowNoWrist); fx.open("tile2") }},
	{"health-measure", func(fx *uiFix) { heartShot(fx, hrNowIdle, hrNowNone); fx.open("health") }},
	{"tile-heart-beating", func(fx *uiFix) { heartShot(fx, hrNowIdle, hrNowNone); liveShot(true, 64); fx.open("tile2") }},
	{"tile-heart-searching", func(fx *uiFix) { heartShot(fx, hrNowIdle, hrNowNone); liveShot(false, 0); fx.open("tile2") }},
	{"health-searching", func(fx *uiFix) { heartShot(fx, hrNowIdle, hrNowNone); liveShot(false, 0); fx.open("health") }},
	{"health-beating", func(fx *uiFix) { heartShot(fx, hrNowIdle, hrNowNone); liveShot(true, 64); fx.open("health") }},
	{"notification-emoji", func(fx *uiFix) { popupShot(fx, galleryEmoji) }},
	{"notification-emoji-list", func(fx *uiFix) { _ = fx.rt.store.AppendAlert(galleryEmoji); fx.open("notifications") }},
	{"settings-sound", func(fx *uiFix) { fx.open("settings/sound") }},
	{"notification-popup", func(fx *uiFix) { popupShot(fx, galleryWhatsApp) }},
	{"notification-popup-short", func(fx *uiFix) {
		a := galleryWhatsApp
		a.Timestamp, a.Source, a.SourceClient, a.Author, a.Summary, a.PhoneID = a.Timestamp.Add(time.Second), "companion:Gmail", "Gmail", "Ufficio", "Riunione spostata alle 15", 32
		popupShot(fx, a)
	}},
	{"incoming-call", func(fx *uiFix) {
		popupShot(fx, CachedAlert{Timestamp: time.Date(2026, 12, 14, 9, 59, 0, 0, time.UTC), Category: "call", Source: "companion:Telefono",
			SourceClient: "Telefono", Author: "Mamma", Summary: "Chiamata in arrivo", PhoneID: 33, Actions: []string{"Rifiuta", "Rispondi"}})
	}},
	{"notification-actions", func(fx *uiFix) {
		_ = fx.rt.store.AppendAlert(galleryWhatsApp)
		fx.open("alerts")
		fx.tapItem(fmt.Sprintf("notif-%d", galleryWhatsApp.Timestamp.UnixNano()))
		fx.scrollToItem("notif-act-1")
	}},
	{"notification-three-actions", func(fx *uiFix) {
		a := galleryWhatsApp
		a.Timestamp, a.Actions = a.Timestamp.Add(2*time.Second), []string{"Rispondi", "Segna come letto", "Silenzia"}
		_ = fx.rt.store.AppendAlert(a)
		fx.open("alerts")
		fx.tapItem(fmt.Sprintf("notif-%d", a.Timestamp.UnixNano()))
	}},
	{"notification-four-actions", func(fx *uiFix) {
		a := galleryWhatsApp
		a.Timestamp, a.Actions, a.ReplyMask = a.Timestamp.Add(3*time.Second), []string{"Archivia", "Elimina", "Apri", "Qwerty"}, 0
		_ = fx.rt.store.AppendAlert(a)
		fx.open("alerts")
		fx.tapItem(fmt.Sprintf("notif-%d", a.Timestamp.UnixNano()))
	}},
	{"quick-replies", func(fx *uiFix) {
		_ = fx.rt.store.AppendAlert(galleryWhatsApp)
		fx.open("alerts")
		fx.ui.mu.Lock()
		fx.ui.navS.sheetRoute = fmt.Sprintf(routeReplyFmt, galleryWhatsApp.Timestamp.UnixNano(), 0)
		fx.ui.mu.Unlock()
	}},
	{"dictation", func(fx *uiFix) {
		_ = fx.rt.store.AppendAlert(galleryWhatsApp)
		fx.open("alerts")
		voice.mu.Lock()
		voice.view = dictationView{Phase: dictListening, Partial: "Arrivo tra cinque minuti, sono", Level: 0.6, NotifID: 31}
		voice.mu.Unlock()
		fx.ui.mu.Lock()
		fx.ui.navS.sheetRoute = fmt.Sprintf(routeDictateFmt, galleryWhatsApp.Timestamp.UnixNano(), 0)
		fx.ui.mu.Unlock()
	}},
	{"dictation-done", func(fx *uiFix) {
		_ = fx.rt.store.AppendAlert(galleryWhatsApp)
		fx.open("alerts")
		voice.mu.Lock()
		voice.view = dictationView{Phase: dictDone, Partial: "Arrivo tra cinque minuti, sono in metro", Final: "Arrivo tra cinque minuti, sono in metro", NotifID: 31}
		voice.mu.Unlock()
		fx.ui.mu.Lock()
		fx.ui.navS.sheetRoute = fmt.Sprintf(routeDictateFmt, galleryWhatsApp.Timestamp.UnixNano(), 0)
		fx.ui.mu.Unlock()
	}},
	{"call-ongoing", func(fx *uiFix) {
		phoneCalls.mu.Lock()
		phoneCalls.v = callView{HFP: true, State: hfpActive, Number: "+39 02 1234567", Name: "Mamma",
			Since: time.Now().Add(-83 * time.Second), Audio: true, Level: 10}
		phoneCalls.mu.Unlock()
		fx.ui.mu.Lock()
		fx.ui.overlay = uiOverlay{active: true, kind: "oncall"}
		fx.ui.dirty = true
		fx.ui.mu.Unlock()
	}},
	{"settings-calls", func(fx *uiFix) {
		_, _ = fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.PhoneCalls = true; return nil })
		fx.open("settings/notifications")
		fx.scrollToItem("set-calls-phone")
	}},
	{"settings-heart-alerts", func(fx *uiFix) {
		_ = fx.rt.sensors.SetFeature(sensorFeatureHR, true)
		fx.open("settings/location")
		fx.scrollToItem("set-hr-low")
	}},
}

func seedGallery(t *testing.T, fx *uiFix) {
	t.Helper()
	rt := fx.rt
	_ = rt.store.AppendAlert(CachedAlert{Category: "like", Author: "Mialuna", Source: "nostr", SourceClient: "Mialuna", Summary: "liked your note", Timestamp: time.Date(2026, 12, 11, 9, 50, 0, 0, time.UTC)})
	_ = rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000, Source: "nostr", SourceClient: "Outkast", Summary: "Perché è così?", VerificationStatus: "verified", Timestamp: time.Date(2026, 12, 11, 9, 58, 0, 0, time.UTC)})
	_ = rt.store.AppendAlert(CachedAlert{Category: "comment", Author: "Mialuna", Source: "nostr", SourceClient: "Mialuna", Summary: "Nice route today, thanks for sharing", Timestamp: time.Date(2026, 12, 11, 10, 4, 0, 0, time.UTC)})
	rt.media = newMediaManager(rt, t.TempDir(), 1<<20)
	rt.media.UpdateRemoteState(RemoteMediaState{State: MediaStatePlaying, Capabilities: MediaCapPlay | MediaCapPause | MediaCapNext | MediaCapPrev, App: "Music", Title: "Digital Bath", Artist: "Deftones", DurationSec: 255, PositionSec: 96})
	rt.workouts = newWorkoutManager(rt)
	rt.alarms = newAlarmManager(rt)
	_, _ = rt.alarms.AddAlarm("07:30", "Run")
	fx.ui.SetRoadReports([]RoadSummary{{ReportID: "r1", Category: "police", Geohash: "u09tv", Score: 3, Remaining: "18m", Detail: "ring road"}})
	fx.ui.mu.Lock()
	fx.ui.data = fx.ui.collect(nil, true)
	fx.ui.mu.Unlock()
}

// heartShot gives the heart tile a reading, switches the sensor on and puts the
// "measure now" state where the shot wants it.
func heartShot(fx *uiFix, phase hrNowPhase, outcome hrNowOutcome) {
	fx.rt.sensors.ingestPeriodicHeartRate(72, hrValidFor)
	_ = fx.rt.sensors.SetFeature(sensorFeatureHR, true)
	hrNow.Lock()
	hrNow.phase, hrNow.outcome = phase, outcome
	hrNow.began, hrNow.length = bootTime().Add(-11*time.Second), hrWindowNow
	hrNow.Unlock()
	stopHeart()
	fx.ui.mu.Lock()
	fx.ui.toastText = "" // the touch-lock shot before this one leaves its toast
	if phase == hrNowDone {
		fx.ui.toastLocked(hrNowText("en", hrNowView{Outcome: outcome}), outcome != hrNowOK)
	}
	fx.ui.data = fx.ui.collect(nil, true)
	fx.ui.mu.Unlock()
}

func payGallery(fx *uiFix, phase payPhase) {
	fx.rt.pay = newPayManager(fx.dir, nil)
	card := testBoltCard()
	if err := fx.rt.pay.setCard(&card); err != nil {
		fx.t.Fatal(err)
	}
	fx.open("pay") // the setting is off: nothing starts by itself
	fx.rt.pay.setPhase(phase, fx.ui.now().Add(42*time.Second))
}
