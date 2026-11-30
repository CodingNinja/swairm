package app

import "testing"

func TestChecksHeavyOnlyForBuildsAndSuites(t *testing.T) {
	cfg := loadConfig(t.TempDir())
	light := Checks{{Text: "builds", Run: "cd backend && go build ./..."}, {Text: "lint", Run: "make check"}, {Text: "review"}}
	if checksHeavy(cfg, light) {
		t.Fatal("go build, make check and a review line should not wait for a heavy slot")
	}
	for _, run := range []string{"swift build --package-path x", "go test ./...", "make test T=x", "cd web && npx playwright test"} {
		if !checksHeavy(cfg, append(light, Check{Text: "x", Run: run})) {
			t.Fatalf("%q should be heavy", run)
		}
	}
	cfg.HeavyChecks = []string{}
	if checksHeavy(cfg, Checks{{Run: "swift build"}}) {
		t.Fatal("an empty heavy_checks list makes every check light")
	}
}
