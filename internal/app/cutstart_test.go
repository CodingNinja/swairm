package app

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// A start that is cut off before its builder runs has made a card nobody read, and the card marked its messages
// read. The start that takes over hands the same messages out again: the one sent to the ticket and the day's
// message to everyone (decision 0087). Once a builder has run, a message to everyone is not repeated.
func TestCutStartHandsItsMessagesOutAgain(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	r, _ := openRepo(d)
	sw(t, d, "", "ticket", "new", "--id", "c1", "--title", "cut off", "--scope", "c1.txt")
	sw(t, d, "conductor", "msg", "c1", "start with the parser")
	sw(t, d, "conductor", "msg", "all", "the lint job is fixed")

	// The daemon's start: it holds the mark until the builder runs, and here it never does.
	var b bytes.Buffer
	Run(&Env{Out: &b, Cwd: d, As: "main", holdStart: true}, []string{"start", "c1"})
	for _, want := range []string{"STARTED c1", "start with the parser", "the lint job is fixed"} {
		must(t, want, b.String(), 0)
	}
	if ms, _ := r.unread("c1"); len(ms) != 0 {
		t.Fatalf("the card marks its messages read: %v", ms)
	}
	pid, seen := r.startMark("c1")
	if pid <= 0 || seen != 0 {
		t.Fatalf("the mark should hold the process and what the ticket had read (nothing): %d %d", pid, seen)
	}
	gone := exec.Command("true")
	gone.Run()
	write(t, r.p("starting", "c1"), fmt.Sprintf("%d %d", gone.Process.Pid, seen)) // the daemon was killed

	out, c := sw(t, d, "", "start", "--next")
	for _, want := range []string{"RESUMING c1", "start with the parser", "the lint job is fixed"} {
		must(t, want, out, c)
	}
	if fileExists(r.p("starting", "c1")) {
		t.Fatal("a finished start drops its mark")
	}

	// That start finished, so its card was read: the next builder is handed what was sent to the ticket since the
	// last save (decision 0065), and the message to everyone is not said twice.
	out, c = sw(t, d, "", "start", "c1", "--force")
	must(t, "RESUMING c1", out, c)
	if strings.Contains(out, "the lint job is fixed") {
		t.Fatalf("a message to everyone repeated after a start that finished:\n%s", out)
	}

	// A mark written before it held the message count (an older binary) gives nothing back and breaks nothing.
	sw(t, d, "", "ticket", "new", "--id", "c2", "--title", "old mark", "--scope", "c2.txt")
	sw(t, d, "conductor", "msg", "c2", "use the new API")
	b.Reset()
	Run(&Env{Out: &b, Cwd: d, As: "main", holdStart: true}, []string{"start", "c2"})
	must(t, "use the new API", b.String(), 0)
	write(t, r.p("starting", "c2"), fmt.Sprint(gone.Process.Pid))
	if !r.startCut("c2") {
		t.Fatal("a mark with only a process that is gone is a cut start")
	}
	out, c = sw(t, d, "", "start", "c2")
	must(t, "RESUMING c2", out, c)
}
