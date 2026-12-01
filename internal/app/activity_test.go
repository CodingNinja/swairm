package app

import (
	"encoding/csv"
	"path/filepath"
	"strings"
	"testing"
)

// The activity log has a row for each thing that took time: each check run, each state a ticket left, a question
// to its answer, a job, a wait, and each events log line; swairm activity prints it as CSV with the repository first.
func TestActivityLogRecordsWhereTimeWent(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "f", "--title", "f", "--accept", "has ok :: grep -q ok f.txt")
	sw(t, d, "", "start", "f")
	wt := filepath.Join(d, ".worktrees", "f")
	sw(t, wt, "", "ask", "conductor", "which port?")
	sw(t, d, "conductor", "answer", "1", "use 8080")
	sw(t, wt, "", "inbox")
	sw(t, wt, "", "wait", "--for", "0.01", "landed:f")
	sw(t, d, "", "run", "--name", "build", "--", "echo", "hello")
	write(t, filepath.Join(wt, "f.txt"), "nope\n")
	sw(t, wt, "", "done")
	write(t, filepath.Join(wt, "f.txt"), "ok\n")
	out, c := sw(t, wt, "", "done", "fixed")
	must(t, "LANDED f", out, c)

	out, c = sw(t, d, "", "activity", "--since", "1h")
	if c != 0 {
		t.Fatalf("activity failed: %s", out)
	}
	recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil || len(recs) < 2 || strings.Join(recs[0], ",") != "repo,"+strings.Join(activityHeader, ",") {
		t.Fatalf("not a CSV with the header: %v\n%s", err, out)
	}
	has := func(kind, ticket, what, result string) {
		t.Helper()
		for _, x := range recs[1:] {
			if x[4] == kind && x[5] == ticket && (what == "" || x[7] == what) && (result == "" || x[8] == result) {
				return
			}
		}
		t.Errorf("no %s row for %q %q %q in\n%s", kind, ticket, what, result, out)
	}
	has("check", "f", "a1", "exit 1")
	has("check", "f", "a1", "pass")
	has("state", "f", "open", "building")
	has("state", "f", "building", "landed")
	has("question", "f", "Q1 to conductor", "answered by conductor")
	has("wait", "f", "landed:f", "timeout")
	has("job", "", "build", "exit 0")
	has("event", "f", "LANDED", "")
	for _, x := range recs[1:] {
		if x[4] == "state" && x[8] == "landed" && x[3] == "0.0" {
			t.Errorf("a state row has no length: %v", x)
		}
	}

	out, _ = sw(t, d, "", "activity", "--since", "0s")
	if n := len(strings.Split(strings.TrimSpace(out), "\n")); n != 1 {
		t.Errorf("--since 0s kept %d rows", n-1)
	}
	out, c = sw(t, d, "", "activity", "--since", "soon")
	must(t, "usage: swairm activity", out, c)
}
