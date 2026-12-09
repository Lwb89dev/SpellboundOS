//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func countLitPixels(c *Canvas, x0, y0, x1, y1 int) (lit int, totalLuma uint64) {
	for y := max(0, y0); y < min(c.Height, y1); y++ {
		for x := max(0, x0); x < min(c.Width, x1); x++ {
			p := c.PixelAt(x, y)
			luma := uint64(p.R) + uint64(p.G) + uint64(p.B)
			if luma > 24 {
				lit++
				totalLuma += luma
			}
		}
	}
	return lit, totalLuma
}

func TestNativeSpellboundFxAllKindsDeterminismAndCircularClip(t *testing.T) {
	for _, size := range []int{408, 456} {
		for _, tc := range []struct {
			kind   FxKind
			client string
			sats   uint64
			t      float64
		}{
			{FxZap, "Outkast", 21000, 1.30},
			{FxZap, "Mialuna", 1000000, 0.45},
			{FxLike, "Mialuna", 0, 0.90},
			{FxComment, "Amethyst", 0, 0.80},
			{FxMention, "Primal", 0, 0.50},
		} {
			opts := FxOptions{
				Kind:               tc.kind,
				Client:             tc.client,
				Author:             "satoshi",
				Summary:            "great post",
				AmountSats:         tc.sats,
				VerificationStatus: VerifyVerifiedProtocol,
				Seed:               42,
				Width:              size,
				Height:             size,
			}
			fx1 := NewFxEffect(opts)
			fx2 := NewFxEffect(opts)
			c1 := newCanvas(size, size)
			c2 := newCanvas(size, size)
			surf := fx1.RenderAt(c1, nil, tc.t)
			fx2.RenderAt(c2, surf, tc.t)

			if !bytes.Equal(c1.Pixels, c2.Pixels) {
				t.Fatalf("non-deterministic render for %s/%s at %dx%d", tc.kind, tc.client, size, size)
			}
			// Circular OLED corners must be pure black (#000000).
			for _, pt := range [][2]int{{0, 0}, {size - 1, 0}, {0, size - 1}, {size - 1, size - 1}} {
				if p := c1.PixelAt(pt[0], pt[1]); p != colorBlack {
					t.Fatalf("corner (%d,%d) not clipped black for %s: %+v", pt[0], pt[1], tc.kind, p)
				}
			}
			lit, _ := countLitPixels(c1, 0, 0, size, size)
			if lit < 150 {
				t.Fatalf("expected visible procedural geometry for %s (%s %dx%d), only %d lit pixels",
					tc.kind, tc.client, size, size, lit)
			}
		}
	}
}

func TestNativeSpellboundFxZapProgressionAndAccessibilityModes(t *testing.T) {
	if FormatZapAmount(21000) != "21,000" || FormatZapAmount(12_500_000) != "12.5M" {
		t.Fatalf("unexpected FormatZapAmount results: %q / %q", FormatZapAmount(21000), FormatZapAmount(12_500_000))
	}
	if ZapTier(21) != 0 || ZapTier(500) != 1 || ZapTier(5000) != 2 || ZapTier(21000) != 3 || ZapTier(250000) != 4 {
		t.Fatalf("unexpected ZapTier mapping")
	}

	const size = 456
	baseOpts := FxOptions{
		Kind:               FxZap,
		Client:             "Outkast",
		Author:             "npub1satoshi",
		AmountSats:         21000,
		VerificationStatus: VerifyVerifiedProtocol,
		Seed:               7,
		Width:              size,
		Height:             size,
	}
	zap := NewFxEffect(baseOpts)
	c := newCanvas(size, size)

	// Before ignition (t=0.05), lower digit band should be essentially dark.
	surf := zap.RenderAt(c, nil, 0.05)
	earlyDigitLit, _ := countLitPixels(c, 40, size*66/100, size-40, size*78/100)
	// After ignition (t=1.60), electricity-formed sats digits must be brightly lit!
	surf = zap.RenderAt(c, surf, 1.60)
	lateDigitLit, _ := countLitPixels(c, 40, size*66/100, size-40, size*78/100)
	if lateDigitLit <= earlyDigitLit+400 {
		t.Fatalf("expected progressive digit ignition (early=%d late=%d)", earlyDigitLit, lateDigitLit)
	}

	// NoFlash mode must produce lower peak screen luminance at return stroke than default flash.
	cFlash := newCanvas(size, size)
	cNoFlash := newCanvas(size, size)
	zap.RenderAt(cFlash, surf, zap.strikeT)
	noFlashOpts := baseOpts
	noFlashOpts.NoFlash = true
	NewFxEffect(noFlashOpts).RenderAt(cNoFlash, nil, zap.strikeT)
	_, lumaFlash := countLitPixels(cFlash, 0, 0, size, size)
	_, lumaNoFlash := countLitPixels(cNoFlash, 0, 0, size, size)
	if lumaNoFlash >= lumaFlash {
		t.Fatalf("expected NoFlash luminance (%d) < default flash (%d)", lumaNoFlash, lumaFlash)
	}

	// ReducedMotion renders a calm visible amount immediately without dynamic bolt/shake.
	rmOpts := baseOpts
	rmOpts.ReducedMotion = true
	cRM := newCanvas(size, size)
	NewFxEffect(rmOpts).RenderAt(cRM, nil, 0.30)
	if lit, _ := countLitPixels(cRM, 0, 0, size, size); lit < 200 {
		t.Fatalf("expected visible reduced-motion card, got %d lit pixels", lit)
	}

	// HideZapAmount hides the numeric sats text; DisableSatsScaling pins tier to 1.
	privOpts := baseOpts
	privOpts.AmountSats = 1_000_000
	privOpts.HideZapAmount = true
	privOpts.DisableSatsScaling = true
	privFx := NewFxEffect(privOpts)
	if privFx.text != "ZAP" || privFx.tier != 1 {
		t.Fatalf("privacy/scaling options not honored: text=%q tier=%d", privFx.text, privFx.tier)
	}
}

func TestWatchCrossClientZapDeduplicationAndUIShellFxLifecycle(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()

	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	rt.ui.now = func() time.Time { return now }
	bridge := newOSWatchBridge(rt, false)

	sendZap := func(seq uint16, id uint32, ts uint32, client, author, body string, sats uint32) {
		var p []byte
		p = binary.LittleEndian.AppendUint32(p, id)
		p = binary.LittleEndian.AppendUint32(p, ts)
		p = appendLenStr(p, client)
		p = appendLenStr(p, author)
		p = appendLenStr(p, body)
		p = append(p, 0) // 0 actions
		p = append(p, 3) // NOTIFY_CAT_ZAP
		p = binary.LittleEndian.AppendUint32(p, sats)
		rep := dispatchControl(bridge, controlFrame{kind: msgNotifyPost, seq: seq, payload: p})
		if rep.kind != msgAck {
			t.Fatalf("expected ACK for %s zap, got 0x%02x", client, rep.kind)
		}
	}

	// Same 21,000 sat zap from satoshi arrives via Outkast, Amethyst, and Primal within 5 seconds.
	ts := uint32(now.Unix())
	sendZap(1, 101, ts, "Outkast", "satoshi", "zapped your note for 21,000 sats", 21000)
	framesAfterFirst := rt.display.Info().FramesDrawn
	sendZap(2, 102, ts+2, "Amethyst", "Satoshi", "zapped your note for 21000 sats", 21000)
	sendZap(3, 103, ts+4, "Primal", "@satoshi", "zapped you 21,000 sats", 21000)

	// Must produce ONE cached alert (marked parsed_notification) and ONE animation!
	alerts := rt.store.Alerts()
	if len(alerts) != 1 {
		t.Fatalf("expected 1 deduplicated alert across 3 clients, got %d: %+v", len(alerts), alerts)
	}
	if alerts[0].AmountMsat != 21_000_000 || alerts[0].VerificationStatus != VerifyParsedNotification {
		t.Fatalf("unexpected alert metadata: %+v", alerts[0])
	}
	if rt.display.Info().FramesDrawn != framesAfterFirst {
		t.Fatalf("duplicate client zaps should not trigger additional animations (before=%d after=%d)",
			framesAfterFirst, rt.display.Info().FramesDrawn)
	}
	if snap := rt.ui.Snapshot(); !snap.FxActive || snap.FxKind != "zap" || !snap.OverlayActive {
		t.Fatalf("expected active native SpellboundFx zap on UI shell, got %+v", snap)
	}

	// After fx duration elapses, UI transitions cleanly from Fx into compact notification overlay.
	now = now.Add(3 * time.Second)
	if err := rt.ui.Render(); err != nil {
		t.Fatal(err)
	}
	if snap := rt.ui.Snapshot(); snap.FxActive || !snap.OverlayActive {
		t.Fatalf("expected transition from fx to compact overlay, got %+v", snap)
	}

	// Disabling Fx in OSConfig bypasses procedural animation and shows static overlay directly.
	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"config", "set", "fx_disabled", "true"}, rt); err != nil {
		t.Fatal(err)
	}
	sendZap(4, 104, ts+6, "Mialuna", "luna", "sent you 500 sats", 500)
	if snap := rt.ui.Snapshot(); snap.FxActive || !snap.OverlayActive {
		t.Fatalf("fx_disabled=true should skip procedural fx, got %+v", snap)
	}

	// CLI fx status and fx play <kind> <client> <sats> <ppm>
	out.Reset()
	if err := runWithRuntime(&out, []string{"fx", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "enabled=false") {
		t.Fatalf("unexpected fx status: %q", out.String())
	}
	ppm := filepath.Join(t.TempDir(), "zap.ppm")
	out.Reset()
	if err := runWithRuntime(&out, []string{"fx", "play", "zap", "Outkast", "21000", ppm}, rt); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(ppm)
	if err != nil || !bytes.HasPrefix(raw, []byte("P6\n")) {
		t.Fatalf("expected rendered PPM from fx play, err=%v len=%d", err, len(raw))
	}
}
