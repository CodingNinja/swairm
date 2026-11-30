package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The board's Settings window: it shows every setting with its help, type and source, saves changes through
// swairm config (a part of an object, a whole map, key= for the default), refuses a bad value without writing,
// and under All projects shows and sets only the machine's settings.
func TestBoardSettings(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false, "lanes": 2}`)
	r, _ := openRepo(d)
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	call := func(method, path string, body any) (int, string) {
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
		return resp.StatusCode, string(b)
	}
	view := func(repo string) map[string]settingView {
		c, b := call("GET", "/api/config?repo="+repo, nil)
		if c != 200 {
			t.Fatalf("GET /api/config: %d %s", c, b)
		}
		var v settingsView
		if err := json.Unmarshal([]byte(b), &v); err != nil {
			t.Fatal(err)
		}
		m := map[string]settingView{}
		for _, s := range v.Settings {
			m[s.Key] = s
		}
		return m
	}

	v := view(r.Name())
	if len(v) != len(settings()) {
		t.Fatalf("every setting must show: %d of %d", len(v), len(settings()))
	}
	if l := v["lanes"]; string(l.Raw) != "2" || l.Type.Kind != "int" || !strings.Contains(l.Help, "builders") {
		t.Fatalf("lanes: as written, its type and its help: %+v", l)
	}
	if c := v["conduct"]; c.Type.Kind != "bool" || string(c.Raw) != "false" {
		t.Fatalf("conduct: %+v", c)
	}
	if s := v["stuck"]; s.Type.Kind != "object" || len(s.Type.Fields) == 0 || s.Raw != nil || !strings.Contains(string(s.Value), `"job":30`) {
		t.Fatalf("stuck: its parts, unset, its defaults in effect: %+v", s)
	}
	if g := v["gate_rerun"]; g.Type.Kind != "map" || g.Type.Elem.Kind != "object" {
		t.Fatalf("gate_rerun: a map of rules: %+v", g.Type)
	}
	if m := v["merge_strategy"]; len(m.Type.Choices) != len(mergeStrategies) {
		t.Fatalf("merge_strategy offers its choices: %+v", m.Type)
	}
	if h := v["heavy_slots"]; !h.Machine {
		t.Fatal("heavy_slots is a machine setting")
	}

	// A save: a scalar, a part of an object, a whole map, and one back to its default.
	c, out := call("POST", "/api/config", map[string]any{"repo": r.Name(),
		"set": []string{"lanes=4", "stuck.job=45", `env={"GOFLAGS":"-mod=mod"}`, "conduct="}})
	if c != 200 || !strings.Contains(out, "SET lanes=4") {
		t.Fatalf("save: %d %s", c, out)
	}
	var file map[string]json.RawMessage
	b, _ := os.ReadFile(filepath.Join(d, "swairm.json"))
	json.Unmarshal(b, &file)
	if string(file["lanes"]) != "4" || compactJSON(file["stuck"]) != `{"job":45}` || compactJSON(file["env"]) != `{"GOFLAGS":"-mod=mod"}` {
		t.Fatalf("swairm.json after the save: %s", b)
	}
	if _, ok := file["conduct"]; ok {
		t.Fatalf("conduct= puts back its default: %s", b)
	}
	if cur, _, _ := repoByName(r.Name()); cur.Cfg.Lanes != 4 {
		t.Fatalf("the board reads the saved settings at once: lanes %d", cur.Cfg.Lanes)
	}

	// A bad value is refused and nothing is written.
	c, out = call("POST", "/api/config", map[string]any{"repo": r.Name(), "set": []string{"lanes=6", "max_tries=many"}})
	if c != http.StatusConflict || !strings.Contains(out, "BAD") {
		t.Fatalf("a bad value is refused: %d %s", c, out)
	}
	if b2, _ := os.ReadFile(filepath.Join(d, "swairm.json")); !bytes.Equal(b, b2) {
		t.Fatalf("a refused save writes nothing: %s", b2)
	}

	// All projects: the machine's settings only.
	all := view(allRepos)
	if _, ok := all["lanes"]; ok || !all["heavy_slots"].Machine {
		t.Fatalf("All shows only machine settings: %v", all)
	}
	if c, out := call("POST", "/api/config", map[string]any{"repo": allRepos, "set": []string{"heavy_slots=2"}}); c != 200 {
		t.Fatalf("a machine setting under All: %d %s", c, out)
	}
	if machineConfig().HeavySlots != 2 {
		t.Fatal("heavy_slots must be saved for the machine")
	}
	if c, _ := call("POST", "/api/config", map[string]any{"repo": allRepos, "set": []string{"lanes=3"}}); c == 200 {
		t.Fatal("a repository setting under All must be refused")
	}
}
