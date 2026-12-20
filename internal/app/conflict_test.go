package app

import (
	"path/filepath"
	"strings"
	"testing"
)

// A conflict swairm reports is recorded; once the builder has resolved it, swairm done compares the resolved patch
// with the builder's own. A resolution that drops lines the base added is refused before the checks run, naming
// the file and the lines; with them put back it lands. One that is meant to lose them says so with --undoes, on
// the record. A resolution that keeps both sides lands at once; one that brings back lines the base removed is
// refused too.
func TestConflictResolutionKeepsTheBase(t *testing.T) {
	d := newRepo(t, "")
	f := "f.txt"
	write(t, filepath.Join(d, f), "one\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	git(d, "add", f)
	git(d, "commit", "-q", "-m", "f")
	base := func(content, msg string) {
		t.Helper()
		write(t, filepath.Join(d, f), content)
		git(d, "commit", "-q", "-am", msg)
	}
	// conflict: the ticket edits f, the base changes it next to that, done reports the conflict, and the builder
	// resolves it in its own rebase as resolved says.
	conflict := func(id, mine, theirs, resolved string) string {
		t.Helper()
		sw(t, d, "", "ticket", "new", "--id", id, "--title", "edits "+id)
		sw(t, d, "", "start", id)
		wt := filepath.Join(d, ".worktrees", id)
		write(t, filepath.Join(wt, f), mine)
		sw(t, wt, "", "save", "mine")
		base(theirs, "the base changes f for "+id)
		out, c := sw(t, wt, "", "done")
		must(t, "CONFLICT with main in: f.txt", out, c)
		if _, err := git(wt, "rebase", "main"); err == nil {
			t.Fatal("the rebase should have hit a conflict")
		}
		write(t, filepath.Join(wt, f), resolved)
		git(wt, "add", f)
		if _, err := git(wt, "rebase", "--continue"); err != nil {
			t.Fatal(err)
		}
		return wt
	}

	wa := conflict("a", "one\ntwo (a)\nthree\nfour\nfive\nsix\nseven\n",
		"one\ntwo\nCOPY alpha\nCOPY beta\nthree\nfour\nfive\nsix\nseven\n",
		"one\ntwo (a)\nthree\nfour\nfive\nsix\nseven\n")
	out, c := sw(t, wa, "", "done")
	must(t, "NOT DONE a: resolving the conflict lost what main changed:", out, c)
	must(t, "f.txt: took out main's COPY alpha | COPY beta", out, c)
	must(t, `"the base changes f for a"`, out, c)
	must(t, "swairm done --undoes f.txt", out, c)
	if strings.Contains(out, "LANDED") || !strings.Contains(mustGit(d, "show", "main:"+f), "COPY beta") {
		t.Fatalf("it landed:\n%s", out)
	}
	out, _ = sw(t, d, "", "ticket", "show", "a")
	must(t, "its conflict resolution lost main's change in f.txt", out, 0)
	write(t, filepath.Join(wa, f), "one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree\nfour\nfive\nsix\nseven\n")
	sw(t, wa, "", "save", "alpha and beta back")
	out, c = sw(t, wa, "", "done")
	must(t, "LANDED a", out, c)
	if out, _ := sw(t, d, "", "ticket", "show", "a"); strings.Contains(out, `"conflict"`) {
		t.Fatalf("a checked resolution keeps its record:\n%s", out)
	}

	// Meant: the builder says so and it lands, on the record.
	wb := conflict("b", "one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour\nfive\nsix\nseven\n",
		"one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree\nCOPY gamma\nfour\nfive\nsix\nseven\n",
		"one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour\nfive\nsix\nseven\n")
	out, c = sw(t, wb, "", "done")
	must(t, "f.txt: took out main's COPY gamma", out, c)
	out, c = sw(t, wb, "", "done", "--undoes", f)
	must(t, "LANDED b", out, c)
	if strings.Contains(mustGit(d, "show", "main:"+f), "gamma") {
		t.Fatal("gamma should be gone: b meant to lose it")
	}
	out, _ = sw(t, d, "", "ticket", "show", "b")
	must(t, `"undoes": [`, out, 0)
	must(t, "its builder means to lose main's change in f.txt", out, 0)

	// Both sides kept: it lands at once.
	wc := conflict("c", "one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour (c)\nfive\nsix\nseven\n",
		"one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour\nCOPY delta\nfive\nsix\nseven\n",
		"one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour (c)\nCOPY delta\nfive\nsix\nseven\n")
	out, c = sw(t, wc, "", "done")
	must(t, "LANDED c", out, c)

	// The base removed a line; the resolution brings it back.
	wd := conflict("d", "one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour (c)\nCOPY delta\nfive (d)\nsix\nseven\n",
		"one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour (c)\nfive\nsix\nseven\n",
		"one\ntwo (a)\nCOPY alpha\nCOPY beta\nthree (b)\nfour (c)\nCOPY delta\nfive (d)\nsix\nseven\n")
	out, c = sw(t, wd, "", "done")
	must(t, "f.txt: brought back what main removed: COPY delta", out, c)
}
