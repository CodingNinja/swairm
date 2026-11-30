package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The supervisor's pass removes a landed ticket's clean worktree and keeps every other one.
func TestLandedWorktreeRemoved(t *testing.T) {
	d := newRepo(t, "")
	r := mustRepo(t, d)
	ids := []string{"clean", "dirty", "agent", "job", "open"}
	for _, id := range ids {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
		if _, err := git(d, "worktree", "add", "--quiet", "--detach", r.WorktreePath(id), "HEAD"); err != nil {
			t.Fatal(err)
		}
		if id != "open" {
			r.update(id, func(t *Ticket) error { t.State = Landed; return nil })
		}
	}
	write(t, filepath.Join(r.WorktreePath("dirty"), "left.txt"), "work in progress")
	os.MkdirAll(r.p("jobs"), 0o755)
	writeJSON(r.jobFile("build"), Job{Name: "build", Argv: []string{"make-believe"}, Dir: filepath.Join(r.WorktreePath("job"), "sub"), Pid: os.Getpid(), Started: time.Now(), Exit: -1})
	writeJSON(r.jobFile("old"), Job{Name: "old", Argv: []string{"make-believe"}, Dir: r.WorktreePath("clean"), Pid: os.Getpid(), Started: time.Now(), Ended: time.Now()})

	var out bytes.Buffer
	s := &supervisor{r: r, e: &Env{Out: &out}, agents: map[string]*running{
		"builder-agent-1": {a: &Agent{Name: "builder-agent-1", Role: "builder", Ticket: "agent"}},
	}}
	s.tick(true)

	if fileExists(r.WorktreePath("clean")) {
		t.Fatalf("a landed ticket's clean worktree is still there:\n%s", out.String())
	}
	for _, id := range []string{"dirty", "agent", "job", "open"} {
		if !fileExists(r.WorktreePath(id)) {
			t.Fatalf("%s's worktree was removed:\n%s", id, out.String())
		}
	}
	must(t, "KEPT dirty worktree has changes", out.String(), 0)
	if wl := mustGit(d, "worktree", "list"); strings.Contains(wl, r.WorktreePath("clean")) {
		t.Fatalf("git still lists the removed worktree:\n%s", wl)
	}

	// Said once per ticket; the agent's worktree goes once its agent has ended.
	delete(s.agents, "builder-agent-1")
	s.lastRing = time.Time{}
	s.tick(true)
	if n := strings.Count(out.String(), "KEPT dirty"); n != 1 {
		t.Fatalf("KEPT said %d times, want once:\n%s", n, out.String())
	}
	if fileExists(r.WorktreePath("agent")) {
		t.Fatalf("the worktree stayed after its agent ended:\n%s", out.String())
	}
}
