//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A pipeline's chained run: the starter puts it in a session of its own and exits, so its parent becomes pid 1.
func init() {
	switch os.Getenv("SWAIRM_DETACH_TEST_HELPER") {
	case "starter":
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "SWAIRM_DETACH_TEST_HELPER=run")
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			panic(err)
		}
		os.Exit(0)
	case "run":
		os.WriteFile(filepath.Join(os.Getenv("SWAIRM_DETACH_TEST_DIR"), "run.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// A heavy test sat at 0% CPU while the chained run it started with setsid did the work; the watcher called the job
// hung and its investigator tried to stop it. The run is the job's own: its CPU and memory count with the job.
func TestJobCountsTheRunItDetached(t *testing.T) {
	d := newRepo(t, "")
	w := building(t, d, "c1")
	dir := t.TempDir()
	script := "SWAIRM_DETACH_TEST_HELPER=starter SWAIRM_DETACH_TEST_DIR=" + dir + " " + os.Args[0] + "; sleep 30"
	out, c := sw(t, w, "", "run", "--bg", "--name", "chain", "--", script)
	must(t, "STARTED job:chain", out, c)
	defer sw(t, d, "", "run", "--stop", "chain")
	var run int
	for i := 0; i < 100 && run == 0; i++ {
		b, _ := os.ReadFile(filepath.Join(dir, "run.pid"))
		run, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		time.Sleep(50 * time.Millisecond)
	}
	if run == 0 {
		t.Fatal("the chained run never started")
	}
	defer syscall.Kill(run, syscall.SIGKILL)
	r, _ := openRepo(d)
	j, _ := r.job("chain")
	p := readProcs()
	if p.parent[run] != 1 {
		t.Skipf("the run's parent is %d, not 1 (a subreaper): not what this test is about", p.parent[run])
	}
	if got := p.detached(j.Pid); !slices.Contains(got, run) {
		t.Fatalf("the job (pid %d) does not own its detached run %d: %v", j.Pid, run, got)
	}
	seen := map[int]bool{}
	p.tree(seen, j.Pid)
	if !seen[run] {
		t.Fatalf("the job's usage leaves out its detached run %d", run)
	}
}

// Only orphans are read, each once while it runs, and a run that started before a job never counts with it: the
// job's pid may be one an earlier job used.
func TestDetachedRunsAreReadOnceAndNeverOlderThanTheJob(t *testing.T) {
	old, oldMarked := envMarks, marked
	defer func() { envMarks, marked = old, oldMarked }()
	marked = map[int]markSeen{}
	var reads []int
	envMarks = func(pids []int) map[int]int {
		reads = append(reads, pids...)
		return map[int]int{600: 500, 700: 500}
	}
	table := `
  500     1   500   0.0  1024  0:01.00  01:40
  510   500   500   0.0  1024  0:01.00  01:40
  600     1   600  90.0  2048  0:45.00  00:50
  700     1   700  50.0  4096  2:00.00  03:20
`
	p := parseProcs(table)
	if got := p.detached(500); !slices.Equal(got, []int{600}) {
		t.Fatalf("job 500's detached runs: %v, want only 600 (700 is older than the job)", got)
	}
	slices.Sort(reads)
	if !slices.Equal(reads, []int{500, 600, 700}) {
		t.Fatalf("read the environment of %v, want only the orphans", reads)
	}
	if cpu, mb, _, _ := p.usage(500); cpu != 90 || mb != 4 {
		t.Fatalf("job 500 with its detached run: cpu %d, %d MB", cpu, mb)
	}
	reads = nil
	parseProcs(table).detached(500)
	if len(reads) != 0 {
		t.Fatalf("read %v again in the next snapshot", reads)
	}
}
