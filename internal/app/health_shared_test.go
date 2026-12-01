package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// commitFiles writes files (path to text) into the made-up repository and commits them.
func commitFiles(t *testing.T, d, msg string, files map[string]string) string {
	t.Helper()
	for p, s := range files {
		write(t, filepath.Join(d, p), s)
	}
	git(d, "add", "-A")
	if _, err := git(d, "commit", "-q", "-m", msg); err != nil {
		t.Fatal(err)
	}
	return mustGit(d, "rev-parse", "HEAD")
}

func sharedIDs(fs []Finding) string {
	var ids []string
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	return strings.Join(ids, " ")
}

func TestHealthSharedUnmatched(t *testing.T) {
	d, r := healthRepo(t, `{"conduct": false, "shared": ["made.lcok", "docs/**", "*.zzz", "made.lock"]}`)
	commitFiles(t, d, "files", map[string]string{"made.lock": "x\n", "docs/a.md": "a\n"})
	r, _ = openRepo(d) // the config as committed
	fs := runChecks(r, []healthCheck{{"shared-unmatched", checkSharedUnmatched}})
	if got := sharedIDs(fs); got != "shared-unmatched:made.lcok shared-unmatched:*.zzz" {
		t.Fatalf("findings: %s", got)
	}
	if !strings.Contains(fs[0].Fix, `to "made.lock"`) || fs[0].Severity != "warn" || !strings.Contains(fs[0].Message, "matches no tracked file") {
		t.Fatalf("typo finding: %+v", fs[0])
	}
	if strings.Contains(fs[1].Fix, "(a tracked file)") {
		t.Fatalf("a glob has no nearest file: %+v", fs[1])
	}
}

// A shared glob that points at git-ignored files is not needed: swairm never locks them. Said as such, not as a typo.
func TestHealthSharedIgnored(t *testing.T) {
	d, r := healthRepo(t, `{"conduct": false, "shared": ["web/dist/**", "out/", "*.gen", "docs/build/**", "nope/**"]}`)
	commitFiles(t, d, "files", map[string]string{".gitignore": "dist/\n/out\n*.gen\ndocs/build\n", "web/app.js": "x\n"})
	r, _ = openRepo(d)
	fs := runChecks(r, []healthCheck{{"shared-unmatched", checkSharedUnmatched}})
	by := map[string]Finding{}
	for _, f := range fs {
		by[f.ID] = f
	}
	for _, g := range []string{"web/dist/**", "out/", "*.gen", "docs/build/**"} {
		f := by["shared-unmatched:"+g]
		if f.Severity != "info" || !strings.Contains(f.Message, "git-ignored") || !strings.Contains(f.Fix, "remove") {
			t.Fatalf("%s: %+v", g, f)
		}
	}
	if f := by["shared-unmatched:nope/**"]; f.Severity != "warn" || !strings.Contains(f.Message, "matches no tracked file") {
		t.Fatalf("a glob that is not ignored stays a typo finding: %+v", f)
	}
}

// ago writes an events.log line from the past.
func eventAt(t *testing.T, r *Repo, at time.Time, line string) {
	t.Helper()
	f, err := os.OpenFile(r.p("events.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", at.Format(time.RFC3339), line)
}

func TestHealthSharedHotspots(t *testing.T) {
	d, r := healthRepo(t, `{"conduct": false, "shared": ["locked.txt"]}`)
	commitFiles(t, d, "files", map[string]string{"gen.txt": "// @generated\n", "plain.txt": "x\n", "locked.txt": "x\n"})
	r, _ = openRepo(d)
	now := time.Now()
	r.event("WAITED a gen.txt")
	r.event("WAITED b gen.txt")
	r.event("CONFLICTED c gen.txt plain.txt")
	r.event("WAITED a plain.txt")
	r.event("CONFLICTED b plain.txt locked.txt")
	r.event("CONFLICTED a plain.txt")
	r.event("CONFLICTED a locked.txt")
	r.event("CONFLICTED b locked.txt")
	r.event("WAITED a twice.txt")
	r.event("WAITED b twice.txt")
	for range 5 { // too old to count
		eventAt(t, r, now.Add(-8*24*time.Hour), "WAITED z old.txt")
	}
	fs := runChecks(r, []healthCheck{{"shared-hotspot", checkSharedHotspots}})
	if got := sharedIDs(fs); got != "shared-hotspot:gen.txt shared-hotspot:locked.txt shared-hotspot:plain.txt" {
		t.Fatalf("findings: %s", got)
	}
	if f := fs[0]; !strings.Contains(f.Message, "never locked") || !strings.Contains(f.Fix, "deps") {
		t.Fatalf("generated: %+v", f)
	}
	if f := fs[1]; !strings.Contains(f.Message, "two builders edit it at once and it conflicts") || !strings.Contains(f.Fix, "out of \"shared\"") {
		t.Fatalf("shared: %+v", f)
	}
	if f := fs[2]; !strings.Contains(f.Message, "tickets a b c keep colliding on plain.txt") || strings.Contains(f.Fix, "to \"shared\"") {
		t.Fatalf("plain: %+v", f)
	}
}

// A builder's wait for a file and a landing conflict are each one events line.
func TestHealthSharedRecordsWaitsAndConflicts(t *testing.T) {
	d, r := healthRepo(t, `{"shared": ["shared.txt"]}`)
	commitFiles(t, d, "shared", map[string]string{"shared.txt": "base\n", "notes.md": "n\n"})
	for _, id := range []string{"x", "y", "z"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
		sw(t, d, "", "start", id)
	}
	wt := func(id string) string { return filepath.Join(d, ".worktrees", id) }
	write(t, filepath.Join(wt("x"), "shared.txt"), "x\n")
	write(t, filepath.Join(wt("y"), "shared.txt"), "y\n")
	write(t, filepath.Join(wt("y"), "notes.md"), "y\n")
	sw(t, wt("y"), "", "save", "notes")
	sw(t, wt("z"), "", "wait", "--for", "0.01", "free:notes.md", "free:other.md")
	out, c := sw(t, wt("x"), "", "done")
	must(t, "LANDED x", out, c)
	out, c = sw(t, wt("y"), "", "done")
	must(t, "CONFLICT with main in: shared.txt", out, c)
	log := readFile(r.p("events.log"))
	for _, w := range []string{" WAITED z notes.md\n", " WAITED z other.md\n", " CONFLICTED y shared.txt\n"} {
		must(t, w, log, 0)
	}
	times, who := r.hotspots(time.Now())
	if times["notes.md"] != 1 || times["shared.txt"] != 1 || strings.Join(who["shared.txt"], ",") != "y" {
		t.Fatalf("parsed: %v %v", times, who)
	}
}

func TestHealthSharedUnplanned(t *testing.T) {
	d, r := healthRepo(t, `{"conduct": false, "shared": ["locked.txt"]}`)
	commitFiles(t, d, "files", map[string]string{"hub.txt": "0\n", "locked.txt": "0\n", "planned.txt": "0\n", "rare.txt": "0\n", "own.txt": "0\n"})
	land := func(id string, scope []string, files ...string) {
		m := map[string]string{}
		for _, f := range files {
			m[f] = id + "\n"
		}
		c := commitFiles(t, d, id+": "+id+"\n\nAgent-Task: "+id, m)
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
		r.update(id, func(x *Ticket) error {
			x.State, x.Commit, x.Scope, x.LandedAt = Landed, c, scope, time.Now()
			return nil
		})
	}
	land("t1", []string{"own.txt"}, "hub.txt", "own.txt")
	land("t2", []string{"other.txt"}, "hub.txt", "locked.txt", "planned.txt")
	if fs := checkSharedUnplanned(r); len(fs) != 0 {
		t.Fatalf("two landed tickets say nothing: %+v", fs)
	}
	land("t3", []string{"planned.txt"}, "hub.txt", "planned.txt", "rare.txt")
	land("t4", []string{"x.txt"}, "hub.txt", "locked.txt", "planned.txt")
	fs := runChecks(r, []healthCheck{{"shared-unplanned", checkSharedUnplanned}})
	if got := sharedIDs(fs); got != "shared-unplanned:hub.txt" {
		t.Fatalf("findings: %s", got)
	}
	if f := fs[0]; f.Severity != "info" || !strings.Contains(f.Message, "4 of the last 4 landed tickets") || !strings.Contains(f.Fix, `add "hub.txt" to "shared"`) {
		t.Fatalf("finding: %+v", f)
	}
}
