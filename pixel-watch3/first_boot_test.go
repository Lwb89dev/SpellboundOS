//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestTrialDurationParsing(t *testing.T) {
	if got := trialDuration("console=ttyAMA0 spellbound.trial=45 rootwait"); got != 45*time.Second {
		t.Fatalf("got %v, want 45s", got)
	}
	if got := trialDuration("spellbound.trial=0"); got != 0 {
		t.Fatalf("expected 0 for out-of-range duration, got %v", got)
	}
	if got := trialDuration("spellbound.trial=121"); got != 0 {
		t.Fatalf("expected 0 for >120s duration, got %v", got)
	}
	if got := trialDuration("console=ttyMSM0"); got != 0 {
		t.Fatalf("expected 0 when absent, got %v", got)
	}
}

func TestResolveModuleLoadOrderAndSkipBlocked(t *testing.T) {
	rawDep := `
dwc3-msm.ko: phy-msm-snps-hs.ko google-extcon-shim.ko gcc-monaco.ko
phy-msm-snps-hs.ko: clk-qcom.ko
gcc-monaco.ko: clk-qcom.ko
clk-qcom.ko:
google-extcon-shim.ko: qpnp-smblite-main.ko
a.ko: b.ko
b.ko: a.ko
`
	deps := parseModulesDep(rawDep)
	order := resolveModuleLoadOrder(deps, []string{"dwc3-msm.ko", "a.ko"}, vendorUSBBlockedModules)

	if slices.Contains(order, "google-extcon-shim.ko") {
		t.Fatalf("blocked module google-extcon-shim.ko must not be scheduled: %v", order)
	}
	idxClk := slices.Index(order, "clk-qcom.ko")
	idxPhy := slices.Index(order, "phy-msm-snps-hs.ko")
	idxGcc := slices.Index(order, "gcc-monaco.ko")
	idxDwc := slices.Index(order, "dwc3-msm.ko")
	if idxClk < 0 || idxPhy < 0 || idxGcc < 0 || idxDwc < 0 {
		t.Fatalf("missing expected modules in %v", order)
	}
	if !(idxClk < idxPhy && idxClk < idxGcc && idxPhy < idxDwc && idxGcc < idxDwc) {
		t.Fatalf("invalid topological order: %v", order)
	}
}

func TestM2CmdlineAndStages(t *testing.T) {
	if got := m2StageFromCmdline("rdinit=/spellbound_init spellbound.m2=h2 spellbound.safety_reboot=300"); got != "h2" {
		t.Fatalf("got stage %q, want h2", got)
	}
	if got := m2StageFromCmdline("rdinit=/spellbound_init spellbound.m2=invalid"); got != "" {
		t.Fatalf("expected empty stage for invalid input, got %q", got)
	}
	if got := safetyRebootDuration("spellbound.safety_reboot=300"); got != 300*time.Second {
		t.Fatalf("got safety reboot %v, want 300s", got)
	}
	if got := safetyRebootDuration("spellbound.safety_reboot=10"); got != 0 {
		t.Fatalf("expected 0 for <30s safety reboot, got %v", got)
	}
	h1, err := vendorStageTargetModules("h1")
	if err != nil || len(h1) == 0 {
		t.Fatalf("h1 stage failed: %v", err)
	}
	h2, err := vendorStageTargetModules("h2")
	if err != nil || len(h2) <= len(h1) {
		t.Fatalf("h2 stage should include h1 + power modules")
	}
	h3, err := vendorStageTargetModules("h3")
	if err != nil || len(h3) <= len(h2) || !slices.Contains(h3, "msm_drm.ko") {
		t.Fatalf("h3 stage should include msm_drm.ko")
	}
	if _, err := vendorStageTargetModules("unknown"); err == nil {
		t.Fatalf("expected error for unknown stage")
	}
}

func TestParseInsmodArgs(t *testing.T) {
	targets, params := parseInsmodArgs([]string{
		"dispcc-monaco.ko",
		"msm_drm.ko",
		"dsi_display0=qcom,mdss_dsi_wj014sgm_amoled_14_cmd:",
		"dumpstate=1",
		"rtc-pm8xxx.ko",
	})
	wantTargets := []string{"dispcc-monaco.ko", "msm_drm.ko", "rtc-pm8xxx.ko"}
	if !slices.Equal(targets, wantTargets) {
		t.Fatalf("targets=%v want %v", targets, wantTargets)
	}
	wantParam := "dsi_display0=qcom,mdss_dsi_wj014sgm_amoled_14_cmd: dumpstate=1"
	if params["msm_drm.ko"] != wantParam {
		t.Fatalf("msm_drm params=%q want %q", params["msm_drm.ko"], wantParam)
	}
	if params["rtc-pm8xxx.ko"] != "" {
		t.Fatalf("unexpected rtc params=%q", params["rtc-pm8xxx.ko"])
	}
}

func TestDiscoverSysBlockPartitions(t *testing.T) {
	root := t.TempDir()
	partDir := filepath.Join(root, "mmcblk0", "mmcblk0p42")
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		t.Fatal(err)
	}
	uevent := "MAJOR=179\nMINOR=42\nDEVNAME=mmcblk0p42\nDEVTYPE=partition\nPARTN=42\nPARTNAME=boot_b\n"
	if err := os.WriteFile(filepath.Join(partDir, "uevent"), []byte(uevent), 0o644); err != nil {
		t.Fatal(err)
	}
	ignoreDir := filepath.Join(root, "mmcblk0", "mmcblk0p1")
	if err := os.MkdirAll(ignoreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ignoreDir, "uevent"), []byte("DEVNAME=mmcblk0p1\nPARTNAME=persist\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	parts := discoverSysBlockPartitions(root)
	if len(parts) != 1 || parts[0].Name != "boot_b" || parts[0].Target != "/dev/mmcblk0p42" {
		t.Fatalf("unexpected sysfs partitions: %+v", parts)
	}
}

func TestDRMModeSelectionAndAlignedWrite(t *testing.T) {
	modes := []drmModeModeInfo{
		{HDisplay: 408, VDisplay: 408, VRefresh: 60},
		{HDisplay: 456, VDisplay: 456, VRefresh: 60, Type: drmModeTypePreferred},
	}
	got := selectPreferredDRMMode(modes)
	if got.HDisplay != 456 || got.VDisplay != 456 {
		t.Fatalf("got mode %dx%d want 456x456", got.HDisplay, got.VDisplay)
	}

	src := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	dst := make([]byte, len(src))
	writeAligned32(dst, src)
	if !bytes.Equal(dst, src) {
		t.Fatalf("writeAligned32 mismatch: got %v want %v", dst, src)
	}
}

func TestBacklightRediscover(t *testing.T) {
	blDir := t.TempDir()
	bc := discoverBacklight(blDir)
	if bc.Available() {
		t.Fatalf("expected unavailable before panel probe")
	}
	panel := filepath.Join(blDir, "panel0-backlight")
	if err := os.MkdirAll(panel, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(panel, "max_brightness"), []byte("4095\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(panel, "brightness"), []byte("2048\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !bc.Rediscover(blDir) || !bc.Available() || bc.Name() != "panel0-backlight" || bc.Percent() != 50 {
		t.Fatalf("rediscover failed: avail=%v name=%q pct=%d", bc.Available(), bc.Name(), bc.Percent())
	}
}
