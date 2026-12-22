package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A ticket's effort and weight are optional guesses: given with ticket new, set or an import, written one way, and
// a value that is no duration or weight is refused.
func TestEffortAndWeight(t *testing.T) {
	d := newRepo(t, "")
	r, _ := openRepo(d)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--effort", "20m", "--weight", "Light")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "b")
	tk, _ := r.load("a")
	if tk.Effort != "20m" || tk.Weight != "light" || tk.Effort.Duration().Minutes() != 20 {
		t.Fatalf("effort %q weight %q", tk.Effort, tk.Weight)
	}
	if tk, _ := r.load("b"); tk.Effort != "" || tk.Weight != "" {
		t.Fatal("a ticket without them got some")
	}
	for v, want := range map[string]string{"90": "1h30m", "2h": "2h", "0.5h": "30m", "45s": "1m"} {
		sw(t, d, "", "ticket", "set", "a", "effort="+v)
		if tk, _ := r.load("a"); string(tk.Effort) != want {
			t.Errorf("effort=%s is %q, want %q", v, tk.Effort, want)
		}
	}
	out, c := sw(t, d, "", "ticket", "set", "a", "weight=huge")
	must(t, "REFUSED weight", out, c)
	out, c = sw(t, d, "", "ticket", "new", "--id", "c", "--title", "c", "--effort", "soon")
	must(t, "REFUSED effort", out, c)
	f := filepath.Join(t.TempDir(), "t.json")
	os.WriteFile(f, []byte(`[{"id": "d", "title": "d", "effort": 15, "weight": "heavy"}]`), 0o644)
	sw(t, d, "", "ticket", "import", f)
	if tk, _ := r.load("d"); tk.Effort != "15m" || tk.Weight != "heavy" {
		t.Fatalf("import: effort %q weight %q", tk.Effort, tk.Weight)
	}
	out, _ = sw(t, d, "", "ticket", "show", "d")
	if !strings.Contains(out, "15m") || !strings.Contains(out, "heavy") {
		t.Errorf("ticket show leaves them out:\n%s", out)
	}
}

// A ticket's effort level is one of Claude Code's, given with ticket new, set or an import and written in lower
// case; any other word is refused, and a level given as the time guess points to effort_level.
func TestEffortLevel(t *testing.T) {
	d := newRepo(t, "")
	r, _ := openRepo(d)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--effort-level", "XHigh")
	if tk, _ := r.load("a"); tk.EffortLevel != "xhigh" {
		t.Fatalf("effort_level %q", tk.EffortLevel)
	}
	sw(t, d, "", "ticket", "set", "a", "effort_level=low")
	if tk, _ := r.load("a"); tk.EffortLevel != "low" {
		t.Fatalf("set: effort_level %q", tk.EffortLevel)
	}
	sw(t, d, "", "ticket", "set", "a", "effort_level=")
	if tk, _ := r.load("a"); tk.EffortLevel != "" {
		t.Fatalf("cleared: effort_level %q", tk.EffortLevel)
	}
	out, c := sw(t, d, "", "ticket", "set", "a", "effort_level=hgih")
	must(t, "REFUSED effort_level", out, c)
	out, c = sw(t, d, "", "ticket", "new", "--id", "b", "--title", "b", "--effort", "high")
	must(t, "effort_level", out, c)
	f := filepath.Join(t.TempDir(), "t.json")
	os.WriteFile(f, []byte(`[{"id": "c", "title": "c", "effort_level": "max", "effort": "20m"}]`), 0o644)
	sw(t, d, "", "ticket", "import", f)
	if tk, _ := r.load("c"); tk.EffortLevel != "max" || tk.Effort != "20m" {
		t.Fatalf("import: effort_level %q effort %q", tk.EffortLevel, tk.Effort)
	}
}
