package app

import (
	"os"
	"strings"
	"testing"
)

// A focus starts the tickets it matches, and what they wait for, before other ready work; other work still fills a
// lane when none of them is ready. Only the owner sets it, a term no ticket has is refused, and it ends by itself
// once every ticket it matches has landed.
func TestFocusGoesFirst(t *testing.T) {
	d := newRepo(t, `{"areas": {"ui": ["web/**"]}}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "other a", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "other b", "--labels", "backend")
	sw(t, d, "", "ticket", "new", "--id", "dep", "--title", "what the feature waits for")
	sw(t, d, "", "epic", "new", "Web App", "--brief", "The app in a browser")
	sw(t, d, "", "ticket", "new", "--id", "f1", "--title", "feature one", "--epic", "Web App", "--deps", "dep")
	sw(t, d, "", "ticket", "new", "--id", "f2", "--title", "feature two", "--epic", "web-app", "--labels", "backend")
	sw(t, d, "", "ticket", "new", "--id", "w", "--title", "ui work", "--scope", "web/x.go", "--labels", "backend")

	out, c := sw(t, d, "f1", "focus", "epic:web-app")
	must(t, "REFUSED focus is the owner's", out, c)
	t.Setenv("SWAIRM_AGENT", "1")
	out, c = sw(t, d, "", "focus", "web-app")
	must(t, "REFUSED focus is the owner's", out, c)
	t.Setenv("SWAIRM_AGENT", "")
	out, c = sw(t, d, "", "focus", "label:nope")
	must(t, "REFUSED no ticket has label:nope (in use: backend)", out, c)
	out, c = sw(t, d, "", "focus", "colour:red")
	must(t, "REFUSED \"colour:red\": a term is kind:value", out, c)

	out, c = sw(t, d, "", "focus", "Web App") // a bare word is an epic, as it was written
	must(t, "FOCUS epic:web-app: 3 tickets (2 ready) start first", out, c)
	out, _ = sw(t, d, "", "status")
	must(t, "FOCUS epic:web-app: 3 tickets", out, 0)

	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED dep", out, 0) // what the feature waits for goes before a, though a is priority 1
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED f2", out, 0)
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED a", out, 0) // f1 waits on dep: other work fills the lane
	r, _ := openRepo(d)
	r.update("dep", func(t *Ticket) error { t.State = Landed; return nil })
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED f1", out, 0) // ahead of b

	// A second focus adds to the first. Within one, kinds narrow each other; labels and areas need every one,
	// epics either.
	out, c = sw(t, d, "", "focus", "label:backend", "area:ui")
	must(t, "FOCUS epic:web-app, label:backend area:ui: 3 tickets (1 ready) start first", out, c)
	out, c = sw(t, d, "", "focus", "area:ui", "label:backend") // the same group again is not added twice
	must(t, "FOCUS epic:web-app, label:backend area:ui:", out, c)
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED w", out, 0) // ahead of b, which has the label but not the area
	for _, id := range []string{"f1", "f2", "w"} {
		r.update(id, func(t *Ticket) error { t.State = Landed; return nil })
	}
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED b", out, 0)
	if _, err := os.Stat(r.focusFile()); err == nil {
		t.Fatal("the focus stayed after every ticket it matches landed")
	}
	out, _ = sw(t, d, "", "focus")
	must(t, "NONE no focus", out, 0)

	out, _ = sw(t, d, "", "focus", "epic:web-app")
	must(t, "FINISHED every ticket with epic:web-app has landed: not added", out, 0)
	out, _ = sw(t, d, "", "focus")
	must(t, "NONE no focus", out, 0)
	sw(t, d, "", "ticket", "new", "--id", "c", "--title", "c", "--type", "Bug")
	out, _ = sw(t, d, "", "focus", "type:bug")
	must(t, "FOCUS type:bug", out, 0)
	out, _ = sw(t, d, "", "focus", "C") // a bare word that is no epic is a ticket
	must(t, "FOCUS type:bug, id:c: 1 ticket", out, 0)
	out, _ = sw(t, d, "", "focus", "id:zz")
	must(t, "REFUSED no ticket zz", out, 0)
	if out, c := r.boardAct("c", "unfocus", ""); c != 0 || !strings.Contains(out, "FOCUS type:bug: 1 ticket") {
		t.Fatalf("the board's Stop focusing on a ticket ends only its own: %d %s", c, out)
	}
	if out, c := r.boardAct("c", "focus", ""); c != 0 || !strings.Contains(out, "FOCUS type:bug, id:c") {
		t.Fatalf("the board's Focus on a ticket: %d %s", c, out)
	}
	out, c = sw(t, d, "", "focus", "off", "label:backend")
	must(t, "NONE no focus on label:backend (focused: type:bug, id:c)", out, c)
	out, _ = sw(t, d, "", "focus", "off")
	must(t, "UNFOCUSED type:bug, id:c", out, 0)
	out, _ = sw(t, d, "", "focus", "off")
	must(t, "NONE no focus was set", out, 0)

	// A focus saved before there were groups is one group.
	write(t, r.focusFile(), `{"terms": ["type:bug"], "since": "2026-11-30T10:00:00Z"}`)
	out, _ = sw(t, d, "", "focus", "id:c")
	must(t, "FOCUS type:bug, id:c", out, 0)
	out, _ = sw(t, d, "", "focus", "off", "type:bug")
	must(t, "FOCUS id:c: 1 ticket", out, 0)
}
