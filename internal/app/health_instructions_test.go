package app

import (
	"path/filepath"
	"strings"
	"testing"
)

// The instruction files every agent loads at its start are a finding once they are long (decision 0067): the files
// of the agent command in use, together, with what they cost and what to do.
func TestHealthInstructions(t *testing.T) {
	old := instructionsMax
	instructionsMax = 2 << 10
	t.Cleanup(func() { instructionsMax = old })
	t.Setenv("SWAIRM_AGENT_CMD", "claude")
	d, r := healthRepo(t, `{"conduct": false}`)
	if fs := checkInstructions(r); len(fs) != 0 {
		t.Fatalf("no instruction file: %+v", fs)
	}
	write(t, filepath.Join(d, "CLAUDE.md"), strings.Repeat("x", 2<<10))
	write(t, filepath.Join(d, "AGENTS.md"), strings.Repeat("x", 9<<10)) // another agent command's: not loaded
	if fs := checkInstructions(r); len(fs) != 0 {
		t.Fatalf("at the limit: %+v", fs)
	}
	write(t, filepath.Join(d, "CLAUDE.md"), strings.Repeat("x", 7<<10))
	fs := checkInstructions(r)
	if len(fs) != 1 || fs[0].ID != "" || !strings.HasPrefix(fs[0].Message, "CLAUDE.md is 7 KB, about 2k tokens: every agent") ||
		!strings.Contains(fs[0].Fix, "shorten to under 2 KB") || !strings.Contains(fs[0].Fix, "read key") {
		t.Fatalf("one long file: %+v", fs)
	}
	write(t, filepath.Join(d, "CLAUDE.local.md"), strings.Repeat("x", 3<<10))
	fs = checkInstructions(r)
	if len(fs) != 1 || !strings.HasPrefix(fs[0].Message, "the instruction files are 10 KB together (CLAUDE.md 7 KB, CLAUDE.local.md 3 KB), about 3k tokens") {
		t.Fatalf("two files: %+v", fs)
	}
	got := runChecks(r, []healthCheck{{"instructions", checkInstructions}})
	if len(got) != 1 || got[0].ID != "instructions" || got[0].Severity != "warn" {
		t.Fatalf("through the runner: %+v", got)
	}
	found := false
	for _, c := range healthChecks {
		found = found || c.name == "instructions"
	}
	if !found {
		t.Fatal("not registered")
	}
	// Another agent command loads its own file.
	t.Setenv("SWAIRM_AGENT_CMD", "othertool")
	r, _ = openRepo(d)
	fs = checkInstructions(r)
	if len(fs) != 1 || !strings.HasPrefix(fs[0].Message, "AGENTS.md is 9 KB") {
		t.Fatalf("another agent command: %+v", fs)
	}
}
