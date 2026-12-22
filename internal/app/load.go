package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The machine's load decides one thing: `run --quiet` (perf tests, benchmarks) runs only on a quiet machine.
// Builders and heavy jobs do not look at it. An agent editing files is light; heavy jobs are what cost, and at most
// heavySlots of them run on the machine at once.

// heavySlots: heavy jobs (native builds, test suites) that may run on the machine at once, across every repository,
// unless the machine's config.json sets heavy_slots.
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

// heavyUse lists who holds and who waits for the heavy slots in dir now: the machine's folder, or a repository's
// own (slotPool).
func heavyUse(dir string) (held []slotInfo, queued []slotInfo) {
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

// heavyEverywhere is heavyUse over the machine's slots and every repository's own.
func heavyEverywhere() (held []slotInfo, queued []slotInfo) {
	dirs, _ := filepath.Glob(filepath.Join(machineSlots(), "own", "*"))
	for _, dir := range append([]string{machineSlots()}, dirs...) {
		h, q := heavyUse(dir)
		held, queued = append(held, h...), append(queued, q...)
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
	if held, _ := heavyEverywhere(); len(held) > 0 {
		why += "; heavy jobs: " + byRepo(held)
	}
	return false, why
}

// boardJob is one running job as jobs and the board show it.
type boardJob struct {
	Name    string    `json:"name"`
	Repo    string    `json:"repo,omitempty"` // its repository, where more than one is listed
	Owner   string    `json:"owner,omitempty"`
	Started time.Time `json:"started"`
	Heavy   bool      `json:"heavy,omitempty"`
	Slot    time.Time `json:"slot,omitzero"`    // when it took its heavy slot
	Queued  string    `json:"queued,omitempty"` // while it waits for one
	Now     bool      `json:"now,omitempty"`    // the owner started it at once, without a heavy slot
	Cmd     string    `json:"cmd"`
	Desc    string    `json:"desc,omitempty"`    // what it is for, in markdown
	CPU     int       `json:"cpu,omitempty"`     // percent of one core: the job's process and everything under it
	Mem     int       `json:"mem,omitempty"`     // their resident memory in MB; 0 where it cannot be read
	Net     int       `json:"net,omitempty"`     // their network in and out so far, KB (netTotal)
	Output  time.Time `json:"output,omitzero"`   // when its log last grew
	Type    string    `json:"type"`              // daemon or oneshot (Job.kind, or a name stuck.servers matches)
	Waiters []string  `json:"waiters,omitempty"` // who waits on it now (wait job:<name>)
}

// boardJobs lists this repository's running jobs, oldest first, with their heavy slots, CPU and memory.
func (r *Repo) boardJobs() []boardJob {
	var out []boardJob
	var held []slotInfo
	waiters := map[string][]string{}
	for _, w := range r.countingWaits() {
		for _, c := range w.Conds {
			if n, ok := strings.CutPrefix(c, "job:"); ok && !slices.Contains(waiters[n], w.Who) {
				waiters[n] = append(waiters[n], w.Who)
			}
		}
	}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) != nil || !j.running() {
			continue
		}
		if held == nil && j.Heavy {
			dir, _ := slotPool(r)
			held, _ = heavyUse(dir)
		}
		b := boardJob{Name: j.Name, Owner: j.Owner, Started: j.Started, Heavy: j.Heavy, Queued: j.Queued, Now: j.Now, Cmd: strings.Join(j.Argv, " "), Desc: j.Desc}
		if len(j.Argv) == 3 && j.Argv[0] == "bash" {
			b.Cmd = j.Argv[2]
		}
		b.Type, b.Waiters = j.kind(), waiters[j.Name]
		if r.daemon(j) {
			b.Type = jobDaemon
		}
		for _, h := range held {
			if h.Repo == r.Name() && h.Job == j.Name {
				b.Slot, b.Queued = h.Since, ""
			}
		}
		p := machineProcs(j.Started)
		b.CPU, b.Mem, _, _ = p.usage(j.Pid)
		b.Net, _ = p.netTotal(fmt.Sprintf("job:%s/%s@%d", r.Name(), j.Name, j.Started.Unix()), j.Pid)
		if st, err := os.Stat(j.Log); err == nil {
			b.Output = st.ModTime()
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Started.Before(out[k].Started) })
	return out
}

// machineJobs lists the running jobs of every registered repository, each with its repository's name, by
// repository and then oldest first.
func machineJobs() []boardJob {
	repos := registeredRepos()
	var dirs []string
	for dir := range repos {
		dirs = append(dirs, dir)
	}
	sort.Slice(dirs, func(i, k int) bool { return repos[dirs[i]] < repos[dirs[k]] })
	var out []boardJob
	for _, dir := range dirs {
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		r, err := openRepo(dir)
		if err != nil {
			continue
		}
		for _, j := range r.boardJobs() {
			j.Repo = repos[dir]
			out = append(out, j)
		}
	}
	return out
}

// line is a job in one line: its name ("repo/name" where repositories are mixed), owner, how long it has run, its
// CPU and memory, its heavy slot and its command.
func (j boardJob) line() string {
	name := j.Name
	if j.Repo != "" {
		name = j.Repo + "/" + name
	}
	s := fmt.Sprintf("%s %s %s", name, orDash(j.Owner), ago(time.Since(j.Started)))
	if j.Mem > 0 {
		s += fmt.Sprintf(" · cpu %d%% · %d MB", j.CPU, j.Mem)
	}
	if !j.Slot.IsZero() {
		s += " · heavy slot " + ago(time.Since(j.Slot))
	} else if j.Now {
		s += " · started now by the owner, without a heavy slot"
	} else if j.Queued != "" {
		s += " · waiting for a heavy slot: " + j.Queued + " (the owner can start it now: swairm run --now " + j.Name + ")"
	}
	return s + " · " + trim(oneLine(j.Cmd, 200), 100)
}

// cmdJobs lists this repository's running jobs (--all: every repository's on this machine) with how long each has
// run and its CPU and memory, then who holds and waits for the machine's heavy slots.
func cmdJobs(e *Env, r *Repo, args []string) int {
	all := len(args) == 1 && args[0] == "--all"
	if len(args) > 0 && !all {
		return e.usage("jobs [--all]   (--all: every repository on this machine)")
	}
	mine, where := r.boardJobs(), r.Name()
	if all {
		mine, where = machineJobs(), "all repositories"
	}
	dir, _ := slotPool(r)
	held, queued := heavyUse(dir)
	if all {
		held, queued = heavyEverywhere()
	}
	e.say("JOBS %s: %d running", where, len(mine))
	for _, j := range mine {
		e.say("%s", j.line())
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

// procTable is one ps snapshot: every process with its parent, its process group, its CPU and its memory.
type procTable struct {
	cpu, kb map[int]float64 // percent of one core; kilobytes
	parent  map[int]int
	kids    map[int][]int   // by parent
	group   map[int][]int   // by process group
	time    map[int]float64 // CPU seconds used since it started, where ps was asked
	age     map[int]float64 // seconds since it started
	busy    float64         // the whole machine's CPU in use, percent of one core, from the kernel; 0 when unknown
	net     map[int]float64 // network in and out, KB per second, from nettop (netsample.go); nil where unknown
	netB    map[int]int64   // network in and out, bytes since each process's first socket (netTotal); nil where unknown
	foot    bool            // kb is each process's footprint, as Activity Monitor counts it, not its resident memory
	at      time.Time

	marksOnce sync.Once
	marks     map[int][]int // job pid -> the orphans that carry its mark (detach.go), read on first use
}

// psCols are the columns a snapshot reads; a command line, where one is wanted, comes after them.
const psCols = "pid=,ppid=,pgid=,pcpu=,rss=,time=,etime="

// readProcs takes the snapshot with one ps call and measures it (measure); nil where ps cannot run.
func readProcs() *procTable {
	b, err := exec.Command("ps", "-A", "-o", psCols).Output()
	if err != nil {
		return nil
	}
	return measure(parseProcs(string(b)), time.Now())
}

var (
	procsMu   sync.Mutex
	procsAt   time.Time
	procsLast *procTable
)

// machineProcs is one snapshot kept for 5 seconds: the board lists every repository's jobs each time it rebuilds.
// It is never one taken before since, which a job started at since would not be in.
func machineProcs(since time.Time) *procTable {
	procsMu.Lock()
	defer procsMu.Unlock()
	if time.Since(procsAt) >= 5*time.Second || procsAt.Before(since) {
		procsAt, procsLast = time.Now(), readProcs()
	}
	return procsLast
}

// machineState is the machine as the board's Jobs view shows it: its heavy slots, load and memory.
type machineState struct {
	Slots  int     `json:"slots"`         // heavy jobs that may run at once
	Own    bool    `json:"own,omitempty"` // they are the repository's own slots (heavy_own), not the machine's
	Held   int     `json:"held"`
	Queued int     `json:"queued,omitempty"`
	L1     float64 `json:"l1,omitempty"` // 1-minute load
	Cores  int     `json:"cores"`
	MemMB  int     `json:"mem_mb,omitempty"` // physical memory; 0 where it cannot be read
	Net    bool    `json:"net,omitempty"`    // network use is measured (netsample.go)
}

func machineNow() machineState { return slotsNow(nil) }

// slotsNow is the machine as r's board shows it: with the slots r's heavy jobs take, its own when it has some.
func slotsNow(r *Repo) machineState {
	dir, n := slotPool(r)
	held, queued := heavyUse(dir)
	m := machineState{Slots: n, Own: dir != machineSlots(), Held: len(held), Queued: len(queued), Cores: runtime.NumCPU(), MemMB: machineMemMB(), Net: netShown()}
	if l, ok := machineLoad(); ok {
		m.L1 = l.L1
	}
	return m
}

var (
	memOnce sync.Once
	memMB   int
)

// machineMemMB is the machine's physical memory, read once.
func machineMemMB() int {
	memOnce.Do(func() {
		switch runtime.GOOS {
		case "darwin":
			b, _ := exec.Command("sysctl", "-n", "hw.memsize").Output() // bytes
			var n int64
			fmt.Sscan(string(b), &n)
			memMB = int(n >> 20)
		case "linux":
			for _, l := range strings.Split(readFile("/proc/meminfo"), "\n") {
				if v, ok := strings.CutPrefix(l, "MemTotal:"); ok {
					var kb int
					fmt.Sscan(v, &kb)
					memMB = kb / 1024
				}
			}
		}
	})
	return memMB
}

// parseProcs reads ps lines of pid, ppid, pgid, %cpu and resident KB, then, where ps printed them, the CPU time
// and the time since the process started.
func parseProcs(out string) *procTable {
	p := &procTable{cpu: map[int]float64{}, kb: map[int]float64{}, parent: map[int]int{}, kids: map[int][]int{},
		group: map[int][]int{}, time: map[int]float64{}, age: map[int]float64{}}
	for _, l := range strings.Split(out, "\n") {
		var pid, ppid, pgid int
		var cpu, rss float64
		if n, _ := fmt.Sscan(l, &pid, &ppid, &pgid, &cpu, &rss); n == 5 {
			p.cpu[pid], p.kb[pid], p.parent[pid] = cpu, rss, ppid
			p.kids[ppid] = append(p.kids[ppid], pid)
			p.group[pgid] = append(p.group[pgid], pid)
			if f := strings.Fields(l); len(f) >= 7 {
				t, ok := psSecs(f[5])
				a, ok2 := psSecs(f[6])
				if ok && ok2 {
					p.time[pid], p.age[pid] = t, a
				}
			}
		}
	}
	return p
}

// psSecs reads a ps duration, [days-][hours:]minutes:seconds[.hundredths]: macOS prints CPU time as minutes and
// seconds (294:47.10), Linux with hours (01:02:03).
func psSecs(s string) (float64, bool) {
	var days float64
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, false
		}
		days, s = float64(n), rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var v float64
	for _, x := range parts {
		f, err := strconv.ParseFloat(x, 64)
		if err != nil || f < 0 {
			return 0, false
		}
		v = v*60 + f
	}
	return days*86400 + v, true
}

// usage is the CPU (percent of one core), memory (MB) and network (KB per second) of the roots and everything
// under them, each process once: every root's process group, all their descendants, and the runs a job detached
// from itself (detach.go). A process group alone is not enough: an agent's shell commands each run in a group of
// their own, and a swairm job is detached into its own session, so an agent's group held only the agent (a
// builder's card showed a few hundred MB beside its 3 GB build).
// ok is false when none of the roots is running.
func (p *procTable) usage(roots ...int) (cpu, mb, kbs int, ok bool) {
	if p == nil {
		return 0, 0, 0, false
	}
	seen := map[int]bool{}
	var c, r, n float64
	for _, root := range roots {
		rc, rr, rn, _, rok := p.tree(seen, root)
		c, r, n, ok = c+rc, r+rr, n+rn, ok || rok
	}
	return int(c + .5), int(r/1024 + .5), int(n + .5), ok
}

// tree adds up one root as usage does: its process group, every descendant and the runs it detached, each with
// everything under it, skipping what seen already holds
// and adding what it counts, so roots walked in turn with one seen count each process once. n is the processes
// counted; ok is false when none of them is running.
func (p *procTable) tree(seen map[int]bool, root int) (cpu, kb, net float64, n int, ok bool) {
	if root <= 1 {
		return
	}
	var walk func(pid int)
	walk = func(pid int) {
		if seen[pid] {
			return
		}
		seen[pid] = true
		if _, there := p.cpu[pid]; there {
			ok, n = true, n+1
			cpu, kb, net = cpu+p.cpu[pid], kb+p.kb[pid], net+p.net[pid]
		}
		for _, k := range p.kids[pid] {
			walk(k)
		}
	}
	walk(root)
	for _, m := range p.group[root] {
		walk(m)
	}
	for _, m := range p.detached(root) {
		walk(m)
	}
	return
}

// jobRoots are the pids of the repository's running jobs by owner (a ticket or a role).
func (r *Repo) jobRoots() map[string][]int {
	out := map[string][]int{}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && j.running() && j.Owner != "" {
			out[j.Owner] = append(out[j.Owner], j.Pid)
		}
	}
	return out
}

// machineLine is the machine's state in one line for whoever looks at stuck work: load, swap in use and, where the
// kernel says it (macOS), whether memory is short. A full swap with a high load is a machine that thrashes.
func machineLine() string {
	var parts []string
	if l, ok := machineLoad(); ok {
		parts = append(parts, fmt.Sprintf("load %.0f on %d cores", l.L1, l.Cores))
	}
	switch runtime.GOOS {
	case "darwin":
		b, _ := exec.Command("sysctl", "-n", "vm.swapusage").Output() // "total = 8192.00M  used = 6514.06M  free = ..."
		var total, used float64
		f := strings.Fields(string(b))
		for i := 0; i+2 < len(f); i++ {
			switch f[i] {
			case "total":
				fmt.Sscan(strings.TrimRight(f[i+2], "MG"), &total)
			case "used":
				fmt.Sscan(strings.TrimRight(f[i+2], "MG"), &used)
			}
		}
		if total > 0 {
			parts = append(parts, fmt.Sprintf("swap %.0f of %.0f MB used", used, total))
		}
		b, _ = exec.Command("sysctl", "-n", "kern.memorystatus_vm_pressure_level").Output()
		switch strings.TrimSpace(string(b)) {
		case "2":
			parts = append(parts, "memory pressure: warning")
		case "4":
			parts = append(parts, "memory pressure: critical")
		}
	case "linux":
		var total, free int
		for _, l := range strings.Split(readFile("/proc/meminfo"), "\n") {
			if v, ok := strings.CutPrefix(l, "SwapTotal:"); ok {
				fmt.Sscan(v, &total)
			} else if v, ok := strings.CutPrefix(l, "SwapFree:"); ok {
				fmt.Sscan(v, &free)
			}
		}
		if total > 0 {
			parts = append(parts, fmt.Sprintf("swap %d of %d MB used", (total-free)/1024, total/1024))
		}
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return strings.Join(parts, "; ")
}
