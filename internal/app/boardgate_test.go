package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
