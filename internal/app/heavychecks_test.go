package app

import "testing"

func TestChecksHeavyOnlyWhenTheRepoSaysSo(t *testing.T) {
	cfg := loadConfig(t.TempDir())
	plain := Checks{{Text: "compiles", Run: "cd backend && frobnicate ./..."}, {Text: "lint", Run: "make check"}, {Text: "review"}}
	if checksHeavy(cfg, plain) {
		t.Fatal("with no heavy_checks, only the --heavy marker makes a check wait for a heavy slot")
	}
	if !checksHeavy(cfg, Checks{{Text: "x", Run: "swairm run --heavy -- make slow"}}) {
		t.Fatal("a check with the --heavy marker should be heavy")
	}
	cfg.HeavyChecks = []string{"zapcheck ", "bogusrun"}
	if !checksHeavy(cfg, Checks{{Text: "x", Run: "zapcheck --all"}}) {
		t.Fatal("a command containing a heavy_checks word should be heavy")
	}
	if !checksHeavy(cfg, Checks{{Text: "x", Run: "bogusrun"}}) {
		t.Fatal("a heavy_checks word without a trailing space should match too")
	}
	if checksHeavy(cfg, plain) {
		t.Fatal("words the repo did not list must not make a check heavy")
	}
	if !checksHeavy(cfg, Checks{{Text: "x", Run: "swairm run --heavy -- make slow"}}) {
		t.Fatal("the --heavy marker stays heavy even when heavy_checks replaces the default")
	}
	cfg.HeavyChecks = []string{}
	if checksHeavy(cfg, Checks{{Run: "zapcheck --all"}}) {
		t.Fatal("an empty heavy_checks list makes every check without the marker light")
	}
}
