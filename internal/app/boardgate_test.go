package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// The board's "Run gate now" button: POST /api/gate starts the gate job once, says so when one is running, says
// when there is no gate command, and needs the X-Swairm header.
func TestBoardGateButton(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	post := func(r *Repo, hdr bool) (int, string) {
		body, _ := json.Marshal(map[string]string{"repo": r.Name()})
		req, _ := http.NewRequest("POST", srv.URL+"/api/gate", bytes.NewReader(body))
		if hdr {
			req.Header.Set("X-Swairm", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	open := func(cfg string) *Repo {
		r, _ := openRepo(newRepo(t, cfg))
		r.register()
		return r
	}
	none, gated := open(`{"conduct": false}`), open(`{"conduct": false, "gate": "true"}`)
	if c, _ := post(gated, false); c != http.StatusForbidden {
		t.Fatalf("no X-Swairm header: %d", c)
	}
	if c, out := post(none, true); c != 200 || !strings.Contains(out, "NO GATE") {
		t.Fatalf("no gate command: %d %s", c, out)
	}
	if c, out := post(gated, true); c != 200 || !strings.Contains(out, "STARTED gate") {
		t.Fatalf("first press: %d %s", c, out)
	}
	if _, err := gated.job("gate"); err != nil {
		t.Fatalf("no gate job after STARTED: %v", err)
	}
	// A gate already running (its pid is alive) is not started again.
	gated.gateUpdate(func(g *GateState) { g.Pid = os.Getpid() })
	if c, out := post(gated, true); c != 200 || !strings.Contains(out, "RUNNING") {
		t.Fatalf("while running: %d %s", c, out)
	}
}

// The board's gate mode menu: POST /api/gate/mode sets a mode and its value for one repository or, under All
// projects, for every repository that has a gate; the state says what is in force, "mixed" when projects differ.
func TestBoardGateMode(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	call := func(method, path string, body any, hdr bool) (int, string) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		if hdr {
			req.Header.Set("X-Swairm", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	state := func(repo string) boardState {
		var st boardState
		_, b := call("GET", "/api/state?repo="+url.QueryEscape(repo), nil, true)
		if err := json.Unmarshal([]byte(b), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	open := func(cfg string) *Repo {
		r, _ := openRepo(newRepo(t, cfg))
		r.register()
		return r
	}
	a, b, none := open(`{"conduct": false, "gate": "true"}`), open(`{"conduct": false, "gate": "true"}`), open(`{"conduct": false}`)
	mode := func(repo string, in map[string]any, hdr bool) (int, string) {
		in["repo"] = repo
		return call("POST", "/api/gate/mode", in, hdr)
	}

	if st := state(a.Name()); st.GateMode == nil || st.GateMode.Mode != "schedule" || st.GateWhen != "daily at 03:00" {
		t.Fatalf("a repository with a gate: %+v %q", st.GateMode, st.GateWhen)
	}
	if st := state(none.Name()); st.GateMode != nil || st.GateWhen != "" {
		t.Fatalf("no gate command, no mode: %+v %q", st.GateMode, st.GateWhen)
	}
	if c, _ := mode(a.Name(), map[string]any{"mode": "idle"}, false); c != http.StatusForbidden {
		t.Fatalf("no X-Swairm header: %d", c)
	}
	if c, out := mode(a.Name(), map[string]any{"mode": "hourly"}, true); c != http.StatusBadRequest || !strings.Contains(out, "schedule, idle, every, manual") {
		t.Fatalf("an unknown mode: %d %s", c, out)
	}
	if c, _ := mode(a.Name(), map[string]any{"mode": "idle", "load": 5000}, true); c != http.StatusBadRequest {
		t.Fatalf("a load out of range: %d", c)
	}
	if c, _ := mode(none.Name(), map[string]any{"mode": "idle"}, true); c != http.StatusBadRequest {
		t.Fatalf("a repository without a gate: %d", c)
	}
	if c, _ := mode("no-such-repo", map[string]any{"mode": "idle"}, true); c != http.StatusNotFound {
		t.Fatalf("an unknown repository: %d", c)
	}
	if c, out := mode(a.Name(), map[string]any{"mode": "idle", "load": 40}, true); c != 200 || !strings.Contains(out, `"when":"when load is under 40%"`) {
		t.Fatalf("idle under 40: %d %s", c, out)
	}
	if st := state(a.Name()); *st.GateMode != (GateMode{Mode: "idle", At: "03:00", Load: 40, Every: 5}) || st.GateWhen != "when load is under 40%" {
		t.Fatalf("after the pick: %+v %q", st.GateMode, st.GateWhen)
	}
	if st := state(allRepos); !st.GateOn || st.GateMode.Mode != "mixed" || st.GateWhen != "differs by project" {
		t.Fatalf("All with two modes: %+v %q", st.GateMode, st.GateWhen)
	}

	// All projects: every repository with a gate gets it, one without is passed over.
	if c, out := mode(allRepos, map[string]any{"mode": "every", "every": 3}, true); c != 200 || !strings.Contains(out, "every 3 landings") {
		t.Fatalf("every 3 for all: %d %s", c, out)
	}
	for _, r := range []*Repo{a, b} {
		if m := r.gateMode(); m.Mode != "every" || m.Every != 3 {
			t.Fatalf("%s after All: %+v", r.Name(), m)
		}
	}
	if none.gateState().Picked != nil {
		t.Fatal("a repository without a gate was given a mode")
	}
	if st := state(allRepos); st.GateMode.Mode != "every" || st.GateWhen != "every 3 landings" {
		t.Fatalf("All with one mode: %+v %q", st.GateMode, st.GateWhen)
	}
	// Run gate now belongs to one project.
	if c, out := call("POST", "/api/gate", map[string]any{"repo": allRepos}, true); c != 200 || !strings.Contains(out, "Pick a project") {
		t.Fatalf("Run gate now under All: %d %s", c, out)
	}
}
