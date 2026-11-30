package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// load sets the machine's load averages as multiples of its core count.
func load(t *testing.T, l1, l5 float64) {
	c := float64(runtime.NumCPU())
	t.Setenv("SWAIRM_LOAD", fmt.Sprintf("%f %f", l1*c, l5*c))
}

// Builders kept waiting up to 55 minutes for the load to fall while their tickets sat ready. An agent editing
// files is light: builders fill the lanes whatever the load; heavy jobs are what is limited.
func TestBusyMachineStillStartsBuilders(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 2\necho '{\"type\":\"result\",\"total_cost_usd\":0,\"result\":\"done\"}'\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`"}`)
	for _, id := range []string{"b1", "b2", "b3"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
	}
	r, _ := openRepo(d)
	r.conductOn(3)
	var o bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &o, Cwd: d, As: "main"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	load(t, 3, 3)
	s.tick(false)
	if n := s.count("builder"); n != 3 {
		t.Fatalf("a busy machine still fills the lanes, got %d", n)
	}
}

// A pool of five heavy slots let two repositories' suites and native builds run at once on 10 cores, each using
// every core. Three heavy jobs run on the machine at most, whatever the load and whatever a repository's swairm.json
// once set.
func TestHeavyJobsAreThreePerMachine(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
	os.MkdirAll(filepath.Join(dir, "active"), 0o755)
	os.WriteFile(filepath.Join(dir, "active", "A"), nil, 0o644)
	seq := 0
	turn := func() (*os.File, string) {
		seq++
		w := slotInfo{Repo: "A", Job: fmt.Sprint("j", seq), Pid: os.Getpid(), Since: time.Unix(int64(seq), 0)}
		f := filepath.Join(dir, "queue", fmt.Sprintf("%020d.json", seq))
		writeJSON(f, w)
		got, place := slotTurn(dir, heavySlots, w, f)
		os.Remove(f)
		return got, place
	}
	load(t, 3, 3) // a busy machine holds no heavy job back
	for i := 1; i <= 3; i++ {
		if got, place := turn(); got == nil {
			t.Fatalf("heavy job %d of 3 should start at once: %q", i, place)
		}
	}
	if got, place := turn(); got != nil || !strings.Contains(place, "3 of 3 in use") {
		t.Fatalf("a fourth heavy job must wait: %v %q", got != nil, place)
	}
	d := newRepo(t, `{"heavy_slots": 5}`)
	if r, _ := openRepo(d); r == nil {
		t.Fatal("a swairm.json that still sets heavy_slots must load")
	}
}

// A perf test on a busy machine measures the machine: run --quiet skips it with a clear line and exit 0.
func TestRunQuietSkipsOnABusyMachine(t *testing.T) {
	d := newRepo(t, "")
	load(t, 2, 2)
	out, c := sw(t, d, "", "run", "--quiet", "--name", "perf", "--", "echo measured")
	must(t, "SKIPPED job:perf: the machine is busy (1-minute load", out, c)
	if c != 0 || strings.Contains(out, "measured") {
		t.Fatalf("a skipped quiet run must not run and must exit 0: %d %q", c, out)
	}
	load(t, 0.1, 0.1)
	out, c = sw(t, d, "", "run", "--quiet", "--name", "perf2", "--", "echo measured")
	must(t, "DONE job:perf2 exit 0", out, c)
	must(t, "measured", out, c)
}

// swairm jobs shows what runs and who holds the heavy slots; a wait that times out says how long its job has run.
func TestJobsListsRunningJobsAndSlots(t *testing.T) {
	d := newRepo(t, "")
	load(t, 0.1, 0.1)
	out, _ := sw(t, d, "", "run", "--bg", "--heavy", "--name", "long", "--", "sleep 5")
	must(t, "STARTED job:long", out, 0)
	defer sw(t, d, "", "run", "--stop", "long")
	out, c := sw(t, d, "", "jobs")
	must(t, "JOBS ", out, c)
	must(t, "long main", out, c)
	must(t, "heavy slot", out, c)
	must(t, "sleep 5", out, c)
	must(t, "HEAVY 1 held:", out, c)
	must(t, "LOAD ", out, c)
	out, _ = sw(t, d, "b1", "wait", "--for", "0.02", "job:long")
	must(t, "job:long has run", out, 0)
}

// Claude Code gives its tools ~/.claude/settings.json's env over the process's own, so the 60-minute shell timeout
// goes in every agent's --settings.
func TestAgentSettingsCarryTheShellTimeout(t *testing.T) {
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(hookSettings("/x", "b1", "builder-b1-1", true)), &s); err != nil {
		t.Fatal(err)
	}
	if s.Env["BASH_DEFAULT_TIMEOUT_MS"] != "3600000" || s.Env["BASH_MAX_TIMEOUT_MS"] != "3600000" {
		t.Fatalf("agent settings lack the shell timeout: %+v", s.Env)
	}
}
