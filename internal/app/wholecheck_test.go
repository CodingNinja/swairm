package app

import (
	"strings"
	"testing"
)

// A check may not run a command the repository's gate runs; it must name its own tests.
func TestWholeSuiteCheck(t *testing.T) {
	d := newRepo(t, `{"gate": "./all-tests && ./lint-all"}`)
	refused := []string{"./lint-all", "cd sub && ./all-tests", "./all-tests", "echo hi; ./lint-all | cat", "./x || ./all-tests"}
	for _, run := range refused {
		out, c := sw(t, d, "", "ticket", "new", "--id", "r", "--title", "r", "--accept", "ok :: "+run)
		if c == 0 || !strings.Contains(out, "REFUSED r: check a1 runs `") || !strings.Contains(out, "name the test files, packages or paths") {
			t.Fatalf("%q must be refused, got %d %q", run, c, out)
		}
	}
	out, c := sw(t, d, "", "ticket", "new", "--id", "n", "--title", "n", "--accept", "ok :: ./all-tests one/case")
	must(t, "NEW n", out, c)
	out, c = sw(t, d, "conductor", "ticket", "set", "n", "accept.a1.run=cd sub && ./lint-all")
	if c == 0 || !strings.Contains(out, "REFUSED n: check a1 runs `./lint-all`") {
		t.Fatalf("set must refuse, got %d %q", c, out)
	}
	out, c = sw(t, d, "conductor", "ticket", "set", "n", "accept.a2.run=./lint-all")
	if c == 0 || !strings.Contains(out, "REFUSED") {
		t.Fatalf("set of a new line must refuse, got %d %q", c, out)
	}
	out, c = sw(t, d, "conductor", "ticket", "set", "n", "accept.a1.run=./all-tests two/case")
	must(t, "SET n", out, c)

	// An existing ticket keeps its check; status counts it.
	r := mustRepo(t, d)
	tk, _ := r.load("n")
	tk.Accept[0].Run = "./all-tests"
	if err := r.save(tk); err != nil {
		t.Fatal(err)
	}
	out, c = sw(t, d, "", "status")
	must(t, "NARROW 1 tickets check with a command the gate runs (n): swairm ticket set <id> accept.<line>.run=", out, c)

	// No gate, nothing refused and nothing counted.
	d2 := newRepo(t, "")
	out, c = sw(t, d2, "", "ticket", "new", "--id", "n", "--title", "n", "--accept", "ok :: ./all-tests")
	must(t, "NEW n", out, c)
	if out, _ = sw(t, d2, "", "status"); strings.Contains(out, "NARROW") {
		t.Fatalf("no gate, no NARROW:\n%s", out)
	}
}
