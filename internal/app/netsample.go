package app

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Network use per process, on macOS: nettop's bytes in and out since each process opened its first socket. One
// report takes nettop about five seconds and almost no CPU, and it holds its output back from a pipe while it
// streams, so netLoop asks for one report each usageEvery and turns two in a row into each process's rate. A
// process that starts and ends between two reports is not seen. Elsewhere there is no per-process count without
// root, and network is left out.

// netSample is each process's network rate between nettop's two latest reports.
type netSample struct {
	at    time.Time
	kbs   map[int]float64 // KB per second in and out, by pid
	total float64         // every process's, KB per second
}

var (
	netMu   sync.Mutex
	netLast *netSample
	netOn   bool // netLoop runs: the board shows network
)

func netLatest() *netSample {
	netMu.Lock()
	defer netMu.Unlock()
	return netLast
}

// netShown is whether the board has network figures to show.
func netShown() bool {
	netMu.Lock()
	defer netMu.Unlock()
	return netOn
}

// netLoop samples until stop is closed.
func netLoop(stop chan struct{}) {
	if runtime.GOOS != "darwin" {
		return
	}
	if _, err := exec.LookPath("nettop"); err != nil {
		return
	}
	netMu.Lock()
	netOn = true
	netMu.Unlock()
	var prev map[int]int64
	var prevAt time.Time
	for {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		b, err := exec.CommandContext(ctx, "nettop", "-P", "-x", "-L", "1", "-J", "bytes_in,bytes_out").Output()
		cancel()
		if err == nil {
			cur, at := parseNettop(string(b)), time.Now()
			if prev != nil {
				s := netRates(prev, cur, at.Sub(prevAt).Seconds())
				s.at = at
				netMu.Lock()
				netLast = s
				netMu.Unlock()
			}
			prev, prevAt = cur, at
		}
		select {
		case <-stop:
			return
		case <-time.After(max(time.Second, usageEvery-time.Since(start))):
		}
		if quitting.Load() {
			return
		}
	}
}

// parseNettop reads one report's lines, "name.pid,bytes_in,bytes_out,", into bytes in and out by pid. A name can
// hold dots and commas, so the pid is after the last dot of what comes before the last two numbers.
func parseNettop(s string) map[int]int64 {
	out := map[int]int64{}
	for _, l := range strings.Split(s, "\n") {
		f := strings.Split(strings.TrimSuffix(strings.TrimSpace(l), ","), ",")
		if len(f) < 3 {
			continue
		}
		in, e1 := strconv.ParseInt(f[len(f)-2], 10, 64)
		o, e2 := strconv.ParseInt(f[len(f)-1], 10, 64)
		name := strings.Join(f[:len(f)-2], ",")
		dot := strings.LastIndexByte(name, '.')
		if e1 != nil || e2 != nil || dot < 0 {
			continue
		}
		if pid, err := strconv.Atoi(name[dot+1:]); err == nil && pid > 0 {
			out[pid] += in + o
		}
	}
	return out
}

// netRates turns two reports secs apart into each process's KB per second. A process new in cur sent all its bytes
// since prev; one whose count went down was restarted under the same pid and counts from zero.
func netRates(prev, cur map[int]int64, secs float64) *netSample {
	s := &netSample{kbs: map[int]float64{}}
	if secs <= 0 {
		return s
	}
	for pid, b := range cur {
		d := b
		if was, ok := prev[pid]; ok && b >= was {
			d = b - was
		}
		if d > 0 {
			r := float64(d) / 1024 / secs
			s.kbs[pid] = r
			s.total += r
		}
	}
	return s
}
