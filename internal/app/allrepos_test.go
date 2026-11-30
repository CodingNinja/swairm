package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The board's All projects: one state over every repository with "repo/id" keys, ticket actions and details that
// reach the right repository through those keys, and lanes set on it go to every repository.
func TestBoardAllProjects(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	var rs []*Repo
	for range 2 {
		d := newRepo(t, `{"conduct": false}`)
		sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--scope", "src/a.go", "--milestone", "M1")
		sw(t, d, "", "ticket", "new", "--id", "b", "--title", "second", "--scope", "src/b.go", "--deps", "a")
		r, _ := openRepo(d)
		r.register()
		rs = append(rs, r)
	}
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
	state := func() boardState {
		var st boardState
		_, b := call("GET", "/api/state?repo=*", nil)
		if err := json.Unmarshal([]byte(b), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	st := state()
	if st.Repo != allRepos || len(st.Tickets) != 4 {
		t.Fatalf("All must hold every repository's tickets: %s %d", st.Repo, len(st.Tickets))
	}
	by := map[string]boardTicket{}
	for _, bt := range st.Tickets {
		by[bt.ID] = bt
	}
	n0, n1 := rs[0].Name(), rs[1].Name()
	if b, ok := by[n0+"/b"]; !ok || len(b.Deps) != 1 || b.Deps[0] != n0+"/a" {
		t.Fatalf("ids and deps carry their repository: %+v", by)
	}
	if a := by[n1+"/a"]; a.Milestone != n1+" · M1" {
		t.Fatalf("milestones carry their repository: %q", a.Milestone)
	}

	// A ticket's detail and an action reach the right repository.
	if c, _ := call("GET", "/api/ticket?repo=*&id="+url.QueryEscape(n1+"/a"), nil); c != 200 {
		t.Fatalf("detail under All: %d", c)
	}
	if c, out := call("POST", "/api/ticket/act", map[string]string{"repo": allRepos, "id": n1 + "/a", "act": "hold", "text": "wait for design"}); c != 200 {
		t.Fatalf("hold under All: %d %s", c, out)
	}
	if t1, _ := rs[1].load("a"); t1.State != Hold {
		t.Fatalf("the hold must land on %s: %s", n1, t1.State)
	}
	if t0, _ := rs[0].load("a"); t0.State == Hold {
		t.Fatal("the other repository's ticket must not change")
	}

	// Lanes on All: every repository.
	if c, out := call("POST", "/api/lanes", map[string]any{"repo": allRepos, "lanes": 3}); c != 200 {
		t.Fatalf("lanes on All: %d %s", c, out)
	}
	for _, r := range rs {
		if f, on := r.conductFlag(); !on || f.Lanes != 3 {
			t.Fatalf("%s must run 3 lanes: %v %d", r.Name(), on, f.Lanes)
		}
	}
	if st := state(); !st.Conduct || st.Lanes != 3 || st.On != 2 || st.Of != 2 {
		t.Fatalf("All shows the lanes at once: %v %d", st.Conduct, st.Lanes)
	}
	call("POST", "/api/lanes", map[string]any{"repo": allRepos, "lanes": 0})
	for _, r := range rs {
		if _, on := r.conductFlag(); on {
			t.Fatalf("%s must be off", r.Name())
		}
	}

	// The project menu lists each repository with its counts.
	_, b := call("GET", "/api/projects", nil)
	var ps []project
	json.Unmarshal([]byte(b), &ps)
	if len(ps) != 2 || ps[0].Total != 2 {
		t.Fatalf("projects: %s", b)
	}
}
