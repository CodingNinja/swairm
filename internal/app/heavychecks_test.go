package app

import (
	"path/filepath"
	"testing"
)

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

// A light_checks word keeps a command light whatever heavy word it has. Each check is judged by itself, and the
// --heavy marker beats a light word.
func TestLightChecksKeepACommandLight(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "swairm.json"), `{"heavy_checks": ["suite/slow"], "heavy_alone": ["shared-data"], "light_checks": ["--list-only"]}`)
	cfg := loadConfig(dir)
	list := Check{Text: "lists", Run: "runtests suite/slow/test_x --list-only"}
	if checksHeavy(cfg, Checks{list}) {
		t.Fatal("a command with a light_checks word must not be heavy because of a heavy_checks word")
	}
	if w := checksAlone(cfg, Checks{{Run: "runtests suite/slow shared-data --list-only"}}); w != "" {
		t.Fatalf("a command with a light_checks word must not run alone because of a heavy_alone word, got %q", w)
	}
	if !checksHeavy(cfg, Checks{list, {Run: "runtests suite/slow"}}) {
		t.Fatal("another check with a heavy word still makes the ticket's checks heavy")
	}
	if w := checksAlone(cfg, Checks{list, {Run: "runtests shared-data"}}); w != "shared-data" {
		t.Fatalf("another check with a heavy_alone word still runs alone, got %q", w)
	}
	if !checksHeavy(cfg, Checks{{Run: "swairm run --heavy -- runtests --list-only"}}) {
		t.Fatal("the --heavy marker beats a light_checks word")
	}
}
