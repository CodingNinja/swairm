package app

import (
	"strings"
	"testing"
)

// A ticket that starts is told of the base as it is now: of the gate's notices to everyone its card carries only
// the newest, and only when that one is RED. What people sent to everyone is on the card as before.
func TestCardCarriesOnlyTheGatesNewestNotice(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	r, _ := openRepo(d)
	r.send("gate", "all", "RED base main fails the gate since a1. Fix ticket fix-1 is filed: keep building.")
	r.send("gate", "all", "GREEN base main passes the gate again")
	sw(t, d, "conductor", "msg", "all", "indent with tabs")
	r.send("gate", "all", "RED base main fails the gate since a2. Fix ticket fix-2 is filed: keep building.")

	sw(t, d, "", "ticket", "new", "--id", "n1", "--title", "starts while the base is red")
	out, c := sw(t, d, "", "start", "n1")
	must(t, "STARTED n1", out, c)
	must(t, "Fix ticket fix-2 is filed", out, c)
	must(t, "MSG conductor>all", out, c)
	if strings.Contains(out, "fix-1") || strings.Contains(out, "GREEN base") {
		t.Fatalf("a notice the gate has since replaced is on the card:\n%s", out)
	}

	// Green again: the next ticket hears nothing from the gate, and still what the conductor sent.
	r.send("gate", "all", "GREEN base main passes the gate again")
	sw(t, d, "", "ticket", "new", "--id", "n2", "--title", "starts while the base is green")
	out, c = sw(t, d, "", "start", "n2")
	must(t, "STARTED n2", out, c)
	must(t, "indent with tabs", out, c)
	if strings.Contains(out, "RED base") || strings.Contains(out, "GREEN base") {
		t.Fatalf("a green base needs no notice on a card:\n%s", out)
	}

	// A builder at work still gets each notice as it comes.
	r.send("gate", "all", "RED base main fails the gate since a3. Fix ticket fix-3 is filed: keep building.")
	if ms, _ := r.unread("n2"); len(ms) != 1 || !strings.Contains(ms[0].Text, "fix-3") {
		t.Fatalf("a running builder's unread messages: %v", ms)
	}
}
