package app

import (
	"bufio"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What a process uses, measured as Activity Monitor measures it (decision 0036). ps's %cpu is a decaying average
// over up to a minute, so a process that has just gone quiet still shows most of its burst; resident memory counts
// every shared page once per process and leaves out compressed ones, so a tree of processes added up reads well
// above what they use; and a sum over processes misses every process that started and ended between two
// snapshots, such as a build's compilers, and the kernel. So a snapshot's CPU is each process's CPU time used since
// an earlier snapshot (cpuRates), and on macOS one top runs for the daemon's life (topLoop) and every usageEvery
// reports each process's footprint, the figure in Activity Monitor's Memory column, and how busy the machine's
// cores were, from the kernel's counters. Where top has not reported (a command run outside the daemon, Linux), a
// process's resident memory stands in and the machine's CPU is the sum of its processes'.

// measure fills in a snapshot taken at now: each process's recent CPU, then top's footprint and machine CPU.
func measure(p *procTable, now time.Time) *procTable {
	if p == nil {
		return nil
	}
	p.at = now
	cpuRates(p)
	if t := topLatest(); t != nil && now.Sub(t.at) < 2*usageEvery+5*time.Second {
		for pid := range p.kb {
			if kb, ok := t.kb[pid]; ok {
				p.kb[pid] = kb
			}
		}
		p.foot = true
		if t.busy >= 0 {
			p.busy = t.busy * float64(runtime.NumCPU())
		}
	}
	if n := netLatest(); n != nil && now.Sub(n.at) < 2*usageEvery+10*time.Second {
		p.net, p.netB = n.kbs, n.bytes
	}
	return p
}

// cpuSpan is how far back a snapshot's CPU looks, at least: every view of the machine shares the same window.
const cpuSpan = 10 * time.Second

type cpuSnap struct {
	at   time.Time
	time map[int]float64 // CPU seconds by pid
}

var (
	cpuMu   sync.Mutex
	cpuPast []cpuSnap // the last minute's snapshots, oldest first
)

// cpuRates sets each process's CPU to what it used since an earlier snapshot: its CPU seconds since then over the
// seconds between, from the newest snapshot at least cpuSpan old, else the oldest at least 2 seconds old. A
// process that started since counts its whole life. With no earlier snapshot (the first in this program) ps's
// figure stands.
func cpuRates(p *procTable) {
	if len(p.time) == 0 {
		return
	}
	cpuMu.Lock()
	defer cpuMu.Unlock()
	var base *cpuSnap
	for i := len(cpuPast) - 1; i >= 0 && base == nil; i-- {
		if p.at.Sub(cpuPast[i].at) >= cpuSpan {
			base = &cpuPast[i]
		}
	}
	for i := 0; i < len(cpuPast) && base == nil; i++ {
		if p.at.Sub(cpuPast[i].at) >= 2*time.Second {
			base = &cpuPast[i]
		}
	}
	if base != nil {
		win := p.at.Sub(base.at).Seconds()
		for pid, t := range p.time {
			if age := p.age[pid]; age < win { // started since: all of its time is in the window
				p.cpu[pid] = 100 * t / max(age, 1)
			} else if was, ok := base.time[pid]; ok && t >= was {
				p.cpu[pid] = 100 * (t - was) / win
			}
		}
	}
	old := 0
	for old < len(cpuPast) && (p.at.Sub(cpuPast[old].at) > time.Minute || len(cpuPast)-old >= 64) {
		old++
	}
	cpuPast = append(cpuPast[old:], cpuSnap{p.at, p.time})
}

// topSample is one of top's reports.
type topSample struct {
	at   time.Time
	busy float64         // percent of every core in use since top's previous report; -1 for its first
	kb   map[int]float64 // each process's footprint
}

var (
	topMu   sync.Mutex
	topLast *topSample
)

func topLatest() *topSample {
	topMu.Lock()
	defer topMu.Unlock()
	return topLast
}

// topLoop runs top on macOS until stop is closed, and again a minute after it ends.
func topLoop(stop chan struct{}) {
	if runtime.GOOS != "darwin" {
		return
	}
	for {
		runTop(stop)
		select {
		case <-stop:
			return
		case <-time.After(time.Minute):
		}
		if quitting.Load() {
			return
		}
	}
}

func runTop(stop chan struct{}) {
	cmd := exec.Command("top", "-l", "0", "-s", strconv.Itoa(int(usageEvery/time.Second)), "-stats", "pid,mem")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-stop:
		case <-done:
		}
		cmd.Process.Kill()
	}()
	parseTop(out, func(s *topSample) {
		topMu.Lock()
		topLast = s
		topMu.Unlock()
	})
	close(done)
	cmd.Wait()
}

// parseTop reads top's logging output (-l 0 -stats pid,mem) and hands over each report once all its processes are
// in. A report is "Processes: N total, ...", the machine's lines, among them "CPU usage: 52.89% user, 29.21% sys,
// 17.88% idle", then a PID MEM header and a line per process with its footprint (4272K, 19M+, 2G-). A report cut
// off by the end is dropped.
func parseTop(r io.Reader, publish func(*topSample)) {
	sc := bufio.NewScanner(r)
	var cur *topSample
	want, rows, first := 0, false, true
	done := func() {
		if cur != nil && len(cur.kb) > 0 {
			publish(cur)
			first = false
		}
		cur = nil
	}
	for sc.Scan() {
		l := sc.Text()
		switch {
		case strings.HasPrefix(l, "Processes:"):
			done()
			want = 0
			if f := strings.Fields(l); len(f) > 1 {
				want, _ = strconv.Atoi(f[1])
			}
			cur, rows = &topSample{at: time.Now(), busy: -1, kb: map[int]float64{}}, false
		case cur == nil:
		case strings.HasPrefix(l, "CPU usage:"):
			// the first report has no earlier one to measure from
			if i := strings.Index(l, "% idle"); i > 0 && !first {
				f := strings.Fields(l[:i])
				if idle, err := strconv.ParseFloat(f[len(f)-1], 64); err == nil {
					cur.busy = min(100, max(0, 100-idle))
				}
			}
		case strings.HasPrefix(l, "PID"):
			rows = true
		case rows:
			if f := strings.Fields(l); len(f) == 2 {
				pid, err := strconv.Atoi(f[0])
				if kb, ok := topKB(f[1]); err == nil && ok {
					cur.kb[pid] = kb
				}
			}
			if want > 0 && len(cur.kb) >= want {
				done()
			}
		}
	}
}

// topKB reads one of top's sizes (512B, 4272K, 19M+, 2G-) as kilobytes.
func topKB(s string) (float64, bool) {
	s = strings.TrimRight(s, "+-*")
	if s == "" {
		return 0, false
	}
	unit := map[byte]float64{'B': 1.0 / 1024, 'K': 1, 'M': 1 << 10, 'G': 1 << 20, 'T': 1 << 30}[s[len(s)-1]]
	v, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if unit == 0 || err != nil || v < 0 {
		return 0, false
	}
	return v * unit, true
}
