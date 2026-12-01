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
