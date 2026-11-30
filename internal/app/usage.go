package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The header's machine meter: every usageEvery the daemon takes one ps snapshot and records the whole machine's
// CPU and memory, each repository's share (its live agents, everything they started, and its running jobs) and
// swairm's share across every repository. Both come from the same snapshot, so a project's line never rises above
// the machine's. The last usageKeep samples are kept in memory: a restarted daemon starts a fresh chart.

type usageSample struct {
	SysCPU int               // every process's CPU, percent of one core (1000 is ten busy cores)
	SysMB  int               // memory in use: app memory, wired and compressed, as Activity Monitor counts it
	Repo   map[string][2]int // by repository name, and allRepos for every one: CPU (percent of one core), MB
}

var (
	usageMu   sync.Mutex
	usageHist []usageSample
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
	p := readProcs()
	if p == nil {
		return
	}
	roots := map[string][]int{}
	for dir, name := range registeredRepos() {
		if r, err := openRepoQuiet(dir); err == nil {
			roots[name] = r.usageRoots()
		}
	}
	recordUsage(p, systemMemUsedMB(), roots)
}

// recordUsage adds one sample: roots are each repository's processes, whose descendants count too.
func recordUsage(p *procTable, sysMB int, roots map[string][]int) {
	s := usageSample{SysMB: sysMB, Repo: map[string][2]int{}}
	for _, c := range p.cpu {
		s.SysCPU += int(c + .5)
	}
	if sysMB <= 0 { // where it cannot be read, every process's resident memory stands in
		var kb float64
		for _, r := range p.rss {
			kb += r
		}
		s.SysMB = int(kb / 1024)
	}
	var all []int
	for name, rs := range roots {
		cpu, mb, _ := p.usage(rs...)
		s.Repo[name] = [2]int{cpu, mb}
		all = append(all, rs...)
	}
	cpu, mb, _ := p.usage(all...)
	s.Repo[allRepos] = [2]int{cpu, mb}
	usageMu.Lock()
	usageHist = append(usageHist, s)[max(0, len(usageHist)+1-usageKeep):]
	usageMu.Unlock()
}

// usageRoots are the pids of the repository's live agents and running jobs.
func (r *Repo) usageRoots() []int {
	var out []int
	for _, a := range r.runningAgents() {
		out = append(out, a.Pid)
	}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && j.running() {
			out = append(out, j.Pid)
		}
	}
	return out
}

// usageView is what GET /api/usage sends: the samples, oldest first, as percents of the machine, and the latest
// in cores and MB for the tooltip.
type usageView struct {
	Every  int    `json:"every"` // seconds between samples
	Cores  int    `json:"cores"`
	MemMB  int    `json:"mem_mb"`
	SysCPU []int  `json:"sys_cpu"` // percent of every core
	CPU    []int  `json:"cpu"`     // the repository's (or every repository's) share, same scale
	SysMem []int  `json:"sys_mem"` // percent of physical memory
	Mem    []int  `json:"mem"`
	Now    [4]int `json:"now"` // the latest: machine CPU and the share (percent of one core), machine MB and the share's
}

func usageFor(repo string) usageView {
	v := usageView{Every: int(usageEvery / time.Second), Cores: runtime.NumCPU(), MemMB: machineMemMB(),
		SysCPU: []int{}, CPU: []int{}, SysMem: []int{}, Mem: []int{}}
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
	}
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
