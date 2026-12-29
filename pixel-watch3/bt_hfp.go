package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The Hands-Free side of HFP 1.7 (Bluetooth Hands-Free Profile): the watch
// tells the phone what it can do, follows the call indicators, and answers,
// declines or ends calls with AT commands. The call's audio comes over a SCO
// link the phone opens (CVSD, 8 kHz: no codec negotiation is offered).

const (
	// HF features: CLI presentation, remote volume control, enhanced call status.
	hfFeatures = 1<<2 | 1<<4 | 1<<5

	hfpCmdTimeout = 5 * time.Second
)

// hfpCallState is what the phone's indicators say.
type hfpCallState int

const (
	hfpIdle hfpCallState = iota
	hfpIncoming
	hfpOutgoing // dialling or alerting
	hfpActive
)

func (s hfpCallState) String() string {
	return [...]string{"idle", "incoming", "outgoing", "active"}[s]
}

// hfpEvents is how the client reports to the rest of the watch.
type hfpEvents struct {
	connected func(on bool)
	call      func(state hfpCallState, number, name string)
	volume    func(level int) // speaker gain 0..15 set by the phone
	inband    func(on bool)
}

type hfpCmd struct {
	line string
	done func(ok bool, lines []string)
	sent time.Time
}

// hfpClient is the AT state machine on one RFCOMM channel.
type hfpClient struct {
	write func(string) error
	ev    hfpEvents
	now   func() time.Time

	rx      string
	queue   []hfpCmd
	cur     *hfpCmd
	lines   []string
	slcUp   bool
	agFeats int
	indName map[int]string // indicator index (1-based) → name
	ind     map[string]int
	state   hfpCallState
	number  string
	name    string
}

func newHFPClient(write func(string) error, ev hfpEvents) *hfpClient {
	return &hfpClient{write: write, ev: ev, now: time.Now, indName: map[int]string{}, ind: map[string]int{}}
}

// Start begins the service level connection.
func (h *hfpClient) Start() {
	h.send(fmt.Sprintf("AT+BRSF=%d", hfFeatures), func(ok bool, lines []string) {
		for _, l := range lines {
			if v, found := strings.CutPrefix(l, "+BRSF:"); found {
				h.agFeats, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
	})
	h.send("AT+CIND=?", func(ok bool, lines []string) {
		for _, l := range lines {
			if v, found := strings.CutPrefix(l, "+CIND:"); found {
				h.parseIndicatorNames(v)
			}
		}
	})
	h.send("AT+CIND?", func(ok bool, lines []string) {
		for _, l := range lines {
			if v, found := strings.CutPrefix(l, "+CIND:"); found {
				for i, f := range strings.Split(v, ",") {
					if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
						h.setIndicator(i+1, n, false)
					}
				}
			}
		}
	})
	h.send("AT+CMER=3,0,0,1", func(ok bool, lines []string) {
		if !ok {
			return
		}
		h.slcUp = true
		if h.ev.connected != nil {
			h.ev.connected(true)
		}
		h.send("AT+CLIP=1", nil)
		if cmd := h.indicatorFilter(); cmd != "" {
			h.send(cmd, nil) // a phone that refuses goes on reporting them all
		}
		h.send("AT+CMEE=1", nil)
		h.reportCall()
	})
}

// parseIndicatorNames reads ("service",(0,1)),("call",(0,1)),…
func (h *hfpClient) parseIndicatorNames(v string) {
	idx := 0
	for {
		i := strings.IndexByte(v, '"')
		if i < 0 {
			return
		}
		j := strings.IndexByte(v[i+1:], '"')
		if j < 0 {
			return
		}
		idx++
		h.indName[idx] = strings.ToLower(v[i+1 : i+1+j])
		v = v[i+1+j+1:]
	}
}

// indicatorFilter asks the phone to report only the call indicators. It reports
// all of them otherwise: every change of its signal strength and battery wakes
// the watch, which shows neither.
func (h *hfpClient) indicatorFilter() string {
	if len(h.indName) == 0 {
		return ""
	}
	on := make([]string, len(h.indName))
	for i := range on {
		on[i] = "0"
		if callIndicator(h.indName[i+1]) {
			on[i] = "1"
		}
	}
	return "AT+BIA=" + strings.Join(on, ",")
}

func callIndicator(name string) bool {
	return name == "call" || name == "callsetup" || name == "call_setup" || name == "callheld"
}

func (h *hfpClient) setIndicator(index, value int, report bool) {
	name := h.indName[index]
	if name == "" {
		return
	}
	h.ind[name] = value
	if callIndicator(name) {
		if report {
			h.reportCall()
		} else {
			h.state = h.derive()
		}
	}
}

func (h *hfpClient) derive() hfpCallState {
	setup := h.ind["callsetup"]
	if v, ok := h.ind["call_setup"]; ok {
		setup = v
	}
	switch {
	case setup == 1:
		return hfpIncoming
	case setup == 2 || setup == 3:
		if h.ind["call"] == 1 {
			return hfpActive
		}
		return hfpOutgoing
	case h.ind["call"] == 1:
		return hfpActive
	}
	return hfpIdle
}

func (h *hfpClient) reportCall() {
	st := h.derive()
	if st == hfpIdle {
		h.number, h.name = "", ""
	}
	changed := st != h.state
	h.state = st
	if st == hfpActive && changed && h.number == "" {
		h.send("AT+CLCC", nil) // the number of a call that did not ring here
	}
	if h.ev.call != nil && (changed || st != hfpIdle) {
		h.ev.call(st, h.number, h.name)
	}
}

// Answer, Hangup and Volume act on the call.
func (h *hfpClient) Answer() { h.send("ATA", nil) }

func (h *hfpClient) Hangup() { h.send("AT+CHUP", nil) }

func (h *hfpClient) Volume(level int) {
	h.send(fmt.Sprintf("AT+VGS=%d", max(0, min(15, level))), nil)
}

// State is the call as last reported.
func (h *hfpClient) State() hfpCallState { return h.state }

func (h *hfpClient) send(line string, done func(ok bool, lines []string)) {
	h.queue = append(h.queue, hfpCmd{line: line, done: done})
	h.pump()
}

func (h *hfpClient) pump() {
	if h.cur != nil || len(h.queue) == 0 {
		return
	}
	c := h.queue[0]
	h.queue = h.queue[1:]
	c.sent = h.now()
	h.cur = &c
	h.lines = nil
	if err := h.write(c.line + "\r"); err != nil {
		h.finish(false)
	}
}

func (h *hfpClient) finish(ok bool) {
	c := h.cur
	lines := h.lines
	h.cur, h.lines = nil, nil
	if c != nil && c.done != nil {
		c.done(ok, lines)
	}
	h.pump()
}

// Tick drops a command the phone never answered.
func (h *hfpClient) Tick() {
	if h.cur != nil && h.now().Sub(h.cur.sent) > hfpCmdTimeout {
		h.finish(false)
	}
}

// Receive takes bytes from the RFCOMM channel.
func (h *hfpClient) Receive(b []byte) {
	h.rx += string(b)
	if len(h.rx) > 4096 {
		h.rx = h.rx[len(h.rx)-1024:]
	}
	for {
		i := strings.IndexAny(h.rx, "\r\n")
		if i < 0 {
			return
		}
		line := strings.TrimSpace(h.rx[:i])
		h.rx = h.rx[i+1:]
		if line != "" {
			h.line(line)
		}
	}
}

func (h *hfpClient) line(l string) {
	switch {
	case l == "OK":
		h.finish(true)
	case l == "ERROR" || strings.HasPrefix(l, "+CME ERROR"):
		h.finish(false)
	case l == "RING":
		if h.state == hfpIdle && h.slcUp {
			h.ind["callsetup"] = 1
			h.reportCall()
		}
	case strings.HasPrefix(l, "+CIEV:"):
		btFrames.ciev.Add(1)
		f := strings.Split(strings.TrimSpace(l[6:]), ",")
		if len(f) == 2 {
			i, e1 := strconv.Atoi(strings.TrimSpace(f[0]))
			v, e2 := strconv.Atoi(strings.TrimSpace(f[1]))
			if e1 == nil && e2 == nil {
				h.setIndicator(i, v, true)
			}
		}
	case strings.HasPrefix(l, "+CLIP:"):
		f := splitATFields(l[6:])
		if len(f) > 0 && f[0] != "" {
			number := f[0]
			name := ""
			if len(f) > 5 {
				name = f[5]
			}
			if number != h.number || name != h.name {
				h.number, h.name = number, name
				h.reportCall()
			}
		}
	case strings.HasPrefix(l, "+CLCC:"):
		// +CLCC: idx,dir,status,mode,mpty,"number",type
		f := splitATFields(l[6:])
		if len(f) > 5 && f[5] != "" && h.number == "" {
			h.number = f[5]
			h.reportCall()
		}
	case strings.HasPrefix(l, "+VGS:") || strings.HasPrefix(l, "+VGS="):
		if v, err := strconv.Atoi(strings.TrimSpace(l[5:])); err == nil && h.ev.volume != nil {
			h.ev.volume(v)
		}
	case strings.HasPrefix(l, "+BSIR:"):
		if h.ev.inband != nil {
			h.ev.inband(strings.TrimSpace(l[6:]) == "1")
		}
	default:
		if h.cur != nil {
			h.lines = append(h.lines, l)
		}
	}
}

// splitATFields splits a result's values, unquoting strings.
func splitATFields(s string) []string {
	var out []string
	var cur strings.Builder
	quoted := false
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ',' && !quoted:
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	return append(out, strings.TrimSpace(cur.String()))
}
