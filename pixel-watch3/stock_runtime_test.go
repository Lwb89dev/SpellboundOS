package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

// Option parsing happens before the probe lookup, so on a host without
// /stock-agm-probe valid options stop at "no stock AGM probe" and invalid ones
// at their own error.
func TestStockRuntimeToneOptions(t *testing.T) {
	if _, err := os.Stat("/stock-agm-probe"); err == nil {
		t.Skip("running inside a RAM image with the stock AGM probe")
	}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"tone", "2", "--amp", "16000", "--seconds", "3", "--vol-level", "0", "--dapm", "--kprobe"}, "no stock AGM probe"},
		{[]string{"tone", "8", "--gain", "84", "--delay", "45"}, "no stock AGM probe"},
		{[]string{"agm", "--verbose"}, "no stock AGM probe"},
		{[]string{"tone", "--vol-level", "16"}, "--vol-level takes 0..15"},
		{[]string{"tone", "--amp", "40000"}, "--amp takes 1..32000"},
		{[]string{"tone", "--gain", "120"}, "--gain takes 0..100"},
		{[]string{"tone", "--seconds", "0"}, "--seconds takes 1..10"},
		{[]string{"tone", "--delay", "500"}, "--delay takes 0..120"},
		{[]string{"agm", "--vol-level", "0"}, "usage: diag stock-runtime"},
		{[]string{"tone", "--bogus"}, "usage: diag stock-runtime"},
	}
	for _, c := range cases {
		err := runDiagStockRuntime(io.Discard, c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want error containing %q", c.args, err, c.want)
		}
	}
}
