package app

import (
	"os"
	"path/filepath"
	"testing"
)

// The words after `run --` keep their quoting: a bash -c script runs whole, in the directory it cd's into.
func TestRunKeepsQuoting(t *testing.T) {
	d := newRepo(t, "")
	sub := filepath.Join(d, "backend")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	out, c := sw(t, d, "", "run", "--", "bash", "-c", "cd backend && pwd -P && echo 'two  spaces'")
	must(t, "DONE job:", out, c)
	real, _ := filepath.EvalSymlinks(sub)
	must(t, real, out, c)
	must(t, "two  spaces", out, c)
	out, c = sw(t, d, "", "run", "--", "cd backend && pwd -P")
	must(t, real, out, c)
	out, c = sw(t, d, "", "run", "--", "printf", "%s|", "a b", "it's")
	must(t, "a b|it's|", out, c)
}
