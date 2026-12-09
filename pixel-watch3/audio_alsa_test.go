//go:build linux

package main

import (
	"math"
	"testing"
)

func TestGenerateSineTonePCMAndHWParamsLayout(t *testing.T) {
	pcm := generateSineTonePCM(880.0, 250, 48000, 0.30)
	if len(pcm) != 12000 {
		t.Fatalf("expected 12000 frames for 250ms @ 48kHz, got %d", len(pcm))
	}
	// Click-free fade edges start and end at 0.
	if pcm[0] != 0 || pcm[len(pcm)-1] != 0 {
		t.Fatalf("expected zeroed fade edges, got first=%d last=%d", pcm[0], pcm[len(pcm)-1])
	}
	var peak int16
	for _, s := range pcm {
		if s < 0 {
			s = -s
		}
		if s > peak {
			peak = s
		}
	}
	if peak < 8000 || peak > 11000 {
		t.Fatalf("unexpected sine peak amplitude %d for amp=0.30", peak)
	}

	var hw [608]byte
	hwParamsSetAll(&hw)
	hwParamsSetMaskBit(&hw, sndrvPCMHWParamAccess, sndrvPCMAccessRWInterleaved)
	hwParamsSetMaskBit(&hw, sndrvPCMHWParamFormat, sndrvPCMFormatS16LE)
	hwParamsSetIntervalExact(&hw, sndrvPCMHWParamChannels, 1)
	hwParamsSetIntervalExact(&hw, sndrvPCMHWParamRate, 48000)
	hwParamsSetIntervalRange(&hw, sndrvPCMHWParamPeriodSize, 256, 2048)

	if got := hwParamsGetIntervalMin(&hw, sndrvPCMHWParamRate); got != 48000 {
		t.Fatalf("rate interval mismatch: got %d want 48000", got)
	}
	if got := hwParamsGetIntervalMin(&hw, sndrvPCMHWParamChannels); got != 1 {
		t.Fatalf("channels interval mismatch: got %d want 1", got)
	}
	if got := hwParamsGetIntervalMin(&hw, sndrvPCMHWParamPeriodSize); got != 256 {
		t.Fatalf("period_size min mismatch: got %d want 256", got)
	}
	if math.Abs(float64(peak)/32767.0-0.30) > 0.05 {
		t.Fatalf("peak ratio drifted too far from 0.30")
	}
}

func TestGPRPacketRoundTrip(t *testing.T) {
	if gprDomainAPPS != 3 || gprDomainADSP != 2 || apmCmdGetSPFState != 0x01001021 || gprSrcPortSPFState != 0x2003 {
		t.Fatalf("unexpected AudioReach GPR constants: apps=%d adsp=%d op=0x%x srcPort=0x%x",
			gprDomainAPPS, gprDomainADSP, apmCmdGetSPFState, gprSrcPortSPFState)
	}
	req := buildGPRPacket(gprDomainADSP, gprDomainAPPS, gprSrcPortSPFState, gprPortAPM, 42, apmCmdGetSPFState, []byte{1, 2, 3, 4})
	if len(req) != 28 {
		t.Fatalf("expected 28-byte GPR packet, got %d", len(req))
	}
	parsed, err := parseGPRPacket(req)
	if err != nil {
		t.Fatalf("parseGPRPacket failed: %v", err)
	}
	if parsed.HdrWords != 6 || parsed.PktSize != 28 || parsed.DestDomain != gprDomainADSP ||
		parsed.SrcDomain != gprDomainAPPS || parsed.SrcPort != gprSrcPortSPFState || parsed.DestPort != gprPortAPM ||
		parsed.Token != 42 || parsed.Opcode != apmCmdGetSPFState || len(parsed.Payload) != 4 {
		t.Fatalf("unexpected parsed GPR packet: %+v", parsed)
	}
}
