package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The header's Phone control: GET /api/rc gives each phase and nothing private, POST is swairm rc on|off and a retry
// for the owner's page alone, and the board's state carries the little the header shows.
func TestBoardRC(t *testing.T) {
	f := newRCFake(t)
	f.onPath()
	h := boardHandler()
	call := func(method, path, body string, hdr, peer bool) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if hdr {
			req.Header.Set("X-Swairm", "1")
		}
		if peer {
			req = req.WithContext(context.WithValue(req.Context(), peerKey{}, Peer{Name: "other"}))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		b, _ := io.ReadAll(w.Result().Body)
		if low := strings.ToLower(string(b)); strings.Contains(low, "private") || strings.Contains(low, "@") {
			t.Fatalf("%s %s shows what is private:\n%s", method, path, b)
		}
		return w.Code, string(b)
	}
	get := func() (d boardRCFull) {
		t.Helper()
		code, b := call("GET", "/api/rc", "", false, false)
		if code != 200 || json.Unmarshal([]byte(b), &d) != nil {
			t.Fatalf("GET: %d %s", code, b)
		}
		return d
	}
	post := func(want int, out, body string) {
		t.Helper()
		if code, b := call("POST", "/api/rc", body, true, false); code != want || !strings.Contains(b, out) {
			t.Fatalf("POST %s: %d %s, want %d %q", body, code, b, want, out)
		}
	}

	if d := get(); d.Phase != rcOff || d.Name != rcName() || d.Machine != machineName() || d.Link != "" {
		t.Fatalf("off: %+v", d)
	}

	// Nobody refused may change anything.
	for _, c := range []struct{ hdr, peer bool }{{false, false}, {true, true}} {
		if code, b := call("POST", "/api/rc", `{"on":true}`, c.hdr, c.peer); code != http.StatusForbidden {
			t.Fatalf("POST with %+v: %d %s", c, code, b)
		}
	}
	if code, b := call("POST", "/api/config", `{"repo":"*","set":["rc=true"]}`, true, true); code != http.StatusForbidden {
		t.Fatalf("a paired machine's rc setting: %d %s", code, b)
	}
	if code, _ := call("GET", "/api/rc", "", false, true); code != 200 {
		t.Fatalf("a paired machine may look: %d", code)
	}
	if *machineConfig().RC || f.starts() != 0 {
		t.Fatal("a refused request turned it on")
	}
	post(400, "required", `{}`)

	// The first on: Claude Code asks, and only a terminal can answer.
	f.ends("Error: Workspace not trusted. me@private.example")
	stop := f.loop()
	post(200, "run swairm rc on in a terminal, once", `{"on":true}`)
	if d := get(); d.Phase != rcNeedsYou || d.Fix != "swairm rc on" || d.Why == "" || d.Retry.IsZero() {
		t.Fatalf("needs you: %+v", d)
	}
	starts := f.starts()
	f.serves(rcTestLink+"\n", "exit 0")
	post(200, "RETRYING", `{"retry":true}`)
	waitUntil(t, "on after a retry", func() bool { return readRC().Phase == rcOn })
	if f.starts() != starts+1 {
		t.Fatalf("%d starts, want %d", f.starts(), starts+1)
	}
	if d := get(); d.Link != rcTestLink || d.Sessions != 0 || d.Watching || !d.Tells {
		t.Fatalf("on: %+v", d)
	}
	updateRCSession("one", func(s *rcSession) { s.At, s.Watching = readRC().Started, true })
	writeJSON(rcEventDir()+"/1.json", rcEvent{Project: "gone", Kind: "message", Text: "me@private.example"})
	if d := get(); d.Sessions != 1 || !d.Watching || d.Waiting != 0 { // an event of no project is dropped
		t.Fatalf("watched: %+v", d)
	}

	// Every board state carries it, one project's, All projects' and none's.
	state := func(path string) {
		t.Helper()
		var st boardState
		_, b := call("GET", path, "", false, false)
		if err := json.Unmarshal([]byte(b), &st); err != nil || st.RC.Phase != rcOn || st.RC.Link != rcTestLink {
			t.Fatalf("%s: %v %+v", path, err, st.RC)
		}
	}
	state("/api/state")
	r, _ := openRepo(newRepo(t, `{"conduct": false}`))
	r.register()
	state("/api/state?repo=" + r.Name())
	stateCache.Delete(allRepos) // another test's All projects may still be cached
	state("/api/state?repo=" + allRepos)

	pid := readRC().Pid
	post(200, "OFF", `{"on":false}`)
	waitUntil(t, "the server stopped", func() bool { return !alive(pid) && readRC().Phase == rcOff })
	if d := get(); d.Phase != rcOff || d.Link != "" {
		t.Fatalf("off again: %+v", d)
	}

	stop()
	now := rcState{Phase: rcWaiting, Why: "no network", Retry: readRC().Started.Add(1)}
	sw(t, t.TempDir(), "", "config", "rc=true")
	updateRC(func(r *rcState) { *r = now })
	if d := get(); d.Phase != rcWaiting || d.Why != "no network" {
		t.Fatalf("waiting: %+v", d)
	}
	updateRC(func(r *rcState) { *r = rcState{Phase: rcStarting} })
	if d := get(); d.Phase != rcStarting {
		t.Fatalf("starting: %+v", d)
	}
}
