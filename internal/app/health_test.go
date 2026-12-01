package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// healthRepo is a made-up repository with its own machine home, and only the given checks registered.
func healthRepo(t *testing.T, cfg string, checks ...healthCheck) (string, *Repo) {
	t.Helper()
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, cfg)
	sw(t, d, "", "status") // registers it
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	if checks != nil {
		old := healthChecks
		healthChecks = checks
		t.Cleanup(func() { healthChecks = old })
	}
	return d, r
}

func fakeCheck(name string, n int) healthCheck {
	return healthCheck{name, func(r *Repo) []Finding {
		var fs []Finding
		for i := range n {
			fs = append(fs, Finding{ID: fmt.Sprintf("s%d", i), Message: fmt.Sprintf("thing %d is off", i), Fix: fmt.Sprintf("swairm config x=%d", i)})
		}
		return fs
	}}
}

func TestHealthRunStoresFindings(t *testing.T) {
	_, r := healthRepo(t, `{"conduct": false}`, fakeCheck("fake", 2), fakeCheck("many", healthMax+5))
	r.runHealth(false)
	h := r.healthState()
	if h.Ran.IsZero() || len(h.Findings) != 2+healthMax+1 {
		t.Fatalf("stored: %+v", h)
	}
	f := h.Findings[0]
	if f.ID != "fake:s0" || f.Severity != "warn" || f.Message != "thing 0 is off" || f.Fix != "swairm config x=0" || f.First.IsZero() {
		t.Fatalf("first finding: %+v", f)
	}
	if last := h.Findings[len(h.Findings)-1]; last.ID != "many:more" || last.Severity != "info" || !strings.Contains(last.Message, "and 5 more") {
		t.Fatalf("the cap: %+v", last)
	}
	if !fileExists(r.p("health.json")) {
		t.Fatal("no health.json under .git/swarm")
	}
	first := f.First
	time.Sleep(10 * time.Millisecond)
	r.runHealth(false)
	if got := r.healthState().Findings[0].First; !got.Equal(first) {
		t.Fatalf("first seen moved from %v to %v", first, got)
	}
}

func TestHealthDoctorLines(t *testing.T) {
	d, _ := healthRepo(t, `{"conduct": false, "gate": "true"}`)
	out, _ := sw(t, d, "", "doctor")
	if strings.Contains(out, "HEALTH") {
		t.Fatalf("a clean repository printed findings:\n%s", out)
	}
	write(t, filepath.Join(d, "swairm.json"), `{"conduct": false, "gate": "true", "shraed": ["*.lock"]}`)
	out, _ = sw(t, d, "", "doctor")
	must(t, `HEALTH unknown-key:shraed swairm.json has "shraed", which swairm does not know, so it does nothing (nearest known: shared). fix: in swairm.json rename "shraed" to "shared", or remove it`, out, 0)
	must(t, "HEALTH main-changed:main the main checkout has 1 changed file(s) on main; landings stop if they touch the same files. fix: ", out, 0)
	if strings.Index(out, "OK nothing to fix") > strings.Index(out, "HEALTH") {
		t.Fatalf("findings come after doctor's own output:\n%s", out)
	}
	if strings.Contains(out, "WARN the main checkout") {
		t.Fatalf("the old warning is still printed:\n%s", out)
	}
}

func TestHealthDue(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		ran, gate time.Time
		due       bool
	}{
		{time.Time{}, time.Time{}, true},
		{now.Add(-23 * time.Hour), time.Time{}, false},
		{now.Add(-24 * time.Hour), time.Time{}, true},
		{now.Add(-time.Hour), now.Add(-2 * time.Hour), false},
		{now.Add(-time.Hour), now.Add(-time.Minute), true},
	} {
		if got := healthDue(HealthState{Ran: c.ran}, c.gate, now); got != c.due {
			t.Errorf("ran %v gate %v: due %v, want %v", c.ran, c.gate, got, c.due)
		}
	}

	// A check that fails is one info finding; the others still run.
	boom := healthCheck{"boom", func(r *Repo) []Finding { panic("no such file") }}
	_, r := healthRepo(t, `{"conduct": false}`, boom, fakeCheck("fake", 1))
	healthPass(now)
	h := r.healthState()
	if len(h.Findings) != 2 || h.Findings[0].ID != "boom:error" || h.Findings[0].Severity != "info" ||
		!strings.Contains(h.Findings[0].Message, "no such file") || h.Findings[1].ID != "fake:s0" {
		t.Fatalf("the daemon's pass: %+v", h)
	}
	// Not due again until a day has passed or the gate has run.
	ran := h.Ran
	healthPass(now.Add(time.Hour))
	if !r.healthState().Ran.Equal(ran) {
		t.Fatal("ran again within the day")
	}
	r.gateUpdate(func(g *GateState) { g.Ran = time.Now() })
	healthPass(time.Now())
	if r.healthState().Ran.Equal(ran) {
		t.Fatal("did not run after a gate run")
	}
}

func TestHealthNotifiesNewOnly(t *testing.T) {
	if !slices.Contains(defaultNotifyTags(), "health") {
		t.Fatal("health is not in the standard profile")
	}
	_, calls, seen := heraldStub(t)
	_, r := healthRepo(t, `{"conduct": false, "shraed": [], "gaet": "x"}`, healthCheck{"unknown-key", checkUnknownKeys})
	if _, fresh := r.runHealth(true); len(fresh) != 2 {
		t.Fatalf("new findings: %+v", fresh)
	}
	seen("Swarm: 2 new health finding(s)", `swairm.json has "gaet"`, "--thread swairm-"+r.Name())
	if _, fresh := r.runHealth(true); len(fresh) != 0 {
		t.Fatalf("the same findings again are new: %+v", fresh)
	}
	time.Sleep(200 * time.Millisecond)
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "health finding") != 1 {
		t.Fatalf("notified more than once:\n%s", b)
	}
}

func TestHealthIgnore(t *testing.T) {
	_, calls, _ := heraldStub(t)
	d, r := healthRepo(t, `{"conduct": false, "gate": "true", "shraed": []}`)
	out, code := sw(t, d, "", "doctor", "--ignore", "unknown-key:shraed")
	must(t, "IGNORED unknown-key:shraed", out, code)
	out, _ = sw(t, d, "", "doctor")
	if strings.Contains(out, "HEALTH unknown-key:shraed") {
		t.Fatalf("an ignored finding is printed:\n%s", out)
	}
	r.healthUpdate(func(h *HealthState) { h.Findings = nil }) // as if never seen: it would be new
	if _, fresh := r.runHealth(true); len(fresh) != 0 {
		t.Fatalf("an ignored finding is new: %+v", fresh)
	}
	time.Sleep(200 * time.Millisecond)
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "health finding") {
		t.Fatalf("an ignored finding was notified:\n%s", b)
	}
	out, _ = sw(t, d, "", "doctor", "--ignored")
	must(t, "IGNORED unknown-key:shraed", out, 0)
}

func TestHealthUnknownKeys(t *testing.T) {
	_, r := healthRepo(t, `{"conduct": false, "shraed": [], "gate": "true", "heavy_slots": 2, "stale_minuts": 5}`)
	fs := checkUnknownKeys(r)
	ids := []string{}
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	if !slices.Equal(ids, []string{"heavy_slots", "shraed", "stale_minuts"}) {
		t.Fatalf("findings: %+v", fs)
	}
	if !strings.Contains(fs[1].Message, `"shraed"`) || !strings.Contains(fs[1].Message, "nearest known: shared") || !strings.Contains(fs[1].Fix, `rename "shraed" to "shared"`) {
		t.Fatalf("shraed: %+v", fs[1])
	}
	if !strings.Contains(fs[2].Message, "nearest known: stale_minutes") {
		t.Fatalf("stale_minuts: %+v", fs[2])
	}
	if !strings.Contains(fs[0].Fix, "swairm config heavy_slots=") {
		t.Fatalf("a machine key: %+v", fs[0])
	}
}

func healthCalls(t *testing.T, calls string) int {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	b, _ := os.ReadFile(calls)
	return strings.Count(string(b), "health finding")
}

func TestHealthAgentDoctorNotifies(t *testing.T) {
	_, calls, seen := heraldStub(t)
	d, r := healthRepo(t, `{"conduct": false, "shraed": []}`, healthCheck{"unknown-key", checkUnknownKeys})
	t.Setenv("SWAIRM_AGENT", "builder-x")
	out, code := sw(t, d, "", "doctor")
	must(t, "HEALTH unknown-key:shraed", out, code)
	seen("Swarm: 1 new health finding(s)", `swairm.json has "shraed"`, "--thread swairm-"+r.Name())
	sw(t, d, "", "doctor")
	if n := healthCalls(t, calls); n != 1 {
		t.Fatalf("the same findings again notified: %d calls", n)
	}
	if _, fresh := r.runHealth(true); len(fresh) != 0 {
		t.Fatalf("the daemon's run finds the agent's findings new: %+v", fresh)
	}
}

func TestHealthOwnerDoctorQuiet(t *testing.T) {
	_, calls, _ := heraldStub(t)
	d, r := healthRepo(t, `{"conduct": false, "shraed": [], "gaet": "x"}`, healthCheck{"unknown-key", checkUnknownKeys})
	t.Setenv("SWAIRM_AGENT", "")
	sw(t, d, "", "doctor", "--ignore", "unknown-key:gaet")
	out, code := sw(t, d, "", "doctor")
	must(t, "HEALTH unknown-key:shraed", out, code)
	if strings.Contains(out, "unknown-key:gaet") {
		t.Fatalf("an ignored finding is printed:\n%s", out)
	}
	if got := r.healthState().Findings; len(got) != 2 {
		t.Fatalf("findings not recorded: %+v", got)
	}
	// An agent's doctor with nothing new, and the ignored finding, notify nobody either.
	t.Setenv("SWAIRM_AGENT", "builder-x")
	sw(t, d, "", "doctor")
	if n := healthCalls(t, calls); n != 0 {
		t.Fatalf("notified %d times", n)
	}
}
