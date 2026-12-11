//go:build linux

package main

// Crown sensitivity presets stored in OSConfig.CrownMode. The crown stays off
// by default: raw rotation was far too sensitive on the first builds, and the
// normaliser in ui_crown.go has not been validated on the wrist yet.
const (
	crownOff    = "off"
	crownLow    = "low"
	crownNormal = "normal"
	crownHigh   = "high"
)

func validCrownMode(m string) bool {
	switch m {
	case crownOff, crownLow, crownNormal, crownHigh:
		return true
	}
	return false
}
