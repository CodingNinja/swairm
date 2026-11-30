package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// The board's ticket editor: ticket set as the owner, with what a builder works from fixed once the ticket has
// started and how it is filed open in any state (decision 0035).
func TestBoardTicketEdit(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	write(t, filepath.Join(d, "imp.json"), `[
	 {"id": "e1", "title": "Parse the tide table", "brief": "Reads it.", "scope": ["src/tide/**"], "accept": ["parses :: go test ./src/tide/..."]},
	 {"id": "e2", "title": "Draw the chart", "brief": "Draws it."},
	 {"id": "e3", "title": "Old work", "brief": "Done.", "state": "landed"}]`)
	out, code := sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	must(t, "IMPORTED 3", out, code)
	r, _ := openRepo(d)
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	edit := func(id string, set map[string]string) (int, string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"repo": r.Name(), "id": id, "set": set})
		req, _ := http.NewRequest("POST", srv.URL+"/api/ticket/edit", bytes.NewReader(b))
		req.Header.Set("X-Swairm", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.String()
	}

	// Before it starts, everything the board shows can change, a new check included.
	if c, out := edit("e1", map[string]string{"title": "Parse tide tables", "priority": "1", "labels": "data, tide",
		"brief": "Reads every table.", "scope": "src/tide/**,src/port/**", "deps": "e2", "accept.a1.run": "go test ./src/...",
		"accept.a2.text": "rejects a bad file", "accept.a2.run": "go test ./src/tide/ -run Bad"}); c != 200 {
		t.Fatalf("edit before start: %d %s", c, out)
	}
	e1, _ := r.load("e1")
	if e1.Title != "Parse tide tables" || e1.Priority != 1 || strings.Join(e1.Labels, ",") != "data,tide" ||
		e1.Brief != "Reads every table." || len(e1.Scope) != 2 || strings.Join(e1.Deps, ",") != "e2" ||
		len(e1.Accept) != 2 || e1.Accept[0].Run != "go test ./src/..." || e1.Accept[1].Text != "rejects a bad file" ||
		e1.Accept[1].Run != "go test ./src/tide/ -run Bad" {
		t.Fatalf("after the edit: %+v", e1)
	}

	// Once it is being built, what the builder works from is locked, with what to do instead; how it is filed is not.
	sw(t, d, "", "ticket", "set", "e2", "state=building")
	if c, out := edit("e2", map[string]string{"brief": "Draws it twice."}); c != 409 || !strings.Contains(out, "REFUSED brief") || !strings.Contains(out, "hold") {
		t.Fatalf("brief while building: %d %s", c, out)
	}
	if c, out := edit("e2", map[string]string{"accept.a1.text": "x"}); c != 409 || !strings.Contains(out, "being built") {
		t.Fatalf("a check while building: %d %s", c, out)
	}
	if c, out := edit("e2", map[string]string{"priority": "1", "labels": "ui", "title": "Draw the tide chart"}); c != 200 {
		t.Fatalf("filing while building: %d %s", c, out)
	}
	if e2, _ := r.load("e2"); e2.Brief != "Draws it." || e2.Priority != 1 || e2.Title != "Draw the tide chart" {
		t.Fatalf("e2 after the edits: %+v", e2)
	}

	// Finished work keeps what it asked; a key the board does not edit is refused; bad values are refused.
	if c, out := edit("e3", map[string]string{"brief": "More."}); c != 409 || !strings.Contains(out, "landed") {
		t.Fatalf("brief on a landed ticket: %d %s", c, out)
	}
	for _, set := range []map[string]string{{"state": "landed"}, {"priority": "7"}, {"title": " "}} {
		if c, out := edit("e1", set); c != 409 {
			t.Errorf("%v: want refused, got %d %s", set, c, out)
		}
	}
}
