package app

import (
	"strings"
	"testing"
)

func TestAskUnknownRole(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "t1", "--title", "one")
	sw(t, d, "", "ticket", "new", "--id", "t2", "--title", "two")

	// A role nobody plays: the question and the message go to the conductor, and the reply says so.
	out, _ := sw(t, d, "t1", "ask", "Planner", "which port?")
	must(t, `ASKED Q1 to conductor (nobody is "planner" here)`, out, 0)
	out, _ = sw(t, d, "conductor", "inbox")
	must(t, "Q1 t1>conductor: which port?", out, 0)
	out, _ = sw(t, d, "t1", "msg", "planner", "fyi")
	must(t, `SENT 1 to conductor (nobody is "planner" here)`, out, 0)
	out, _ = sw(t, d, "t1", "ask", "planner", "and now?", "--default", "x")
	must(t, `to conductor (nobody is "planner" here). Go on with the default`, out, 0)

	// Ticket, human, reviewer and all are unchanged.
	for _, to := range []string{"t2", "human", "reviewer", "all"} {
		out, _ = sw(t, d, "t1", "ask", to, "q?")
		must(t, "ASKED Q", out, 0)
		must(t, "to "+to+".", out, 0)
		if strings.Contains(out, "nobody is") {
			t.Fatalf("%s rewritten: %s", to, out)
		}
		out, _ = sw(t, d, "t1", "msg", to, "m")
		end := "\n"
		if to == "all" {
			end = ": those at work now" // to everyone it also says how far the message reaches (decision 0086)
		}
		must(t, " to "+to+end, out, 0)
	}
}
