package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// compact is a stored value without the file's indenting.
func compact(v json.RawMessage) string {
	var b bytes.Buffer
	json.Compact(&b, v)
	return b.String()
}

// A ticket is a document: any key swairm does not read is the ticket's own. ticket new and ticket set take it, a
// rewrite keeps it, an empty value removes it, the builder's card names it and the opened card on the board gets
// it. A key swairm keeps itself is refused, so nothing is stored that would be read back as its field.
func TestTicketOwnKeys(t *testing.T) {
	d := newRepo(t, "")
	out, c := sw(t, d, "", "ticket", "new", "--id", "a", "--title", "A", "--size", "120", "--design", "two panes")
	must(t, "NEW a (the ticket's own: size, design)", out, c)
	out, c = sw(t, d, "", "ticket", "set", "a", "owner=sam", `tags=["x","y"]`, "read=docs/a.md", "priority=2")
	must(t, "(the ticket's own: owner, tags)", out, c)
	r, _ := openRepo(d)
	a, _ := r.load("a")
	for k, want := range map[string]string{"size": "120", "design": `"two panes"`, "owner": `"sam"`, "tags": `["x","y"]`} {
		if got := compact(a.Extra[k]); got != want {
			t.Fatalf("own key %s is %s, want %s", k, got, want)
		}
	}
	if strings.Join(a.Read, ",") != "docs/a.md" || a.Priority != 2 {
		t.Fatalf("swairm's keys beside them: read %v priority %d", a.Read, a.Priority)
	}

	sw(t, d, "", "ticket", "set", "a", "title=B", "owner=")
	a, _ = r.load("a")
	if _, ok := a.Extra["owner"]; ok || a.Title != "B" || string(a.Extra["design"]) != `"two panes"` {
		t.Fatalf("after a rewrite and owner=: title %q own %v", a.Title, ownNames(a.Extra))
	}
	out, _ = sw(t, d, "", "ticket", "show", "a")
	must(t, "two panes", out, 0)

	if out, c := sw(t, d, "", "ticket", "set", "a", "commit=abc"); c == 0 || !strings.Contains(out, "kept by swairm") {
		t.Fatalf("a key swairm keeps must be refused, got %d %q", c, out)
	}
	if out, c := sw(t, d, "", "ticket", "new", "--title", "X", "--state", "hold"); c == 0 || !strings.Contains(out, "kept by swairm") {
		t.Fatalf("a flag for a key swairm keeps must be refused, got %d %q", c, out)
	}
	if out, c := sw(t, d, "", "ticket", "set", "a", "accept.a1.nope=x"); c == 0 || !strings.Contains(out, "unknown key") {
		t.Fatalf("a malformed acceptance key is still an error, got %d %q", c, out)
	}

	out, _ = sw(t, d, "", "start", "a")
	must(t, "also on the ticket: design, size, tags (swairm ticket show a)", out, 0)
	t.Setenv("SWAIRM_HOME", t.TempDir())
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/ticket?repo=" + url.QueryEscape(r.Name()) + "&id=a")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `"more":{`) || !strings.Contains(string(body), `"design":"two panes"`) {
		t.Fatalf("the opened card does not get the ticket's own keys: %s", body)
	}
}

// An import that replaces a ticket's definition keeps everything that has happened to it (what it cost, the
// owner's watch setting) and starts the back-off afresh; deps, scope and read may be written "a,b" like labels; the
// new document's own keys are kept; an agent's import cannot watch a ticket.
func TestImportReplaceKeepsLiveState(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "dep", "--title", "dep")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "A")
	sw(t, d, "", "ticket", "set", "a", "watch=true")
	r, _ := openRepo(d)
	r.update("a", func(t *Ticket) error { t.Cost, t.Attempts = 1.5, 3; return nil })
	f := filepath.Join(t.TempDir(), "a.json")
	write(t, f, `{"id":"a","title":"A2","deps":"dep","scope":"x/**, y.txt","read":"docs/a.md","note":"kept"}`)
	out, c := sw(t, d, "", "ticket", "import", "--replace", f)
	must(t, "IMPORTED 1", out, c)
	a, _ := r.load("a")
	if a.Title != "A2" || a.Cost != 1.5 || !a.Watch || a.Attempts != 0 {
		t.Fatalf("after --replace: title %q cost %v watch %v attempts %d", a.Title, a.Cost, a.Watch, a.Attempts)
	}
	if strings.Join(a.Deps, "|") != "dep" || strings.Join(a.Scope, "|") != "x/**|y.txt" || strings.Join(a.Read, "|") != "docs/a.md" {
		t.Fatalf("lists written a,b: deps %v scope %v read %v", a.Deps, a.Scope, a.Read)
	}
	if string(a.Extra["note"]) != `"kept"` {
		t.Fatalf("the new document's own key: %v", ownNames(a.Extra))
	}

	g := filepath.Join(t.TempDir(), "b.json")
	write(t, g, `{"id":"b","title":"B","watch":true}`)
	t.Setenv("SWAIRM_AGENT", "1")
	out, _ = sw(t, d, "", "ticket", "import", g)
	must(t, "NOTE b: watch is the owner's to set", out, 0)
	if b, _ := r.load("b"); b.Watch {
		t.Fatal("an agent's import watched a ticket")
	}
}

// An epic keeps its own keys the same way.
func TestEpicOwnKeys(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "epic", "new", "Search", "--brief", "Find anything")
	out, c := sw(t, d, "", "epic", "set", "search", "owner=sam", "quarter=3")
	if c != 0 {
		t.Fatalf("an epic's own key: %d %s", c, out)
	}
	sw(t, d, "", "epic", "set", "search", "title=Search everything")
	r, _ := openRepo(d)
	var ep Epic
	if err := readJSON(r.epicFile("search"), &ep); err != nil {
		t.Fatal(err)
	}
	if ep.Title != "Search everything" || string(ep.Extra["owner"]) != `"sam"` || string(ep.Extra["quarter"]) != "3" {
		t.Fatalf("epic after a rewrite: %q %v", ep.Title, ownNames(ep.Extra))
	}
	if out, c := sw(t, d, "", "epic", "set", "search", "created=x"); c == 0 || !strings.Contains(out, "kept by swairm") {
		t.Fatalf("a key swairm keeps must be refused, got %d %q", c, out)
	}
}

// Clearing stored runtime fields must not restore them from unknown-key data.
func TestClearedRuntimeFieldsStayCleared(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "u", "--title", "example")
	r, _ := openRepo(d)
	r.update("u", func(t *Ticket) error {
		t.Refused, t.RefusedOn, t.Extra["size"] = 2, "a1", json.RawMessage(`"L"`)
		return nil
	})
	r.update("u", func(t *Ticket) error { t.Refused, t.RefusedOn = 0, ""; return nil })
	u, _ := r.load("u")
	if u.Refused != 0 || u.RefusedOn != "" {
		t.Fatalf("a cleared refused count came back: %d %q", u.Refused, u.RefusedOn)
	}
	if string(u.Extra["size"]) != `"L"` {
		t.Fatalf("an unknown key was lost on rewrite: %q", u.Extra["size"])
	}
	for k := range knownFields {
		if _, ok := u.Extra[k]; ok {
			t.Fatalf("the ticket's own key %s is kept as an unknown one", k)
		}
	}
}
