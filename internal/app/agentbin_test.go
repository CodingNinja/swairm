package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A swairm started through the agents' PATH link (an agent's command restarting the daemon) points the link at
// the real binary, never at itself: a self-link broke every swairm call in that repository.
func TestAgentLinkNeverPointsAtItself(t *testing.T) {
	d := newRepo(t, "")
	r, _ := openRepo(d)
	real := filepath.Join(t.TempDir(), "swairm-real")
	write(t, real, "#!/bin/sh\n")
	os.Chmod(real, 0o755)
	real, _ = filepath.EvalSymlinks(real)
	link := r.p("bin", "swairm")
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SWAIRM_SELF", link) // this process runs as the link
	if got := selfPath(); got != real {
		t.Fatalf("selfPath %q, want the real binary %q", got, real)
	}
	if err := r.agentBin(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.Readlink(link); got != real {
		t.Fatalf("agent link points at %q, want %q", got, real)
	}
}
