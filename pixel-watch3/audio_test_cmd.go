package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
)

// runAudioCommand is the console's "audio" command: bring the audio domain
// up and open a capture stream without a phone, to see whether the
// microphone graphs open and whether the microphone hears anything.
//
//	audio status
//	audio warm (bring the audio domain up, without opening the microphone)
//	audio mic-test [seconds 1-30] [mic|call]
//	audio mic-dump [seconds 1-30] (16 kHz s16le PCM as base64, to tune the speech detector on the PC)
//	audio helper-log  (every stderr line of the last streams' helper)
func runAudioCommand(out io.Writer, args []string) error {
	if len(args) == 0 || args[0] == "status" {
		watchAudio.mu.Lock()
		ready, err := watchAudio.ready, watchAudio.err
		watchAudio.mu.Unlock()
		watchAudio.streamMu.Lock()
		busy := watchAudio.stream != nil
		watchAudio.streamMu.Unlock()
		fmt.Fprintf(out, "Audio: ready=%v stream_open=%v", ready, busy)
		if err != nil {
			fmt.Fprintf(out, " last_error=%q", err.Error())
		}
		fmt.Fprintln(out)
		return nil
	}
	if args[0] == "warm" {
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
		defer cancel()
		start := time.Now()
		if err := watchAudio.Ensure(ctx); err != nil {
			return err
		}
		fmt.Fprintf(out, "Audio ready after %s\n", time.Since(start).Truncate(time.Millisecond))
		return nil
	}
	if args[0] == "helper-log" {
		for _, line := range watchAudio.HelperLog() {
			fmt.Fprintln(out, line)
		}
		return nil
	}
	dump := args[0] == "mic-dump"
	if args[0] != "mic-test" && !dump {
		return errors.New("usage: audio status | audio warm | audio mic-test [seconds 1-30] [mic|call] | audio mic-dump [seconds 1-30] | audio helper-log")
	}
	seconds, mode := 5, "mic"
	for _, a := range args[1:] {
		if n, err := strconv.Atoi(a); err == nil && n >= 1 && n <= 30 {
			seconds = n
		} else if a == "mic" || a == "call" {
			mode = a
		} else {
			return fmt.Errorf("bad argument %q", a)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	start := time.Now()
	st, err := watchAudio.Open(ctx, mode)
	if err != nil {
		return fmt.Errorf("open %s stream: %w", mode, err)
	}
	defer st.Close()
	fmt.Fprintf(out, "%s stream open after %s, graph %q\n", mode, time.Since(start).Truncate(time.Millisecond), st.Variant)
	if mode == "call" {
		// Keep the speaker side fed with silence, as a call would.
		go func() {
			silence := make([]byte, audioPeriod*2)
			for ctx.Err() == nil {
				if _, err := st.Write(silence); err != nil {
					return
				}
			}
		}()
	}
	if dump {
		return dumpMic(out, st, seconds)
	}
	buf := make([]byte, audioRate*2) // one second
	for s := 1; s <= seconds; s++ {
		got := 0
		for got < len(buf) {
			n, err := st.Read(buf[got:])
			got += n
			if err != nil {
				fmt.Fprintf(out, "second %d: read stopped after %d bytes: %v\n", s, got, err)
				return nil
			}
		}
		rms, peak := pcmLevels(buf[:got])
		fmt.Fprintf(out, "second %d: rms %.1f dBFS, peak %d\n", s, dbfs(rms), peak)
	}
	return nil
}

// dumpMic prints the microphone as the dictation hears it before any
// filtering: 16 kHz s16le, base64, 57 bytes a line between two markers.
func dumpMic(out io.Writer, mic io.Reader, seconds int) error {
	raw := make([]byte, audioRate*2*seconds)
	n, err := io.ReadFull(mic, raw)
	pcm := newDecimator(audioRate/voiceRate).process(pcmFromBytes(raw[:n], nil), nil)
	b := pcmToBytes(pcm, nil)
	fmt.Fprintf(out, "pcm16k begin %d\n", len(b))
	for len(b) > 0 {
		k := min(57, len(b))
		fmt.Fprintln(out, base64.StdEncoding.EncodeToString(b[:k]))
		b = b[k:]
	}
	fmt.Fprintln(out, "pcm16k end")
	return err
}

// pcmLevels gives the RMS (0..1) and the absolute peak of s16le mono PCM.
func pcmLevels(pcm []byte) (float64, int) {
	var sum float64
	peak := 0
	n := len(pcm) / 2
	for i := 0; i < n; i++ {
		v := int(int16(binary.LittleEndian.Uint16(pcm[2*i:])))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
		f := float64(v) / 32768
		sum += f * f
	}
	if n == 0 {
		return 0, 0
	}
	return math.Sqrt(sum / float64(n)), peak
}

func dbfs(rms float64) float64 {
	if rms <= 0 {
		return -120
	}
	return 20 * math.Log10(rms)
}
