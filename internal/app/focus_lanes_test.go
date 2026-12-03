package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Focus respects the lane limit when no builder lends its lane.
func TestFocusRespectsFullLanes(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 30\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	for _, id := range []string{"a", "b", "u"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
	}
	r, _ := openRepo(d)
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, x := range s.agents {
			stopPid(x.a.Pid)
		}
	}()
	s.fill()
	sw(t, d, "", "focus", "id:u")
	s.fill()
	s.fill()
	got := map[string]bool{}
	for _, x := range s.agents {
		got[x.a.Ticket] = x.a.Role == "builder"
	}
	if !got["a"] || got["u"] || got["b"] || s.count("builder") != 1 {
		t.Fatalf("builders on %v, want only a (already running)", got)
	}
}
