package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// takeOver ends ticket id's builder (nothing heard from it for an hour) and starts the next one; it returns the
// card the next builder is given.
func takeOver(t *testing.T, d, id string) string {
	t.Helper()
	r, _ := openRepo(d)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(r.p("alive", id), old, old)
	out, c := sw(t, d, "", "start", "--next")
	must(t, "RESUMING "+id, out, c)
	return out
}

// A builder asked the conductor a question as it wrapped up at its context limit, saved "read the answer" and
// ended. The answer came a minute later, to nobody. The fresh builder's first command printed it above a `| tail`
// and marked it read; it then ran `swairm wait answer`, which waited on no question at all, for 30 minutes.
// Now the next builder's card carries what was sent to the ticket since its last save, and its open questions.
func TestAnswerReachesTheBuilderThatTakesOver(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "fd", "--title", "feed")
	sw(t, d, "", "start", "fd")
	wt := filepath.Join(d, ".worktrees", "fd")
	out, c := sw(t, wt, "", "ask", "conductor", "rows repeat upstream: file a ticket?", "--default", "wait for the fix")
	must(t, "ASKED Q1 to conductor", out, c)
	write(t, filepath.Join(wt, "fd.txt"), "half\n")
	sw(t, wt, "", "save", "asked the conductor (latest question); next: read the answer")
	// The builder has ended. The answer and a message arrive with nobody on the ticket.
	out, c = sw(t, d, "conductor", "answer", "1", "the areas overlap; t-9 fixes it: swairm wait landed:t-9")
	must(t, "ANSWERED Q1", out, c)
	sw(t, d, "conductor", "msg", "fd", "do not loosen the check")
	card := takeOver(t, d, "fd")
	must(t, "act on these first", card, 0)
	must(t, "ANSWER Q1: the areas overlap; t-9 fixes it", card, 0)
	must(t, "do not loosen the check", card, 0)
	if strings.Contains(card, "no answer yet") {
		t.Fatalf("Q1 is answered, the card calls it open:\n%s", card)
	}
	// They are read: the fresh builder's first tool call is not handed them a second time.
	if out, _ = sw(t, d, "", "_hook", "fd", "builder-fd-2"); out != "" {
		t.Fatalf("the card carried them, the hook repeats them:\n%s", out)
	}
	// "The answer" without its number is the ticket's latest question, whichever builder asked it.
	out, c = sw(t, wt, "", "wait", "--for", "0.05", "answer")
	must(t, "ANSWER Q1 by conductor: the areas overlap", out, c)

	// A message the builder read after its last save, and never recorded, is the next builder's too. The hook
	// hands this one over; the builder ends without a save.
	sw(t, d, "conductor", "msg", "fd", "rebase before the rerun")
	out, _ = sw(t, d, "", "_hook", "fd", "builder-fd-2")
	must(t, "rebase before the rerun", hookText(t, out), 0)
	card = takeOver(t, d, "fd")
	must(t, "rebase before the rerun", card, 0)
	must(t, "ANSWER Q1: the areas overlap", card, 0) // still no save since it came
	// A save is the handover: what came before it is the note's to carry.
	write(t, filepath.Join(wt, "fd.txt"), "more\n")
	sw(t, wt, "", "save", "rebased, t-9 awaited; next: rerun the slice test")
	card = takeOver(t, d, "fd")
	if strings.Contains(card, "act on these first") || strings.Contains(card, "rebase before the rerun") {
		t.Fatalf("messages from before the last save are repeated:\n%s", card)
	}

	// A WRAP UP was for the agent that was running: the next builder is never told to end.
	r, _ := openRepo(d)
	r.tell("swairm", "fd", "WRAP UP: your context is 150k. Finish this step, swairm save with a precise next step, and end now.")
	card = takeOver(t, d, "fd")
	if strings.Contains(card, "WRAP UP") {
		t.Fatalf("the next builder is told to wrap up:\n%s", card)
	}
	if out, _ = sw(t, d, "", "_hook", "fd", "builder-fd-5"); out != "" {
		t.Fatalf("the stale WRAP UP reaches the next builder through the hook:\n%s", out)
	}

	// A question still open is named with the wait for it; one with a default says to go on.
	out, c = sw(t, wt, "", "ask", "conductor", "which grid?")
	must(t, "ASKED Q2", out, c)
	sw(t, wt, "", "ask", "human", "ship it blue?", "--default", "blue")
	card = takeOver(t, d, "fd")
	must(t, "asked, no answer yet: Q2 to conductor: which grid? -> swairm wait answer:2", card, 0)
	must(t, "asked, no answer yet: Q3 to human: ship it blue?. Go on with its default (blue)", card, 0)
}

// A wait on an answer names a question that exists, or it is refused: `swairm wait answer` once waited 30 minutes
// on question 0. An answer that arrives never marks another unread message read without showing it.
func TestWaitAnswerNamesARealQuestion(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "wa", "--title", "wa")
	sw(t, d, "", "start", "wa")
	wt := filepath.Join(d, ".worktrees", "wa")
	out, c := sw(t, wt, "", "wait", "--for", "0.05", "answer")
	must(t, "ERROR wa has asked no question", out, c)
	if c != 1 {
		t.Fatalf("a wait on no question exits 1, got %d", c)
	}
	sw(t, wt, "", "ask", "conductor", "which port?")
	out, c = sw(t, wt, "", "wait", "--for", "0.05", "answer:7")
	must(t, "ERROR no question Q7. wa asked Q1: swairm wait answer:1", out, c)
	if c != 1 {
		t.Fatalf("a wait on a question that does not exist exits 1, got %d", c)
	}
	// Open: the bare form waits on Q1, and its record names it for status and the stuck watcher.
	out, c = sw(t, wt, "", "wait", "--for", "0.02", "answer")
	must(t, "RUNNING nothing yet", out, c)
	r, _ := openRepo(d)
	var rec waitRec
	if readJSON(r.p("waits", "wa.json"), &rec) != nil || len(rec.Conds) != 1 || rec.Conds[0] != "answer:1" {
		t.Fatalf("the wait's record must name the question, got %+v", rec)
	}
	sw(t, d, "conductor", "msg", "wa", "also: use the staging key")
	sw(t, d, "conductor", "answer", "1", "8080")
	out, c = sw(t, wt, "", "wait", "--for", "0.05", "answer:1")
	must(t, "ANSWER Q1 by conductor: 8080", out, c)
	must(t, "MSG conductor>wa", out, c)
	must(t, "also: use the staging key", out, c)
	if strings.Count(out, "8080") != 1 {
		t.Fatalf("the answer is printed once, not again as its message:\n%s", out)
	}
}

// A hooked agent's messages are left to its hook: at the top of a command's output they were cut off by
// `swairm ... | tail` and marked read. An agent without the hook still gets them there.
func TestHookedAgentsMessagesAreNotInCommandOutput(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "hk", "--title", "hk")
	sw(t, d, "", "start", "hk")
	wt := filepath.Join(d, ".worktrees", "hk")
	sw(t, d, "conductor", "msg", "hk", "stop touching docs/")
	t.Setenv("SWAIRM_HOOK", "1")
	if out, _ := sw(t, wt, "", "status"); strings.Contains(out, "MSG conductor>hk") {
		t.Fatalf("a hooked agent's message was printed by a command:\n%s", out)
	}
	out, _ := sw(t, d, "", "_hook", "hk", "builder-hk-1")
	must(t, "stop touching docs/", hookText(t, out), 0)
	// A wait still ends on a message and shows it: the hook runs only after the tool call returns.
	sw(t, d, "conductor", "msg", "hk", "second word")
	out, c := sw(t, wt, "", "wait", "--for", "0.05", "landed:hk")
	must(t, "second word", out, c)
	t.Setenv("SWAIRM_HOOK", "")
	sw(t, d, "conductor", "msg", "hk", "third word")
	out, c = sw(t, wt, "", "status")
	must(t, "MSG conductor>hk", out, c)
	must(t, "third word", out, c)
}
