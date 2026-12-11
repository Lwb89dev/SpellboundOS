//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
)

// ErrProductionOfflineMode is returned whenever a subsystem attempts direct
// watch-originated Internet/Wi-Fi traffic under the default production profile.
var ErrProductionOfflineMode = errors.New("blocked by SpellboundOS production offline policy (zero direct watch Internet; use companion link or devnet build)")

// PrivacyStatus summarizes active watch network isolation and radio policy.
type PrivacyStatus struct {
	Profile              string   `json:"profile"`
	DirectNetworkAllowed bool     `json:"direct_network_allowed"`
	BlockedAttempts      uint64   `json:"blocked_attempts"`
	LastBlocked          string   `json:"last_blocked,omitempty"`
	DisabledRadios       []string `json:"disabled_radios"`
	AllowedLocalLinks    []string `json:"allowed_local_links"`
}

// PrivacyPolicy enforces default-deny direct Internet isolation on the watch.
type PrivacyPolicy struct {
	mu               sync.Mutex
	logs             *RingLog
	testAllowDirect  *bool
	blockedAttempts  uint64
	lastBlocked      string
}

func newPrivacyPolicy(logs *RingLog) *PrivacyPolicy {
	return &PrivacyPolicy{logs: logs}
}

// setTestAllowDirectNet is strictly for in-package unit tests exercising
// mock loopback servers without rebuilding under -tags devnet.
func (p *PrivacyPolicy) setTestAllowDirectNet(allow bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	v := allow
	p.testAllowDirect = &v
}

func (p *PrivacyPolicy) DirectNetworkAllowed() bool {
	if p == nil {
		return buildAllowsDirectNetwork()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.testAllowDirect != nil {
		return *p.testAllowDirect
	}
	return buildAllowsDirectNetwork()
}

func (p *PrivacyPolicy) CheckDirectNetwork(subsystem, target string) error {
	if p.DirectNetworkAllowed() {
		return nil
	}
	if p != nil {
		p.mu.Lock()
		p.blockedAttempts++
		p.lastBlocked = fmt.Sprintf("%s:%s", subsystem, target)
		logs := p.logs
		p.mu.Unlock()
		if logs != nil {
			logs.Log("warn", "privacy", "blocked outbound network attempt: %s (%s)", subsystem, target)
		}
	}
	return fmt.Errorf("%s (%s): %w", subsystem, target, ErrProductionOfflineMode)
}

func (p *PrivacyPolicy) Status() PrivacyStatus {
	st := PrivacyStatus{
		Profile:              buildNetworkProfile,
		DirectNetworkAllowed: p.DirectNetworkAllowed(),
		DisabledRadios:       []string{"wifi", "cellular", "nfc", "uwb"},
		AllowedLocalLinks:    []string{"ble-companion", "usb-diagnostic"},
	}
	if p != nil {
		p.mu.Lock()
		st.BlockedAttempts = p.blockedAttempts
		st.LastBlocked = p.lastBlocked
		p.mu.Unlock()
	}
	return st
}

func runPrivacyCommand(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "status") {
		return errors.New("usage: privacy status")
	}
	var p *PrivacyPolicy
	if rt != nil {
		p = rt.privacy
	}
	st := p.Status()
	fmt.Fprintf(out, "Privacy: profile=%s direct_net=%v blocked=%d\n",
		st.Profile, st.DirectNetworkAllowed, st.BlockedAttempts)
	if st.LastBlocked != "" {
		fmt.Fprintf(out, "Last blocked: %s\n", st.LastBlocked)
	}
	fmt.Fprintf(out, "Disabled radios: %v\n", st.DisabledRadios)
	fmt.Fprintf(out, "Allowed local links: %v\n", st.AllowedLocalLinks)
	return nil
}

// requireRelayAllowed is the check made at the point a relay socket is
// opened. Callers already ask the PrivacyPolicy first; this keeps a new or
// forgotten call path from reaching the Internet under the production
// profile. Loopback stays reachable so a relay on the phone link can be used.
func requireRelayAllowed(rawURL string) error {
	if buildAllowsDirectNetwork() {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("relay URL: %w", ErrProductionOfflineMode)
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost") {
		return nil
	}
	return fmt.Errorf("relay (%s): %w", host, ErrProductionOfflineMode)
}
