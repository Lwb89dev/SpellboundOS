//go:build linux

package main

import (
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
