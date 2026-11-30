package app

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPsSecs(t *testing.T) {
	for in, want := range map[string]float64{"0:00.21": .21, "294:47.10": 17687.1, "1:02:03.45": 3723.45, "00:00:01": 1,
		"1-02:03:04": 93784, "12:34": 754} {
		if got, ok := psSecs(in); !ok || got < want-.001 || got > want+.001 {
			t.Errorf("psSecs(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "bash", "12", "1:2:3:4", "x-1:00", "-1:00"} {
		if _, ok := psSecs(in); ok {
			t.Errorf("psSecs(%q) read a duration", in)
		}
	}
}

// A process's CPU is what it used since a snapshot at least cpuSpan back, not ps's decaying average; one that
// started since counts its whole life; the first snapshot keeps ps's figure.
func TestCPURates(t *testing.T) {
	cpuMu.Lock()
	cpuPast = nil
	cpuMu.Unlock()
	defer func() { cpuMu.Lock(); cpuPast = nil; cpuMu.Unlock() }()
	t0 := time.Now()
	// pid ppid pgid %cpu rss time etime
	a := measure(parseProcs(`10 1 10 80.0 1024 0:10.00 05:00
11 1 11 60.0 1024 0:01.00 01:00
`), t0)
	if a.cpu[10] != 80 || a.cpu[11] != 60 {
		t.Fatalf("the first snapshot keeps ps's figures: %v", a.cpu)
	}
	b := measure(parseProcs(`10 1 10 99.0 1024 0:13.00 05:15
11 1 11 55.0 1024 0:01.00 01:15
12 1 12 10.0 1024 0:02.00 00:04
`), t0.Add(15*time.Second))
	if b.cpu[10] != 20 || b.cpu[11] != 0 || b.cpu[12] != 50 {
		t.Fatalf("15 s later: %v, want 20%% (3 s of 15), 0%% (gone quiet) and 50%% (2 s in its 4 s)", b.cpu)
	}
	// A second later, the window still reaches back at least cpuSpan: to the first snapshot.
	c := measure(parseProcs(`10 1 10 99.0 1024 0:13.50 05:16
`), t0.Add(16*time.Second))
	if c.cpu[10] != 100*3.5/16 {
		t.Fatalf("16 s after the first: %v, want %v", c.cpu[10], 100*3.5/16)
	}
}

func TestTopKB(t *testing.T) {
	for in, want := range map[string]float64{"4272K": 4272, "19M": 19456, "19M+": 19456, "2G-": 2 << 20, "512B": .5, "1.5G": 1.5 * (1 << 20)} {
		if got, ok := topKB(in); !ok || got != want {
			t.Errorf("topKB(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "MEM", "12", "-"} {
		if _, ok := topKB(in); ok {
			t.Errorf("topKB(%q) read a size", in)
		}
	}
}

// top's reports: each handed over once its processes are in, the machine's busy share from the second on, a
// report cut off by the end dropped.
func TestParseTop(t *testing.T) {
	report := func(n int, idle string, rows ...string) string {
		return "Processes: " + strconv.Itoa(n) + " total, 1 running, 2 sleeping, 9 threads\n2026/12/01 00:15:02\n" +
			"Load Avg: 3.1, 2.0, 1.5\nCPU usage: 40.0% user, 20.0% sys, " + idle + "% idle\nPhysMem: 29G used (4763M wired), 2116M unused.\n\nPID    MEM\n" +
			strings.Join(rows, "\n") + "\n"
	}
	in := report(2, "23.6", "99760  4272K", "99696  19M+") + report(2, "17.88", "99760  5M", "99696  2G-") + report(3, "50", "1 1M")
	var got []*topSample
	parseTop(strings.NewReader(in), func(s *topSample) { got = append(got, s) })
	if len(got) != 2 {
		t.Fatalf("%d reports, want 2", len(got))
	}
	if got[0].busy != -1 || got[0].kb[99760] != 4272 || got[0].kb[99696] != 19456 {
		t.Fatalf("first report: %+v", got[0])
	}
	if d := got[1].busy - 82.12; d > .001 || d < -.001 || got[1].kb[99696] != 2<<20 {
		t.Fatalf("second report: %+v", got[1])
	}
}

// With top reporting, a process's memory is its footprint and the machine's CPU the kernel's figure; a report
// older than two samples is not used.
func TestMeasureUsesTop(t *testing.T) {
	defer func() { topMu.Lock(); topLast = nil; topMu.Unlock() }()
	now := time.Now()
	topMu.Lock()
	topLast = &topSample{at: now.Add(-5 * time.Second), busy: 50, kb: map[int]float64{10: 300}}
	topMu.Unlock()
	p := measure(parseProcs("10 1 10 5.0 1024\n11 1 11 5.0 2048\n"), now)
	if !p.foot || p.kb[10] != 300 || p.kb[11] != 2048 || p.busy != 50*float64(runtime.NumCPU()) {
		t.Fatalf("with top: foot %v kb %v busy %v", p.foot, p.kb, p.busy)
	}
	topMu.Lock()
	topLast.at = now.Add(-time.Hour)
	topMu.Unlock()
	if p := measure(parseProcs("10 1 10 5.0 1024\n"), now); p.foot || p.kb[10] != 1024 || p.busy != 0 {
		t.Fatalf("with an old report: foot %v kb %v busy %v", p.foot, p.kb, p.busy)
	}
}

// An agent's row counts the detached jobs it started for its ticket; a job whose agent has gone keeps its own row.
// The machine's CPU is the kernel's figure when it is above what the processes add up to.
func TestUsageFoldsJobsIntoTheirAgent(t *testing.T) {
	usageMu.Lock()
	usageHist = nil
	usageMu.Unlock()
	// pid ppid pgid cpu rss(KB): agent 10 for T1; its detached job 20 with a child; job 30 for T9, whose agent is gone
	p := parseProcs(`10 1 10 50 1024
20 1 20 100 2048
21 20 20 100 2048
30 1 30 10 1024
`)
	p.busy = 900
	recordUsage(p, 8192, map[string][]usageRoot{"one": {{10, "agent", "b1", "T1"}, {20, "job", "serve", "T1"}, {30, "job", "old", "T9"}}})
	v := usageFor("one")
	want := []usagePart{{Kind: "agent", Name: "b1", For: "T1", CPU: 250, MB: 5, Procs: 3, Jobs: 1}, {Kind: "job", Name: "old", For: "T9", CPU: 10, MB: 1, Procs: 1}}
	if len(v.Parts) != 2 || v.Parts[0] != want[0] || v.Parts[1] != want[1] {
		t.Fatalf("rows %+v, want %+v", v.Parts, want)
	}
	if v.Now[0] != 900 {
		t.Fatalf("machine cpu %d, want the kernel's 900", v.Now[0])
	}
	p.busy = 100 // below the processes' 260: the processes stand
	recordUsage(p, 8192, map[string][]usageRoot{"one": {{10, "agent", "b1", "T1"}}})
	if v := usageFor("one"); v.Now[0] != 260 {
		t.Fatalf("machine cpu %d, want the processes' 260", v.Now[0])
	}
}
