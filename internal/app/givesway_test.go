package app

import (
	"path/filepath"
	"testing"
)

// A building ticket that needs another landed first gives way to it on the files they share: its scope and its
// locks do not keep that ticket from starting or saving. Before, the two each waited on the other, unseen.
func TestFilesGiveWayToTheTicketWaitedOn(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "big", "--title", "big", "--scope", "core/meta.py,core/rest.py")
	sw(t, d, "", "start", "big")
	wb := filepath.Join(d, ".worktrees", "big")
	write(t, filepath.Join(wb, "core", "meta.py"), "big\n")
	out, c := sw(t, wb, "", "save", "big touches meta")
	must(t, "SAVED big", out, c)

	// Split out of big: big now waits on it, and both name core/meta.py.
	sw(t, d, "", "ticket", "new", "--id", "small", "--title", "small", "--scope", "core/meta.py")
	out, c = sw(t, d, "", "start", "small")
	must(t, "BUSY small: big is building files in its scope", out, c)
	if out, c = sw(t, d, "", "ticket", "set", "big", "deps=small"); c != 0 {
		t.Fatalf("deps not set: %d\n%s", c, out)
	}
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED small", out, c)
	ws := filepath.Join(d, ".worktrees", "small")
	write(t, filepath.Join(ws, "core", "meta.py"), "small\n")
	out, c = sw(t, ws, "", "save", "small takes meta")
	must(t, "SAVED small", out, c)
	// big gives way, small does not: big cannot take the file back until small lands.
	write(t, filepath.Join(wb, "core", "meta.py"), "big again\n")
	out, _ = sw(t, wb, "", "save", "big again")
	must(t, "BUSY core/meta.py is owned by small", out, 1)
	out, c = sw(t, ws, "", "done")
	must(t, "LANDED small", out, c)

	// The same by a wait: w's builder waits for v to land, so v starts though w's scope names its file.
	sw(t, d, "", "ticket", "new", "--id", "w", "--title", "w", "--scope", "y.txt")
	sw(t, d, "", "ticket", "new", "--id", "v", "--title", "v", "--scope", "y.txt")
	sw(t, d, "", "start", "w")
	out, c = sw(t, d, "", "start", "v")
	must(t, "BUSY v: w is building", out, c)
	ww := filepath.Join(d, ".worktrees", "w")
	done := make(chan bool)
	go func() { sw(t, ww, "", "wait", "--for", "0.05", "landed:v"); done <- true }()
	r, _ := openRepo(d)
	reached(func() bool { return len(r.waiting()) == 1 }) // w's wait is recorded
	out, c = sw(t, d, "", "start", "v")
	must(t, "STARTED v", out, c)
	<-done
}
