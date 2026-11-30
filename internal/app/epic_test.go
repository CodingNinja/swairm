package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEpicsLabelsTypesGroupTickets(t *testing.T) {
	d := newRepo(t, `{"conduct": false, "areas": {"ui": ["web/ui/**"], "backend": ["server/**"]}}`)

	// A feature needs a description: a ticket cannot make a new epic, and epic new refuses one with no brief. A name
	// with spaces becomes its id and title.
	out, code := sw(t, d, "", "ticket", "new", "--id", "w1", "--title", "API", "--epic", "Web app")
	must(t, `REFUSED epic "Web app" is a new feature, which needs a description`, out, code)
	must(t, `swairm epic new "Web app" --brief`, out, code)
	if code == 0 {
		t.Fatal("a ticket naming a new epic should be refused")
	}
	if out, code = sw(t, d, "", "epic", "new", "Web app"); code == 0 || !strings.Contains(out, "REFUSED a feature needs a description") {
		t.Fatalf("epic new with no brief: %d %s", code, out)
	}
	if out, code = sw(t, d, "", "epic", "new", "Web app", "--brief", "  "); code == 0 {
		t.Fatalf("epic new with a blank brief: %s", out)
	}
	out, code = sw(t, d, "", "epic", "new", "Web app", "--brief", "The app in a browser")
	must(t, "NEW EPIC web-app", out, code)
	out, code = sw(t, d, "", "ticket", "new", "--id", "w1", "--title", "API", "--epic", "Web app", "--type", "Feature",
		"--labels", "Backend, API", "--scope", "server/api.go")
	must(t, "NEW w1", out, code)
	must(t, "NEW LABEL backend, api", out, code)
	if strings.Contains(out, "NEW EPIC") {
		t.Fatalf("a ticket reported a new epic:\n%s", out)
	}
	r, _ := openRepo(d)
	w1, _ := r.load("w1")
	if w1.Epic != "web-app" || w1.Type != "feature" || !slices.Equal(w1.Labels, []string{"backend", "api"}) {
		t.Fatalf("not normalised: %+v", w1)
	}
	var ep Epic
	if err := readJSON(filepath.Join(r.State, "epics", "web-app.json"), &ep); err != nil || ep.Title != "Web app" || ep.Brief != "The app in a browser" {
		t.Fatalf("epic record: %+v %v", ep, err)
	}

	// Reusing it, with other capitals, is the same epic and says nothing new; a near-twin label is pointed out.
	// A migrated kit ticket names E9, which has no record.
	write(t, r.ticketFile("k0"), `{"id": "k0", "title": "Old", "state": "landed", "epic": "E9"}`)
	imp := `[{"id": "w2", "title": "Page", "epic": "WEB-APP", "type": "test", "labels": "ui,frontend", "scope": ["web/ui/page.tsx"]},
	         {"id": "k1", "title": "Kit", "epic": "e9", "labels": ["backend"]}]`
	write(t, filepath.Join(d, "imp.json"), imp)
	out, code = sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	must(t, "IMPORTED 2", out, code)
	must(t, "NEW LABEL ui, frontend (in use: api, backend)", out, code)
	if strings.Contains(out, "NEW EPIC") {
		t.Fatalf("an existing epic was reported as new:\n%s", out)
	}
	w2, _ := r.load("w2")
	if k1, _ := r.load("k1"); w2.Epic != "web-app" || k1.Epic != "E9" {
		t.Fatalf("epic not matched case-insensitively: %q %q", w2.Epic, k1.Epic)
	}
	// An imported ticket naming a new epic is skipped, the others land; so is setting one.
	write(t, filepath.Join(d, "imp2.json"), `[{"id": "n1", "title": "Phone", "epic": "Mobile"}, {"id": "n2", "title": "More", "epic": "web-app"}]`)
	out, code = sw(t, d, "", "ticket", "import", filepath.Join(d, "imp2.json"))
	must(t, `SKIP n1: REFUSED epic "Mobile" is a new feature`, out, code)
	must(t, "IMPORTED 1", out, code)
	if _, err := r.load("n1"); err == nil {
		t.Fatal("n1 was imported with a new epic")
	}
	if out, code = sw(t, d, "", "ticket", "set", "n2", "epic=Mobile"); code == 0 || !strings.Contains(out, "REFUSED") {
		t.Fatalf("ticket set to a new epic: %d %s", code, out)
	}
	sw(t, d, "", "ticket", "set", "n2", "state=cancelled")

	// ticket set: labels+=, labels-=, type and epic.
	out, code = sw(t, d, "", "ticket", "set", "w2", "labels-=frontend", "labels+=Tests")
	must(t, "SET w2", out, code)
	if w2, _ = r.load("w2"); !slices.Equal(w2.Labels, []string{"ui", "tests"}) {
		t.Fatalf("labels after set: %v", w2.Labels)
	}

	// The filters: epic, label (stored or from an area), type.
	list := func(args ...string) string {
		out, _ := sw(t, d, "", append([]string{"ticket", "list"}, args...)...)
		return out
	}
	if l := list("--epic", "web-app"); !strings.Contains(l, "w1") || !strings.Contains(l, "w2") || strings.Contains(l, "k1") {
		t.Fatalf("--epic web-app:\n%s", l)
	}
	if l := list("--label", "ui"); !strings.Contains(l, "w2") || strings.Contains(l, "w1") {
		t.Fatalf("--label ui:\n%s", l)
	}
	if l := list("--label", "backend"); !strings.Contains(l, "w1") || !strings.Contains(l, "k1") || strings.Contains(l, "w2") {
		t.Fatalf("--label backend (w1 by area and label, k1 by label):\n%s", l)
	}
	if l := list("--type", "test"); !strings.Contains(l, "w2") || strings.Contains(l, "w1") {
		t.Fatalf("--type test:\n%s", l)
	}

	// epic list: done counts, titles, then the words in use. epic set names a kit epic only tickets used.
	out, code = sw(t, d, "", "epic", "set", "E9", "title=Kit import")
	must(t, "SET E9", out, code)
	out, code = sw(t, d, "", "epic", "list")
	must(t, "web-app", out, code)
	must(t, "0/2", out, code)
	must(t, "1/2", out, code)
	must(t, "Kit import", out, code)
	must(t, "LABELS backend, api, tests, ui", out, code)
	must(t, "TYPES feature, test", out, code)
	if _, code = sw(t, d, "", "epic", "set", "nope", "title=x"); code == 0 {
		t.Fatal("epic set on an unknown epic should fail")
	}
	out, code = sw(t, d, "", "epic", "new", "Search", "--brief", "Find anything")
	must(t, "NEW EPIC search", out, code)

	// Merging an epic planned under two ids moves its tickets and drops the first's record.
	out, code = sw(t, d, "", "epic", "merge", "E9", "search")
	must(t, "MERGED E9 into search: 2 tickets", out, code)
	if k1, _ := r.load("k1"); k1.Epic != "search" {
		t.Fatalf("k1 not moved: %q", k1.Epic)
	}
	if out, _ = sw(t, d, "", "epic", "list"); strings.Contains(out, "E9") || !strings.Contains(out, "Find anything") && !strings.Contains(out, "search") {
		t.Fatalf("after merge:\n%s", out)
	}
	if _, code = sw(t, d, "", "epic", "merge", "nope", "search"); code == 0 {
		t.Fatal("merging an unknown epic should fail")
	}

	// The board carries epics, labels, types and areas.
	var st boardState
	if _, b := r.cachedBoard(nil); json.Unmarshal(b, &st) != nil {
		t.Fatal("the board state must be JSON")
	}
	by := map[string]boardTicket{}
	for _, bt := range st.Tickets {
		by[bt.ID] = bt
	}
	if b := by["w1"]; b.Type != "feature" || !slices.Equal(b.Areas, []string{"backend"}) || b.Epic != "web-app" {
		t.Fatalf("board w1: %+v", b)
	}
	if b := by["w2"]; !slices.Equal(b.Areas, []string{"ui"}) || !slices.Contains(b.Labels, "tests") {
		t.Fatalf("board w2: %+v", b)
	}
	var ids []string
	for _, e := range st.Epics {
		ids = append(ids, e.ID)
	}
	if !slices.Contains(ids, "web-app") || !slices.Contains(ids, "search") {
		t.Fatalf("board epics: %v", ids)
	}
}

// A kit ticket keeps its type through a rewrite (it was an unknown field before).
func TestTypeSurvivesRewrite(t *testing.T) {
	var tk Ticket
	if err := json.Unmarshal([]byte(`{"id":"a","title":"x","type":"contract","covers":["y"]}`), &tk); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tk)
	if !strings.Contains(string(b), `"type":"contract"`) || !strings.Contains(string(b), `"covers"`) {
		t.Fatalf("lost a field: %s", b)
	}
}

// A feature with no description of its own gets one from the on-device model, written from its name and its
// tickets' titles, and written again when a ticket joins it. A description a person gives is never replaced.
func TestFeatureDescriptions(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	r, _ := openRepo(d)
	write(t, r.epicFile("old"), `{"id": "old", "title": "Old feature", "owner": "sam"}`) // made before briefs were required
	write(t, r.epicFile("empty"), `{"id": "empty"}`)                                     // no tickets: nothing to describe
	sw(t, d, "", "epic", "new", "Mine", "--brief", "Written by a person")
	sw(t, d, "", "ticket", "new", "--id", "o1", "--title", "Sign in", "--epic", "old")
	sw(t, d, "", "ticket", "new", "--id", "m1", "--title", "Search", "--epic", "mine")
	sw(t, d, "", "ticket", "new", "--id", "k1", "--title", "Kit work") // only names E9 below, with no record
	write(t, r.ticketFile("k1"), `{"id": "k1", "title": "Kit work", "state": "ready", "epic": "E9"}`)

	ids := func(js []featureJob) (out []string) {
		for _, j := range js {
			out = append(out, j.id)
		}
		return out
	}
	todo := r.needFeatureBrief(10)
	if got := ids(todo); !slices.Equal(got, []string{"old", "E9"}) {
		t.Fatalf("want old and E9 (no brief, has tickets), not mine (a person's) or empty (no tickets): %v", got)
	}
	if !strings.Contains(todo[0].text, "Feature name: Old feature") || !strings.Contains(todo[0].text, "- Sign in") {
		t.Fatalf("what the model is given:\n%s", todo[0].text)
	}
	r.saveFeatureBriefs(todo, map[string]string{todo[0].key: "Lets people sign in."}) // nothing for E9
	if left := r.needFeatureBrief(10); len(left) != 0 {
		t.Fatalf("nothing changed, nothing to ask: %v", ids(left))
	}
	var ep Epic
	readJSON(r.epicFile("old"), &ep)
	if ep.Brief != "Lets people sign in." || ep.BriefBy != "ai" || string(ep.Extra["owner"]) != `"sam"` {
		t.Fatalf("old after the model: %+v", ep)
	}

	// A ticket joins the feature: its AI description is written again. Mine's is left alone.
	sw(t, d, "", "ticket", "new", "--id", "o2", "--title", "Reset a password", "--epic", "old")
	sw(t, d, "", "ticket", "new", "--id", "m2", "--title", "Filters", "--epic", "mine")
	todo = r.needFeatureBrief(10)
	if got := ids(todo); !slices.Equal(got, []string{"old"}) || !strings.Contains(todo[0].text, "- Reset a password") {
		t.Fatalf("want old again, with its new ticket: %v", got)
	}
	// A person describes it meanwhile: the model's answer is dropped, and it is never asked again.
	sw(t, d, "", "epic", "set", "old", "brief=Accounts, by hand")
	r.saveFeatureBriefs(todo, map[string]string{todo[0].key: "Too late."})
	readJSON(r.epicFile("old"), &ep)
	if ep.Brief != "Accounts, by hand" || ep.BriefBy != "" || ep.BriefFrom != "" {
		t.Fatalf("a person's brief was replaced: %+v", ep)
	}
	sw(t, d, "", "ticket", "new", "--id", "o3", "--title", "Sign out", "--epic", "old")
	if left := r.needFeatureBrief(10); len(left) != 0 {
		t.Fatalf("features with a person's brief must not be asked: %v", ids(left))
	}
	readJSON(r.epicFile("mine"), &ep)
	if ep.Brief != "Written by a person" || ep.BriefBy != "" {
		t.Fatalf("mine: %+v", ep)
	}
	if out, c := sw(t, d, "", "epic", "set", "mine", "brief_by=ai"); c == 0 || !strings.Contains(out, "kept by swairm") {
		t.Fatalf("brief_by is swairm's: %d %s", c, out)
	}

	// The board shows which descriptions the model wrote.
	sw(t, d, "", "ticket", "new", "--id", "k2", "--title", "More kit", "--epic", "E9")
	todo = r.needFeatureBrief(10)
	r.saveFeatureBriefs(todo, map[string]string{todo[0].key: "Kit things."})
	for _, e := range r.boardState().Epics {
		if e.ID == "E9" && (e.Brief != "Kit things." || e.BriefBy != "ai") {
			t.Fatalf("board E9: %+v", e)
		}
	}
}

// What the model writes for a feature is tidied: no repeat of the name in front, two sentences and 40 words at most.
func TestFeatureBriefTidy(t *testing.T) {
	long := strings.Repeat("word ", 50)
	for _, c := range [][3]string{
		{"The Contracts feature allows users to define rules. It matters.", "Contracts", "Allows users to define rules. It matters."},
		{"Contracts: lets people sign.", "Contracts", "Lets people sign."},
		{"Contracts is the contract runner.", "Contracts", "Contracts is the contract runner."},
		{"Lets people search. Finds files fast. Also a third.", "Search", "Lets people search. Finds files fast."},
		{long, "x", strings.TrimSpace(strings.Repeat("word ", 40)) + "…"},
		{"", "x", ""},
	} {
		if got := featureBrief(c[0], c[1]); got != c[2] {
			t.Errorf("featureBrief(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
