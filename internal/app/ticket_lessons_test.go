package app

import (
	"os"
	"strings"
	"testing"
	"time"
)

// What tripped a real conductor on 2026-11-29.
func TestTicketLessonsScopeAndAccept(t *testing.T) {
	d := newRepo(t, "")

	// A scope written as a JSON list is read as paths, not as text with brackets and quotes.
	out, c := sw(t, d, "conductor", "ticket", "new", "--title", "profile", "--scope", `["contracts/a.yaml","config/b.yaml"]`,
		"--accept", "make check passes")
	must(t, "NEW t-1", out, c)
	// A line without a command says it goes to a reviewer.
	must(t, "NOTE no run, so a reviewer checks it: t-1 a1", out, c)
	tk, _ := mustRepo(t, d).load("t-1")
	if strings.Join(tk.Scope, "|") != "contracts/a.yaml|config/b.yaml" {
		t.Fatalf("scope %q", tk.Scope)
	}
	out, c = sw(t, d, "conductor", "ticket", "set", "t-1", `scope=["x/y.go", "z/"]`)
	must(t, "SET t-1", out, c)
	if tk, _ = mustRepo(t, d).load("t-1"); strings.Join(tk.Scope, "|") != "x/y.go|z/" {
		t.Fatalf("scope after set %q", tk.Scope)
	}

	// set adds an acceptance line it does not have yet.
	out, c = sw(t, d, "conductor", "ticket", "set", "t-1", "accept.a2.run=go test ./...")
	must(t, "SET t-1", out, c)
	tk, _ = mustRepo(t, d).load("t-1")
	if len(tk.Accept) != 2 || tk.Accept[1].ID != "a2" || tk.Accept[1].Run != "go test ./..." || tk.Accept[1].Text != "go test ./..." {
		t.Fatalf("accept %+v", tk.Accept)
	}
	out, c = sw(t, d, "conductor", "ticket", "set", "t-1", "accept.a3.run=")
	must(t, "no acceptance line a3", out, c)

	// A conductor session that comes back while a coordinator shift runs is told the shift has the questions.
	r := mustRepo(t, d)
	os.MkdirAll(r.p("agents"), 0o755)
	writeJSON(r.p("agents", "conductor-9.json"), Agent{Name: "conductor-9", Role: "conductor", Pid: os.Getpid(), Started: time.Now()})
	out, c = sw(t, d, "conductor", "inbox")
	must(t, "SHIFT conductor-9 has been coordinating since", out, c)
	out, c = sw(t, d, "conductor", "status")
	must(t, "SHIFT conductor-9", out, c)
	out, _ = sw(t, d, "", "status")
	if strings.Contains(out, "SHIFT") {
		t.Fatalf("the owner's front end is not told about shifts:\n%s", out)
	}
}

func mustRepo(t *testing.T, d string) *Repo {
	t.Helper()
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
