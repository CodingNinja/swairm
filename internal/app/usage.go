package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// The header's machine meter: every usageEvery the daemon takes one snapshot of the machine's processes, measured
// as Activity Monitor measures them (hoststat.go), and records the whole machine's CPU and memory, each
// repository's share and every repository's together. A repository's share is its live
// agents, everything they started and its running jobs, then every other program working inside its folder with
// what that started: the owner's own sessions and terminals, editor helpers, a build a hook left running, a
// browser a test left behind. The agents' and jobs' process trees alone left those out (a process whose parent
// has ended is in no tree), and a busy project's share read at a fraction of what it used.
// Both come from the same snapshot, so a project's line never rises above the machine's. The last usageKeep
// samples are kept in memory: a restarted daemon starts a fresh chart. The latest sample also keeps what makes up
// each share, one row per agent, job or program, each process counted once, so the rows add up to the share the
// header shows. An agent's row is everything it runs: its processes, and the jobs it started for its ticket, which
// run detached and so are in no agent's tree; a job whose agent has gone has a row of its own.

type usageSample struct {
	SysCPU int               // the machine's CPU in use, percent of one core (1000 is ten busy cores)
	SysMB  int               // memory in use: app memory, wired and compressed, as Activity Monitor counts it
	SysNet int               // every process's network in and out, KB per second
	Repo   map[string][3]int // by repository name, and allRepos for every one: CPU (percent of one core), MB, KB/s
}

// usageRoot is one agent, running job or program whose processes count towards its repository's share.
type usageRoot struct {
	Pid             int
	Kind, Name, For string // agent, job or program; its name; an agent's ticket or role, a job's owner, the ticket whose worktree a program works in
}

// usagePart is one row of what makes up a share: a root and everything under it not already counted. A program
// running several times is one row.
type usagePart struct {
	Repo  string `json:"repo,omitempty"` // under All projects
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	For   string `json:"for,omitempty"`
	CPU   int    `json:"cpu"` // percent of one core
	MB    int    `json:"mb"`
	Net   int    `json:"net,omitempty"` // KB per second in and out
	Procs int    `json:"procs"`
	Jobs  int    `json:"jobs,omitempty"` // an agent's: the detached jobs counted in its row
}

var (
	usageMu    sync.Mutex
	usageHist  []usageSample
	usageParts map[string][]usagePart // the latest sample's rows, by repository name and allRepos
	usageFoot  bool                   // the latest sample's memory is footprints, as Activity Monitor counts it
)

// usageLoop samples until stop is closed.
func usageLoop(stop chan struct{}) {
	for {
		sampleUsage()
		select {
		case <-stop:
			return
		case <-time.After(usageEvery):
		}
		if quitting.Load() {
			return
		}
	}
}

func sampleUsage() {
	p := machineProcs(time.Time{})
	if p == nil {
		return
	}
	roots := map[string][]usageRoot{}
	dirs, alias := map[string]string{}, map[string]string{}
	for dir, name := range registeredRepos() {
		r, err := openRepoQuiet(dir)
		if err != nil {
			continue
		}
		roots[name] = r.usageRoots()
		dirs[dir], dirs[r.Main] = name, name
		if real, err := filepath.EvalSymlinks(r.Main); err == nil {
			dirs[real] = name
		}
		// The agent's program may run under another name than the one it is started by (a link to a file named
		// after its version): the owner's own session of it is listed by the name they know.
		if exe, err := exec.LookPath(r.Cfg.Agent); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				alias[filepath.Base(real)] = filepath.Base(r.Cfg.Agent)
			}
		}
	}
	for name, rs := range programRoots(p, readDirs(p), dirs, alias) {
		roots[name] = append(roots[name], rs...)
	}
	recordUsage(p, systemMemUsedMB(), roots)
}

// procDir is where one process works and the name it runs under.
type procDir struct{ Dir, Name string }

// readDirs is each of this user's processes with its working directory; nil where that cannot be read. On macOS
// it is one lsof call, told not to touch the directories themselves (-b): it asks the kernel where each process
// is, so a folder macOS protects raises no privacy prompt and a dead network mount cannot hold it up.
func readDirs(p *procTable) map[int]procDir {
	switch runtime.GOOS {
	case "darwin":
		lsof, err := exec.LookPath("lsof")
		if err != nil {
			lsof = "/usr/sbin/lsof"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b, _ := exec.CommandContext(ctx, lsof, "-w", "-b", "+c", "0", "-a", "-d", "cwd", "-Fpcn").Output()
		return parseLsofDirs(string(b))
	case "linux":
		out := map[int]procDir{}
		for pid := range p.cpu {
			if d, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
				out[pid] = procDir{d, strings.TrimSpace(readFile(fmt.Sprintf("/proc/%d/comm", pid)))}
			}
		}
		return out
	}
	return nil
}

// parseLsofDirs reads lsof -Fpcn: for each process a p line (its pid), a c line (its name) and an n line (the
// directory).
func parseLsofDirs(out string) map[int]procDir {
	dirs := map[int]procDir{}
	var pid int
	var name string
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "p"):
			pid, name = 0, ""
			fmt.Sscan(l[1:], &pid)
		case strings.HasPrefix(l, "c"):
			name = l[1:]
		case strings.HasPrefix(l, "n/") && pid > 1:
			dirs[pid] = procDir{l[1:], name}
		}
	}
	return dirs
}

// programRoots are the processes working inside a repository's folder that no other process there started, as
// roots of kind program, by repository name. dirs is each repository's folder with its name; a process belongs
// to the deepest folder that holds its directory. A program in a ticket's worktree is listed for that ticket.
// alias renames a program its owner knows by another name.
func programRoots(p *procTable, at map[int]procDir, dirs, alias map[string]string) map[string][]usageRoot {
	type place struct{ repo, dir string }
	where := map[int]place{}
	for pid, d := range at {
		var in place
		for dir, name := range dirs {
			if (d.Dir == dir || strings.HasPrefix(d.Dir, dir+"/")) && len(dir) > len(in.dir) {
				in = place{name, dir}
			}
		}
		if _, running := p.cpu[pid]; running && in.repo != "" {
			where[pid] = in
		}
	}
	out := map[string][]usageRoot{}
	for _, pid := range slices.Sorted(maps.Keys(where)) {
		in, top := where[pid], true
		for q, n := p.parent[pid], 0; q > 1 && n < 1000 && top; q, n = p.parent[q], n+1 {
			top = where[q].repo != in.repo
		}
		if !top {
			continue // counted under the process that started it
		}
		var ticket string
		if rest, ok := strings.CutPrefix(at[pid].Dir, in.dir+"/.worktrees/"); ok { // WorktreePath
			ticket, _, _ = strings.Cut(rest, "/")
		}
		name := at[pid].Name
		out[in.repo] = append(out[in.repo], usageRoot{pid, "program", cmp.Or(alias[name], name, "?"), ticket})
	}
	return out
}

// usageRows adds roots up into the rows of one share. A row is a root's kind, name and what it is for, so a
// program running several times is one row. The share is the sum of its rows as they are shown.
type usageRows struct {
	at           map[usagePart]int
	rows         []usagePart
	cpu, kb, net []float64
}

func (u *usageRows) add(repo string, rt usageRoot, cpu, kb, net float64, procs, jobs int) {
	k := usagePart{Repo: repo, Kind: rt.Kind, Name: rt.Name, For: rt.For}
	i, ok := u.at[k]
	if !ok {
		if u.at == nil {
			u.at = map[usagePart]int{}
		}
		i, u.at[k] = len(u.rows), len(u.rows)
		u.rows, u.cpu, u.kb, u.net = append(u.rows, k), append(u.cpu, 0), append(u.kb, 0), append(u.net, 0)
	}
	u.cpu[i], u.kb[i], u.net[i] = u.cpu[i]+cpu, u.kb[i]+kb, u.net[i]+net
	u.rows[i].Procs, u.rows[i].Jobs = u.rows[i].Procs+procs, u.rows[i].Jobs+jobs
}

func (u *usageRows) sum() (rows []usagePart, cpu, mb, kbs int) {
	for i := range u.rows {
		u.rows[i].CPU, u.rows[i].MB, u.rows[i].Net = int(u.cpu[i]+.5), int(u.kb[i]/1024+.5), int(u.net[i]+.5)
		cpu, mb, kbs = cpu+u.rows[i].CPU, mb+u.rows[i].MB, kbs+u.rows[i].Net
	}
	return u.rows, cpu, mb, kbs
}

// recordUsage adds one sample: roots are each repository's agents, jobs and programs, whose descendants count
// too. Agents come first, so a job an agent started counts in the agent's row, and programs last, so one an
// agent or a job started counts there. A detached job counts in the row of the agent working for the same ticket
// or role. The machine's CPU is the kernel's figure, or every process's where that is not known, and never less
// than every process's.
func recordUsage(p *procTable, sysMB int, roots map[string][]usageRoot) {
	s := usageSample{SysMB: sysMB, Repo: map[string][3]int{}}
	var procs, net float64
	for _, c := range p.cpu {
		procs += c
	}
	for _, n := range p.net {
		net += n
	}
	s.SysNet = int(net + .5)
	s.SysCPU = int(max(p.busy, procs) + .5)
	if sysMB <= 0 { // where it cannot be read, every process's memory stands in
		var kb float64
		for _, r := range p.kb {
			kb += r
		}
		s.SysMB = int(kb / 1024)
	}
	parts := map[string][]usagePart{}
	everyone := map[int]bool{} // under All projects a process counts once, in the first repository by name that has it
	var all usageRows
	for _, name := range slices.Sorted(maps.Keys(roots)) {
		mine := map[int]bool{}
		var rows usageRows
		agent := map[string]usageRoot{} // by the ticket or role it works for
		for _, rt := range roots[name] {
			if _, ok := agent[rt.For]; rt.Kind == "agent" && rt.For != "" && !ok {
				agent[rt.For] = rt
			}
		}
		for _, rt := range roots[name] {
			row, jobs := rt, 0
			if a, ok := agent[rt.For]; ok && rt.Kind == "job" {
				row, jobs = a, 1
			}
			c, k, nt, n, ok := p.tree(mine, rt.Pid)
			if !ok {
				continue
			}
			rows.add("", row, c, k, nt, n, jobs)
			if c, k, nt, n, ok := p.tree(everyone, rt.Pid); ok {
				all.add(name, row, c, k, nt, n, jobs)
			}
		}
		rs, cpu, mb, kbs := rows.sum()
		s.Repo[name], parts[name] = [3]int{cpu, mb, kbs}, rs
	}
	rs, cpu, mb, kbs := all.sum()
	s.Repo[allRepos], parts[allRepos] = [3]int{cpu, mb, kbs}, rs
	usageMu.Lock()
	usageHist = append(usageHist, s)[max(0, len(usageHist)+1-usageKeep):]
	usageParts, usageFoot = parts, p.foot
	usageMu.Unlock()
}

// usageRoots are the repository's live agents, then its running jobs. sampleUsage adds its programs.
func (r *Repo) usageRoots() []usageRoot {
	var out []usageRoot
	for _, a := range r.runningAgents() {
		out = append(out, usageRoot{a.Pid, "agent", a.Name, cmp.Or(a.Ticket, a.Role)})
	}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && j.running() {
			out = append(out, usageRoot{j.Pid, "job", j.Name, j.Owner})
		}
	}
	return out
}

// usageView is what GET /api/usage sends: the samples, oldest first, as percents of the machine, and the latest
// in cores and MB for the tooltip.
type usageView struct {
	Every  int         `json:"every"` // seconds between samples
	Cores  int         `json:"cores"`
	MemMB  int         `json:"mem_mb"`
	SysCPU []int       `json:"sys_cpu"` // percent of every core
	CPU    []int       `json:"cpu"`     // the repository's (or every repository's) share, same scale
	SysMem []int       `json:"sys_mem"` // percent of physical memory
	Mem    []int       `json:"mem"`
	Now    [4]int      `json:"now"`              // the latest: machine CPU and the share (percent of one core), machine MB and the share's
	NetOn  bool        `json:"net_on,omitempty"` // network is measured: SysNet and Net hold KB per second
	SysNet []int       `json:"sys_net"`
	Net    []int       `json:"net"`
	Parts  []usagePart `json:"parts"`               // what makes up the latest share
	Quota  *planQuota  `json:"quota,omitempty"`     // the Claude plan's limits (quota.go)
	Foot   bool        `json:"footprint,omitempty"` // memory is footprints, as Activity Monitor counts it, not resident memory
}

func usageFor(repo string) usageView {
	v := usageView{Every: int(usageEvery / time.Second), Cores: runtime.NumCPU(), MemMB: machineMemMB(),
		SysCPU: []int{}, CPU: []int{}, SysMem: []int{}, Mem: []int{}, SysNet: []int{}, Net: []int{}, Parts: []usagePart{},
		NetOn: netShown()}
	pct := func(n, of int) int {
		if of <= 0 {
			return 0
		}
		return min(100, (100*n+of/2)/of)
	}
	usageMu.Lock()
	defer usageMu.Unlock()
	for _, s := range usageHist {
		mine := s.Repo[repo]
		v.SysCPU = append(v.SysCPU, pct(s.SysCPU, 100*v.Cores))
		v.CPU = append(v.CPU, pct(min(mine[0], s.SysCPU), 100*v.Cores))
		v.SysMem = append(v.SysMem, pct(s.SysMB, v.MemMB))
		v.Mem = append(v.Mem, pct(min(mine[1], max(s.SysMB, mine[1])), v.MemMB))
		v.Now = [4]int{s.SysCPU, min(mine[0], s.SysCPU), s.SysMB, mine[1]}
		v.SysNet, v.Net = append(v.SysNet, max(s.SysNet, mine[2])), append(v.Net, mine[2])
	}
	v.Parts, v.Foot = append(v.Parts, usageParts[repo]...), usageFoot
	v.Quota = quotaView()
	return v
}

func serveUsage(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(usageFor(req.URL.Query().Get("repo")))
}

// systemMemUsedMB is the memory in use; 0 where it cannot be read.
func systemMemUsedMB() int {
	switch runtime.GOOS {
	case "darwin":
		b, _ := exec.Command("vm_stat").Output()
		return vmStatUsedMB(string(b))
	case "linux":
		var total, avail int
		for _, l := range strings.Split(readFile("/proc/meminfo"), "\n") {
			if v, ok := strings.CutPrefix(l, "MemTotal:"); ok {
				fmt.Sscan(v, &total)
			} else if v, ok := strings.CutPrefix(l, "MemAvailable:"); ok {
				fmt.Sscan(v, &avail)
			}
		}
		return (total - avail) / 1024
	}
	return 0
}

// vmStatUsedMB reads vm_stat's output as Activity Monitor's "Memory Used": app memory (anonymous pages less the
// purgeable ones), wired, and what the compressor occupies.
func vmStatUsedMB(out string) int {
	page, n := 4096, map[string]int{}
	for _, l := range strings.Split(out, "\n") {
		if i := strings.Index(l, "page size of "); i >= 0 {
			fmt.Sscan(l[i+len("page size of "):], &page)
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		var x int
		if _, err := fmt.Sscan(strings.TrimSuffix(strings.TrimSpace(v), "."), &x); err == nil {
			n[strings.Trim(k, `"`)] = x
		}
	}
	pages := n["Anonymous pages"] - n["Pages purgeable"] + n["Pages wired down"] + n["Pages occupied by compressor"]
	if pages <= 0 {
		return 0
	}
	return int(int64(pages) * int64(page) >> 20)
}
