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
)

// load sets the machine's load averages as multiples of its core count.
func load(t *testing.T, l1, l5 float64) {
	c := float64(runtime.NumCPU())
	t.Setenv("SWAIRM_LOAD", fmt.Sprintf("%f %f", l1*c, l5*c))
}

// Eight lanes beside another repository's swarm at load 40 to 82 on 10 cores; every heavy job
// stretched and landings fell to one in ten minutes. New builders now wait while the 5-minute load is at least 1.5
// times the core count, and above the core count start one a minute. Running ones carry on.
func TestBusyMachineHoldsNewBuilders(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\necho '{\"type\":\"result\",\"total_cost_usd\":0,\"result\":\"done\"}'\n")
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
	if n := s.count("builder"); n != 0 {
		t.Fatalf("a busy machine started %d builders", n)
	}
	must(t, "BUSY new builders wait", o.String(), 0)
	out, _ := sw(t, d, "", "status")
	must(t, "BUSY new builders wait: load", out, 0)
	must(t, "3 ready", out, 0)
	// Above the core count but not busy: one now, the next a minute later.
	load(t, 1.2, 1.2)
	s.tick(false)
	if n := s.count("builder"); n != 1 {
		t.Fatalf("above the core count one builder starts, got %d", n)
	}
	// Quiet: the lanes fill.
	load(t, 0.2, 0.2)
	s.tick(false)
	if n := s.count("builder"); n != 3 {
		t.Fatalf("a quiet machine fills the lanes, got %d", n)
	}
	if ev := readFile(r.p("events.log")); !strings.Contains(ev, "BUSY new builders wait") || !strings.Contains(ev, "NOT BUSY") {
		t.Fatalf("the busy spell is not in the events log:\n%s", ev)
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
