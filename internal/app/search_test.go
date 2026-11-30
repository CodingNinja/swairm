package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestWordFinds(t *testing.T) {
	// The forms of one word find each other.
	for _, p := range [][2]string{{"ticket", "tickets"}, {"landing", "landed"}, {"parse", "parsing"}, {"parser", "parsing"},
		{"builders", "building"}, {"retry", "retries"}, {"fix", "fixes"}, {"stopped", "stops"}, {"filters", "filtering"},
		{"job", "jobs"}, {"ui", "ui"}} {
		if !wordFinds(p[0], p[1]) || !wordFinds(p[1], p[0]) {
			t.Errorf("%s and %s are one word (stems %s, %s)", p[0], p[1], stem(p[0]), stem(p[1]))
		}
	}
	// A word of four letters or more finds a word it begins, and is not found by it.
	for _, p := range [][2]string{{"config", "configuration"}, {"cancel", "cancelled"}, {"time", "timeout"}} {
		if !wordFinds(p[0], p[1]) || wordFinds(p[1], p[0]) {
			t.Errorf("%s finds %s, and %s does not find %s", p[0], p[1], p[1], p[0])
		}
	}
	for _, p := range [][2]string{{"board", "boat"}, {"test", "text"}, {"comment", "commit"}, {"command", "common"},
		{"ui", "build"}, {"use", "user"}, {"the", "then"}} {
		if wordFinds(p[0], p[1]) || wordFinds(p[1], p[0]) {
			t.Errorf("%s and %s are two words (stems %s, %s)", p[0], p[1], stem(p[0]), stem(p[1]))
		}
	}
}

func TestTicketSearch(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	write(t, filepath.Join(d, "imp.json"), `[
	 {"id": "s1", "title": "Add the tide table parser", "milestone": "M1", "brief": "Reads a tide table from a file.", "scope": ["src/tide/**"]},
	 {"id": "s2", "title": "Add a chart view", "brief": "A page for the heights. It draws the parsed tides as a chart, one day to a row.", "state": "landed"},
	 {"id": "s3", "title": "Add a settings page", "brief": "Units and the home port.", "state": "cancelled", "design": "one column, like the chart"},
	 {"id": "s4", "title": "Add the moon phase", "brief": "From the date."},
	 {"id": "s5", "title": "Add sunrise times", "brief": "From the date and the place.", "accept": ["prints sunrise :: go test ./src/sun/..."]}]`)
	out, code := sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	must(t, "IMPORTED 5", out, code)
	search := func(args ...string) []string {
		t.Helper()
		out, code := sw(t, d, "", append([]string{"ticket", "search"}, args...)...)
		if code != 0 {
			t.Fatalf("ticket search %v: exit %d\n%s", args, code, out)
		}
		return strings.Split(strings.TrimSpace(out), "\n")
	}
	ids := func(lines []string) string {
		var s []string
		for _, l := range lines {
			s = append(s, strings.Fields(l)[0])
		}
		return strings.Join(s, " ")
	}

	// Other forms of the title's words find it; a ticket that has them only in its brief comes after, in any
	// state, with the text around the word.
	got := search("parsing", "tides")
	if ids(got) != "s1 s2" {
		t.Fatalf("parsing tides: want s1 then s2, got:\n%s", strings.Join(got, "\n"))
	}
	if !strings.Contains(got[0], "ready") || !strings.Contains(got[0], "M1") || strings.Contains(got[0], "|") {
		t.Errorf("a title match is the list's line and no more: %s", got[0])
	}
	if !strings.Contains(got[1], "landed") || !strings.Contains(got[1], "| brief: …for the heights. It draws the parsed tides as a chart, one day to a row.") {
		t.Errorf("a landed ticket found in its brief: %s", got[1])
	}
	if one := search("parsing tides"); ids(one) != "s1 s2" {
		t.Errorf("the words in one argument: %v", one)
	}

	// A word every ticket has brings none of them in, beside a word one ticket has or a word none has. A word
	// one ticket has still finds it beside a word none has.
	if got = search("add", "moon"); ids(got) != "s4" {
		t.Errorf("add moon: want s4 only, got:\n%s", strings.Join(got, "\n"))
	}
	if got = search("add", "submarine"); ids(got) != "NONE" {
		t.Errorf("add submarine: want NONE, got:\n%s", strings.Join(got, "\n"))
	}
	if got = search("moon", "submarine"); ids(got) != "s4" {
		t.Errorf("moon submarine: want s4, got:\n%s", strings.Join(got, "\n"))
	}

	// A cancelled ticket by a key of its own, a check's command, a path in a scope, a note in the log.
	if got = search("column"); ids(got) != "s3" || !strings.Contains(got[0], "cancelled") || !strings.Contains(got[0], "| design: one column, like the chart") {
		t.Errorf("column: %v", got)
	}
	if got = search("src/sun"); ids(got) != "s5" || !strings.Contains(got[0], "| accept: prints sunrise :: go test ./src/sun/...") {
		t.Errorf("src/sun: %v", got)
	}
	r, _ := openRepo(d)
	if _, err := r.update("s4", func(tk *Ticket) error {
		tk.Log = append(tk.Log, Note{Text: "phase is off by one day at the equinox; next: the lookup table"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got = search("equinox"); ids(got) != "s4" || !strings.Contains(got[0], "| log: …is off by one day at the equinox; next: the lookup table") {
		t.Errorf("equinox: %v", got)
	}

	// More than the limit says how many are left; nothing found says NONE; no words is a usage error.
	if got = search("--limit", "2", "date", "page"); len(got) != 3 || got[2] != "MORE 2 not shown: add a word or --limit N" {
		t.Errorf("--limit 2: %v", got)
	}
	if got = search("submarine"); len(got) != 1 || got[0] != "NONE" {
		t.Errorf("submarine: %v", got)
	}
	for _, args := range [][]string{{}, {"--limit", "0", "tide"}, {"--state", "landed", "tide"}} {
		if out, code := sw(t, d, "", append([]string{"ticket", "search"}, args...)...); code != 2 || !strings.Contains(out, "usage: swairm ticket search") {
			t.Errorf("ticket search %v: want usage, got exit %d:\n%s", args, code, out)
		}
	}
}

// The board's search lists what ticket search lists, in its order, with why's parts; under All projects the keys are
// "repo/id".
func TestSearchAPI(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	write(t, filepath.Join(d, "imp.json"), `[
	 {"id": "s1", "title": "Add the tide table parser", "brief": "Reads a tide table from a file."},
	 {"id": "s2", "title": "Add a chart view", "brief": "It draws the parsed tides as a chart.", "state": "landed"},
	 {"id": "s3", "title": "Add the moon phase", "brief": "From the date."}]`)
	out, code := sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	must(t, "IMPORTED 3", out, code)
	r, _ := openRepo(d)
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	get := func(repo, q string) (res struct {
		Hits []searchResult `json:"hits"`
		More int            `json:"more"`
	}) {
		t.Helper()
		resp, err := http.Get(srv.URL + "/api/search?repo=" + url.QueryEscape(repo) + "&q=" + url.QueryEscape(q))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := get(r.Name(), "parsing tides")
	if len(res.Hits) != 2 || res.Hits[0].ID != "s1" || res.Hits[1].ID != "s2" || res.Hits[0].Field != "" ||
		res.Hits[1].Field != "brief" || !strings.Contains(res.Hits[1].Text, "parsed tides") {
		t.Fatalf("parsing tides: %+v", res)
	}
	if res = get(allRepos, "moon"); len(res.Hits) != 1 || res.Hits[0].ID != r.Name()+"/s3" {
		t.Fatalf("moon under All projects: %+v", res)
	}
	if res = get(r.Name(), "submarine"); len(res.Hits) != 0 || res.More != 0 {
		t.Fatalf("submarine: %+v", res)
	}
}
