package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// The board's state carries the repository's health findings except the ignored ones, and when the checks last ran.
func TestBoardHealthState(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	r, _ := openRepo(newRepo(t, `{"conduct": false}`))
	if st := r.boardState(); len(st.Health) != 0 || !st.HealthRan.IsZero() {
		t.Fatalf("before any run: %+v %v", st.Health, st.HealthRan)
	}
	ran := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	r.healthUpdate(func(h *HealthState) {
		h.Ran = ran
		h.Findings = []Finding{
			{ID: "made-up:one", Severity: "warn", Message: "first thing is off", Fix: "run fix-one"},
			{ID: "made-up:two", Severity: "info", Message: "second thing is off", Fix: "run fix-two"},
		}
		h.Ignored = []string{"made-up:two"}
	})
	st := r.boardState()
	if len(st.Health) != 1 || st.Health[0].ID != "made-up:one" || st.Health[0].Fix != "run fix-one" {
		t.Fatalf("an ignored finding must not show: %+v", st.Health)
	}
	if !st.HealthRan.Equal(ran) {
		t.Fatalf("last run %v, want %v", st.HealthRan, ran)
	}
	b, _ := json.Marshal(st)
	var back map[string]any
	json.Unmarshal(b, &back)
	if _, ok := back["health"]; !ok {
		t.Fatalf("the state's JSON has no health: %s", b)
	}
}

// POST /api/health/ignore is doctor --ignore and /api/health/check is doctor: both need the X-Swairm header.
func TestBoardHealthActions(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	post := func(path string, body any, hdr bool) (int, string) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", srv.URL+path, bytes.NewReader(b))
		if hdr {
			req.Header.Set("X-Swairm", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	// A typo in swairm.json is a real finding of the unknown-key check.
	r, _ := openRepo(newRepo(t, `{"conduct": false, "gatee": "true"}`))
	r.register()
	repo := map[string]string{"repo": r.Name()}
	if c, _ := post("/api/health/check", repo, false); c != http.StatusForbidden {
		t.Fatalf("check without the header: %d", c)
	}
	if c, _ := post("/api/health/ignore", map[string]string{"repo": r.Name(), "id": "x"}, false); c != http.StatusForbidden {
		t.Fatalf("ignore without the header: %d", c)
	}
	if h := r.healthState(); len(h.Ignored) != 0 || !h.Ran.IsZero() {
		t.Fatalf("a refused call changed health.json: %+v", h)
	}
	if c, out := post("/api/health/check", repo, true); c != 200 || !strings.Contains(out, "CHECKED") {
		t.Fatalf("check now: %d %s", c, out)
	}
	st := r.boardState()
	if !slices.ContainsFunc(st.Health, func(f Finding) bool { return f.ID == "unknown-key:gatee" }) || st.HealthRan.IsZero() {
		t.Fatalf("after Check now: %+v ran %v", st.Health, st.HealthRan)
	}
	if c, _ := post("/api/health/ignore", repo, true); c != http.StatusBadRequest {
		t.Fatalf("ignore without an id: %d", c)
	}
	if c, out := post("/api/health/ignore", map[string]string{"repo": r.Name(), "id": "unknown-key:gatee"}, true); c != 200 || !strings.Contains(out, "IGNORED") {
		t.Fatalf("ignore: %d %s", c, out)
	}
	if !slices.Contains(r.healthState().Ignored, "unknown-key:gatee") {
		t.Fatalf("not in health.json's ignored: %+v", r.healthState())
	}
	if st := r.boardState(); slices.ContainsFunc(st.Health, func(f Finding) bool { return f.ID == "unknown-key:gatee" }) {
		t.Fatalf("an ignored finding still shows: %+v", st.Health)
	}
	if c, out := post("/api/health/check", map[string]string{"repo": "no-such"}, true); c != http.StatusNotFound {
		t.Fatalf("unknown repository: %d %s", c, out)
	}
}

// Under All projects the board's health is every repository's findings, each with its repository; Ignore takes
// "repo/id" and Check now checks every repository. A single repository's board holds only its own.
func TestBoardHealthAllProjects(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	var rs []*Repo
	for i := range 2 {
		r, _ := openRepo(newRepo(t, `{"conduct": false}`))
		r.register()
		ran := time.Now().Add(-time.Duration(i+1) * time.Hour).Truncate(time.Second)
		r.healthUpdate(func(h *HealthState) {
			h.Ran = ran
			h.Findings = []Finding{{ID: "made-up:x", Severity: "warn", Message: "thing is off", Fix: "run fix"}}
		})
		rs = append(rs, r)
	}
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	call := func(method, path string, body any) string {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		req.Header.Set("X-Swairm", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	state := func(repo string) boardState {
		var st boardState
		if err := json.Unmarshal([]byte(call("GET", "/api/state?repo="+repo, nil)), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := state(rs[0].Name()); len(st.Health) != 1 || st.Health[0].Repo != "" {
		t.Fatalf("one repository's board holds only its own findings: %+v", st.Health)
	}
	st := state(allRepos)
	if len(st.Health) != 2 || st.Health[0].Repo == st.Health[1].Repo || st.Health[0].Repo == "" {
		t.Fatalf("All must hold every repository's findings, each named: %+v", st.Health)
	}
	if want := rs[1].healthState().Ran; !st.HealthRan.Equal(want) {
		t.Fatalf("All's last run %v, want the oldest %v", st.HealthRan, want)
	}
	if out := call("POST", "/api/health/ignore", map[string]string{"repo": allRepos, "id": rs[1].Name() + "/made-up:x"}); !strings.Contains(out, "IGNORED") {
		t.Fatalf("ignore under All: %s", out)
	}
	if !slices.Contains(rs[1].healthState().Ignored, "made-up:x") || len(rs[0].healthState().Ignored) != 0 {
		t.Fatalf("ignore under All must reach only its repository: %+v %+v", rs[0].healthState(), rs[1].healthState())
	}
	if st := state(allRepos); len(st.Health) != 1 || st.Health[0].Repo != rs[0].Name() {
		t.Fatalf("after ignore: %+v", st.Health)
	}
	before := time.Now()
	if out := call("POST", "/api/health/check", map[string]string{"repo": allRepos}); !strings.Contains(out, "CHECKED") {
		t.Fatalf("check under All: %s", out)
	}
	for _, r := range rs {
		if r.healthState().Ran.Before(before.Truncate(time.Second)) {
			t.Fatalf("check under All must check %s", r.Name())
		}
	}
}
