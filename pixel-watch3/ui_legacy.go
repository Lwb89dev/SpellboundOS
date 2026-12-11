//go:build linux

package main

import (
	"fmt"
	"strings"
	"time"
)

// Legacy 5x7-bitmap screens. They are no longer reachable from the shell; the
// UI baseline tests (ui_baseline_test.go) still draw them to regenerate the
// "before" screenshots. Remove together with those tests.

func renderOverlay(c *Canvas, cx, cy, outerR int, ov uiOverlay) {
	accent := colorOrange
	switch ov.kind {
	case "like":
		accent = colorRose
	case "comment":
		accent = colorWhite
	case "call":
		accent = colorGreen
	}
	c.DrawArc(cx, cy, outerR, 14, 1.0, accent)
	c.DrawArc(cx, cy, outerR-20, 4, 1.0, colorSurface)
	c.DrawTextCentered(cy-88, strings.ToUpper(ov.kind), 2, accent)
	c.DrawTextCentered(cy-26, truncateASCII(ov.title, 14), 3, colorWhite)
	if ov.subtitle != "" {
		c.DrawTextCentered(cy+34, truncateASCII(ov.subtitle, 18), 2, colorMuted)
	}
	c.DrawTextCentered(cy+92, "TAP TO DISMISS", 1, colorMuted)
}

func renderHomeScreen(c *Canvas, cx, cy, outerR int, now time.Time, power PowerSnapshot, sensors SensorSnapshot, alerts []CachedAlert, nav NavBanner, queued int) {
	c.DrawArc(cx, cy, outerR, 10, 1.0, colorSurface)
	batFrac := 1.0
	batCol := colorOrange
	batText := "BAT --"
	if power.Battery.Present && power.Battery.Capacity >= 0 {
		batFrac = float64(power.Battery.Capacity) / 100.0
		batText = fmt.Sprintf("BAT %d%%", power.Battery.Capacity)
		if power.Battery.Charging {
			batCol = colorGreen
		} else if power.Battery.Critical() {
			batCol = colorRed
		}
	}
	c.DrawArc(cx, cy, outerR, 10, batFrac, batCol)

	c.DrawTextCentered(cy-116, "SPELLBOUND OS", 2, colorOrange)
	c.DrawTextCentered(cy-82, strings.ToUpper(now.Format("MON 02 JAN")), 2, colorMuted)
	c.DrawTextCentered(cy-40, now.Format("15:04"), 6, colorWhite)
	c.DrawTextCentered(cy+30, batText, 2, colorMuted)

	if nav.Active {
		c.DrawTextCentered(cy+66, fmt.Sprintf("NAV %s %dM", strings.ToUpper(nav.Maneuver), nav.DistanceM), 2, colorGreen)
	} else if queued > 0 {
		c.DrawTextCentered(cy+66, fmt.Sprintf("%d OUTBOX QUEUED", queued), 2, colorOrange)
	} else if len(alerts) > 0 {
		latest := alerts[len(alerts)-1]
		c.DrawTextCentered(cy+66, fmt.Sprintf("%d ALERTS: %s", len(alerts), truncateASCII(latest.BadgeText(), 12)), 2, colorRose)
	} else {
		c.DrawTextCentered(cy+66, "NOSTR READY", 2, colorMuted)
	}
	c.DrawTextCentered(cy+100, watchFitnessLabel(sensors), 2, colorWhite)
}

func renderAlertsScreen(c *Canvas, cx, cy, outerR int, alerts []CachedAlert, scroll int) {
	c.DrawArc(cx, cy, outerR, 6, 1.0, colorRose)
	c.DrawTextCentered(cy-120, "NOSTR ALERTS", 2, colorRose)
	if len(alerts) == 0 {
		c.DrawTextCentered(cy-12, "NO VERIFIED ALERTS", 2, colorMuted)
		return
	}
	// Newest first
	idx := len(alerts) - 1 - clampInt(scroll, 0, len(alerts)-1)
	item := alerts[idx]
	accent := colorWhite
	switch item.Category {
	case "zap":
		accent = colorOrange
	case "like":
		accent = colorRose
	}
	c.DrawTextCentered(cy-68, fmt.Sprintf("%d / %d", scroll+1, len(alerts)), 2, colorMuted)
	c.DrawTextCentered(cy-26, truncateASCII(item.BadgeText(), 15), 3, accent)
	c.DrawTextCentered(cy+28, truncateASCII(nonEmpty(item.Author, item.Source), 18), 2, colorWhite)
	if item.Summary != "" {
		c.DrawTextCentered(cy+64, truncateASCII(item.Summary, 20), 2, colorMuted)
	}
}

func renderRoadScreen(c *Canvas, cx, cy, outerR int, nav NavBanner, reports []RoadSummary, scroll int) {
	c.DrawArc(cx, cy, outerR, 6, 1.0, colorGreen)
	c.DrawTextCentered(cy-120, "ROADSTR", 2, colorGreen)
	if nav.Active {
		c.DrawTextCentered(cy-68, strings.ToUpper(nonEmpty(nav.Maneuver, "STRAIGHT")), 3, colorWhite)
		c.DrawTextCentered(cy-18, fmt.Sprintf("%dM  ETA %dM", nav.DistanceM, nav.ETAMin), 2, colorOrange)
		if nav.Street != "" {
			c.DrawTextCentered(cy+24, truncateASCII(nav.Street, 18), 2, colorWhite)
		}
		if nav.NextStreet != "" {
			c.DrawTextCentered(cy+58, "NEXT "+truncateASCII(nav.NextStreet, 14), 2, colorMuted)
		}
		return
	}
	if len(reports) == 0 {
		c.DrawTextCentered(cy-12, "NO ROAD REPORTS", 2, colorMuted)
		return
	}
	idx := clampInt(scroll, 0, len(reports)-1)
	r := reports[idx]
	c.DrawTextCentered(cy-64, fmt.Sprintf("%d / %d  %s", idx+1, len(reports), strings.ToUpper(r.Geohash)), 2, colorMuted)
	c.DrawTextCentered(cy-20, truncateASCII(strings.ToUpper(r.Category), 15), 3, colorOrange)
	c.DrawTextCentered(cy+28, fmt.Sprintf("SCORE %+d  %s", r.Score, strings.ToUpper(r.Remaining)), 2, colorWhite)
	if r.Detail != "" {
		c.DrawTextCentered(cy+64, truncateASCII(r.Detail, 20), 2, colorMuted)
	}
}

func renderSettingsScreen(c *Canvas, cx, cy, outerR int, power PowerSnapshot, cfg OSConfig) {
	c.DrawArc(cx, cy, outerR, 6, float64(power.ActiveBrightPct)/100.0, colorOrange)
	c.DrawTextCentered(cy-132, "SETTINGS", 2, colorOrange)
	c.DrawTextCentered(cy-106, fmt.Sprintf("SWIPE: BRIGHTNESS %d%%", power.ActiveBrightPct), 2, colorWhite)
	drawWatchButton(c, cx, cy-56, 240, "HAPTICS "+watchToggleLabel(!cfg.HapticsMuted), true)
	drawWatchButton(c, cx, cy+45, 240, "AUTO SLEEP "+watchToggleLabel(cfg.AutoSuspend), true)
}

func drawLegacyPageDots(c *Canvas, cx, y, active, total int) {
	if total <= 1 {
		return
	}
	spacing := 16
	startX := cx - (total-1)*spacing/2
	for i := 0; i < total; i++ {
		col := colorSurface
		r := 3
		if i == active {
			col = colorOrange
			r = 4
		}
		c.FillCircle(startX+i*spacing, y, r, col)
	}
}
