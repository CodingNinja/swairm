package app

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Each repository's supervisor runs apart, and a worktree_reset runs beside its repository's pass: a reset that
// takes minutes holds up neither another repository's builders nor its own repository's other tickets. A claimed
// ticket whose reset runs counts towards the lanes, and its builder starts once the reset ends.
func TestOneRepositoryNeverHoldsUpAnother(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir()) // a machine of its own: only this test's repositories are registered
	marks := t.TempDir()
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nt=$(basename \"$PWD\"); touch "+marks+"/built-$t; swairm done \"fake\" >&2\necho '{\"type\":\"result\",\"total_cost_usd\":0.1}'\n")
	os.Chmod(fake, 0o755)
	// The slow repository's reset runs until the test lets it end (at most a minute).
	reset := "touch " + marks + "/reset-$SWAIRM_TICKET; for i in $(seq 600); do [ -f " + marks + "/go ] && exit 0; sleep 0.1; done; exit 1"
	slow := newRepo(t, `{"agent": "`+fake+`", "lanes": 2, "worktree_reset": "`+reset+`"}`)
	fast := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	for _, id := range []string{"s1", "s2", "s3"} {
		sw(t, slow, "", "ticket", "new", "--id", id, "--title", "slow "+id)
	}
	mark := func(name string) bool { return fileExists(filepath.Join(marks, name)) }

	stop := make(chan struct{})
	var log bytes.Buffer
	var mu sync.Mutex
	done := make(chan int)
	go func() { done <- runDaemon(&Env{Out: &lockedWriter{w: &log, mu: &mu}}, 0, stop) }()
	defer func() {
		write(t, filepath.Join(marks, "go"), "")
		close(stop)
		<-done
	}()
	fail := func(format string, a ...any) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf(format+"\ndaemon log:\n%s", append(a, log.String())...)
	}

	// The fast repository gets its ticket (and joins the machine) only once a slow reset runs.
	if !reached(func() bool { return mark("reset-s1") || mark("reset-s2") }) {
		fail("no reset started")
	}
	sw(t, fast, "", "ticket", "new", "--id", "f1", "--title", "fast one")
	if !reached(func() bool { return mark("reset-s1") && mark("reset-s2") && mark("built-f1") }) {
		fail("while the slow repository's resets run, its two lanes reset at once and the fast repository builds: s1 %v s2 %v f1 %v",
			mark("reset-s1"), mark("reset-s2"), mark("built-f1"))
	}
	ff, _ := openRepo(fast)
	if !reached(func() bool { return ff.isLanded("f1") }) {
		fail("f1 did not land while the other repository's resets ran")
	}
	if mark("built-s1") || mark("built-s2") || mark("reset-s3") {
		fail("a builder started before its reset ended, or a third ticket took a lane two resets hold: built-s1 %v built-s2 %v reset-s3 %v",
			mark("built-s1"), mark("built-s2"), mark("reset-s3"))
	}

	write(t, filepath.Join(marks, "go"), "")
	rs, _ := openRepo(slow)
	for _, id := range []string{"s1", "s2", "s3"} {
		if !reached(func() bool { return rs.isLanded(id) }) {
			fail("%s did not land once the resets could end", id)
		}
	}
	if !mark("built-s1") || !mark("built-s2") || !mark("built-s3") {
		fail("a builder never ran")
	}
}
