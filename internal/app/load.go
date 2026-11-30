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

// The machine's load decides one thing: `run --quiet` (perf tests, benchmarks) runs only on a quiet machine.
// Builders and heavy jobs do not look at it. An agent editing files is light; heavy jobs are what cost, and at most
// heavySlots of them run on the machine at once.

// heavySlots: heavy jobs (native builds, test suites) that may run on the machine at once, across every repository.
// Each uses every core: a pool of five once let two repositories' suites and builds run together at load 46, then
// 780, on 10 cores.
const heavySlots = 3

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

// heavyUse lists who holds the machine's heavy slots now, by repository ("repo-a 2, repo-b 1").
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
		e.say("LOAD %.1f %.1f on %d cores", l.L1, l.L5, l.Cores)
	}
	return 0
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// groupUsage is the CPU (percent of one core) and resident memory (MB) of each process group: an agent runs in its
// own session, so its group holds everything it started (tests, builds). One ps call; nil where ps cannot run.
func groupUsage() map[int][2]int {
	b, err := exec.Command("ps", "-A", "-o", "pgid=,pcpu=,rss=").Output()
	if err != nil {
		return nil
	}
	sum := map[int][2]float64{}
	for _, l := range strings.Split(string(b), "\n") {
		var g int
		var cpu, rss float64
		if n, _ := fmt.Sscan(l, &g, &cpu, &rss); n == 3 {
			u := sum[g]
			sum[g] = [2]float64{u[0] + cpu, u[1] + rss}
		}
	}
	out := make(map[int][2]int, len(sum))
	for g, u := range sum {
		out[g] = [2]int{int(u[0] + .5), int(u[1]/1024 + .5)}
	}
	return out
}
