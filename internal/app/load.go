package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// The machine's load decides three things. Builders keep starting on a busy machine: an agent is light, and its
// work is what costs. Heavy jobs (native builds, test suites) are what wait: one always may run, another starts only
// while the 1-minute load is below the core count and the last one started a minute ago, so the load can show what
// it added. Eight lanes beside another repository's swarm once ran at load 40 to 82 on 10 cores, every heavy job
// stretched, and landings fell from 10 an hour to 1; and a pool of five heavy slots let five suites run at once,
// each using every core. Above the core count, at most one new builder a minute. And `run --quiet` (perf tests,
// benchmarks) runs only on a quiet machine.

// heavyRamp: while a heavy job runs, the next one starts no sooner than this after the last one took its slot.
var heavyRamp = time.Minute

type loadAvg struct {
	L1, L5 float64
	Cores  int
}

var (
	loadMu   sync.Mutex
	loadAt   time.Time
	loadLast loadAvg
	loadOK   bool
)

// machineLoad reads the load averages (cached 10 seconds: the daemon asks every second). ok is false where they
// cannot be read (Windows): the machine then never counts as busy. SWAIRM_LOAD="l1 l5" sets them (tests).
func machineLoad() (loadAvg, bool) {
	if s := os.Getenv("SWAIRM_LOAD"); s != "" {
		var l loadAvg
		fmt.Sscan(s, &l.L1, &l.L5)
		l.Cores = runtime.NumCPU()
		return l, true
	}
	loadMu.Lock()
	defer loadMu.Unlock()
	if time.Since(loadAt) < 10*time.Second {
		return loadLast, loadOK
	}
	loadAt = time.Now()
	var raw string
	switch runtime.GOOS {
	case "darwin", "freebsd":
		b, _ := exec.Command("sysctl", "-n", "vm.loadavg").Output() // "{ 70.14 77.71 76.00 }"
		raw = strings.Trim(strings.TrimSpace(string(b)), "{} ")
	case "linux":
		raw = readFile("/proc/loadavg")
	}
	var l loadAvg
	n, _ := fmt.Sscan(raw, &l.L1, &l.L5)
	l.Cores = runtime.NumCPU()
	loadLast, loadOK = l, n == 2
	return loadLast, loadOK
}

func (l loadAvg) String() string { return fmt.Sprintf("load %.0f on %d cores", l.L5, l.Cores) }

// builderHold says why no new builder may start now ("" when one may): above the core count, one a minute.
func (s *supervisor) builderHold() string {
	if l, ok := machineLoad(); ok && l.L1 >= float64(l.Cores) && time.Since(s.lastBuilder) < time.Minute {
		return fmt.Sprintf("load %.0f on %d cores: one new builder a minute", l.L1, l.Cores)
	}
	return ""
}

// heavyHold says why a waiting heavy job may not take a free slot now ("" when it may). inUse heavy jobs run on
// the machine; newest is when the last of them took its slot. With none running, one always may.
func heavyHold(inUse int, newest time.Time) string {
	if inUse == 0 {
		return ""
	}
	if l, ok := machineLoad(); ok && l.L1 >= float64(l.Cores) {
		return fmt.Sprintf("the machine is busy (1-minute load %.0f on %d cores): another heavy job starts below %d", l.L1, l.Cores, l.Cores)
	}
	if since := time.Since(newest); since < heavyRamp {
		return fmt.Sprintf("one new heavy job a minute while another runs (next in %ds)", int((heavyRamp-since).Seconds())+1)
	}
	return ""
}

// busyNote is what status and the board say while heavy jobs wait for the machine's load ("" when none do).
func busyNote() string {
	l, ok := machineLoad()
	if !ok || l.L1 < float64(l.Cores) {
		return ""
	}
	held, queued := heavyUse()
	if len(held) == 0 || len(queued) == 0 {
		return ""
	}
	return fmt.Sprintf("load %.0f on %d cores, one at a time until it is below %d", l.L1, l.Cores, l.Cores)
}

// heavyUse lists who holds the machine's heavy slots now, by repository ("repo-a 4, repo-b 1").
func heavyUse() (held []slotInfo, queued []slotInfo) {
	dir := filepath.Join(machineHome(), "slots")
	withLock(filepath.Join(dir, "queue.lock"), func() error {
		for i := 0; ; i++ {
			f := filepath.Join(dir, fmt.Sprintf("slot-%d", i))
			if !fileExists(f) {
				break
			}
			if l, ok := tryLock(f); ok {
				l.Close()
				continue
			}
			var h slotInfo
			readJSON(f+".json", &h)
			held = append(held, h)
		}
		return nil
	})
	for _, f := range listJSON(filepath.Join(dir, "queue")) {
		var w slotInfo
		if readJSON(f, &w) == nil && alive(w.Pid) {
			queued = append(queued, w)
		}
	}
	sort.Slice(held, func(i, j int) bool { return held[i].Since.Before(held[j].Since) })
	sort.Slice(queued, func(i, j int) bool { return queued[i].Since.Before(queued[j].Since) })
	return held, queued
}

func byRepo(ss []slotInfo) string {
	n := map[string]int{}
	for _, s := range ss {
		n[s.Repo]++
	}
	var out []string
	for r, c := range n {
		out = append(out, fmt.Sprintf("%s %d", r, c))
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// quietMachine: the 1-minute load is below the core count. why says what makes it busy otherwise.
func quietMachine() (bool, string) {
	l, ok := machineLoad()
	if !ok || l.L1 < float64(l.Cores) {
		return true, ""
	}
	why := fmt.Sprintf("1-minute load %.1f on %d cores", l.L1, l.Cores)
	if held, _ := heavyUse(); len(held) > 0 {
		why += "; heavy jobs: " + byRepo(held)
	}
	return false, why
}

// boardJob is one running job as jobs and the board show it.
type boardJob struct {
	Name    string    `json:"name"`
	Owner   string    `json:"owner,omitempty"`
	Started time.Time `json:"started"`
	Heavy   bool      `json:"heavy,omitempty"`
	Slot    time.Time `json:"slot,omitzero"`    // when it took its heavy slot
	Queued  string    `json:"queued,omitempty"` // while it waits for one
	Cmd     string    `json:"cmd"`
}

// boardJobs lists this repository's running jobs, oldest first, with their heavy slots.
func (r *Repo) boardJobs() []boardJob {
	var out []boardJob
	var held []slotInfo
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) != nil || !j.running() {
			continue
		}
		if held == nil && j.Heavy {
			held, _ = heavyUse()
		}
		b := boardJob{Name: j.Name, Owner: j.Owner, Started: j.Started, Heavy: j.Heavy, Queued: j.Queued, Cmd: strings.Join(j.Argv, " ")}
		if len(j.Argv) == 3 && j.Argv[0] == "bash" {
			b.Cmd = j.Argv[2]
		}
		for _, h := range held {
			if h.Repo == r.Name() && h.Job == j.Name {
				b.Slot, b.Queued = h.Since, ""
			}
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Started.Before(out[k].Started) })
	return out
}

// cmdJobs lists this repository's running jobs, then who holds and waits for the machine's heavy slots.
func cmdJobs(e *Env, r *Repo) int {
	mine := r.boardJobs()
	held, queued := heavyUse()
	e.say("JOBS %s: %d running", r.Name(), len(mine))
	for _, j := range mine {
		how := ""
		if !j.Slot.IsZero() {
			how = " · heavy slot " + ago(time.Since(j.Slot))
		} else if j.Queued != "" {
			how = " · waiting for a heavy slot: " + j.Queued
		}
		e.say("%s %s %s%s · %s", j.Name, orDash(j.Owner), ago(time.Since(j.Started)), how, trim(oneLine(j.Cmd, 200), 100))
	}
	line := func(ss []slotInfo) string {
		var out []string
		for _, s := range ss {
			out = append(out, fmt.Sprintf("%s %s %s", s.Repo, s.Job, ago(time.Since(s.Since))))
		}
		return orNone(out)
	}
	e.say("HEAVY %d held: %s", len(held), line(held))
	if len(queued) > 0 {
		e.say("QUEUED %d: %s", len(queued), line(queued))
	}
	if l, ok := machineLoad(); ok {
		busy := ""
		if busyNote() != "" {
			busy = " · BUSY heavy jobs wait"
		}
		e.say("LOAD %.1f %.1f on %d cores%s", l.L1, l.L5, l.Cores, busy)
	}
	return 0
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
