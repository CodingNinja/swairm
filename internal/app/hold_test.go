package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Putting a ticket on hold needs a reason; the reason is kept while it is held, shown in ticket list and on the
// board, and dropped when it leaves hold. The automatic hold (third bounce) writes its own.
func TestHoldNeedsAReasonShownOnTheBoard(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--scope", "src/a.go")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "second", "--scope", "src/b.go")
	r, _ := openRepo(d)

	out, code := sw(t, d, "", "ticket", "set", "a", "state=hold")
	if code == 0 || !strings.Contains(out, "HOLD needs a reason") {
		t.Fatalf("a hold without a reason was taken (%d):\n%s", code, out)
	}
	if a, _ := r.load("a"); a.State == Hold {
		t.Fatal("refused hold still changed the state")
	}
	if out, code = sw(t, d, "", "ticket", "set", "a", "reason=x"); code == 0 {
		t.Fatalf("reason= without hold was taken:\n%s", out)
	}
	out, code = sw(t, d, "", "ticket", "set", "a", "state=hold", "reason=waiting on the API design")
	must(t, "SET a", out, code)
	if l, _ := sw(t, d, "", "ticket", "list"); !strings.Contains(l, "(waiting on the API design)") {
		t.Fatalf("list does not show the reason:\n%s", l)
	}
	// Editing a held ticket keeps its reason without asking again.
	out, code = sw(t, d, "", "ticket", "set", "a", "priority=1")
	must(t, "SET a", out, code)
	if a, _ := r.load("a"); a.HoldReason != "waiting on the API design" {
		t.Fatalf("reason lost: %q", a.HoldReason)
	}
	for _, bt := range r.boardState().Tickets {
		if bt.ID == "a" && bt.HoldWhy != "waiting on the API design" {
			t.Fatalf("board ticket has no reason: %+v", bt)
		}
	}
	sw(t, d, "", "ticket", "set", "a", "state=open")
	if a, _ := r.load("a"); a.HoldReason != "" {
		t.Fatalf("reason kept after leaving hold: %q", a.HoldReason)
	}

	// The third bounce holds it with the reason.
	for range 3 {
		r.bounce("b", "test fails")
	}
	if b, _ := r.load("b"); b.State != Hold || !strings.Contains(b.HoldReason, "bounced 3 times") {
		t.Fatalf("automatic hold: %s %q", b.State, b.HoldReason)
	}
}

// The board's buttons run the CLI's commands: a hold without a reason is refused there too, a message reaches the
// ticket's builder, and a building ticket put on hold tells its builder to stop.
func TestBoardActions(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--scope", "src/a.go")
	out, code := sw(t, d, "", "start", "a")
	must(t, "STARTED", out, code)
	r, _ := openRepo(d)
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	act := func(a, text string, hdr bool) (int, string) {
		body, _ := json.Marshal(map[string]string{"repo": r.Name(), "id": "a", "act": a, "text": text})
		req, _ := http.NewRequest("POST", srv.URL+"/api/ticket/act", bytes.NewReader(body))
		if hdr {
			req.Header.Set("X-Swairm", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if c, _ := act("hold", "", false); c != http.StatusForbidden {
		t.Fatalf("no X-Swairm header: %d", c)
	}
	if c, out := act("hold", "", true); c != http.StatusConflict || !strings.Contains(out, "HOLD needs a reason") {
		t.Fatalf("hold without reason: %d %s", c, out)
	}
	if c, out := act("msg", "use the new API", true); c != 200 || !strings.Contains(out, "SENT") {
		t.Fatalf("msg: %d %s", c, out)
	}
	if c, out := act("hold", "design changed", true); c != 200 {
		t.Fatalf("hold: %d %s", c, out)
	}
	ms, _ := r.unread("a")
	var texts []string
	for _, m := range ms {
		texts = append(texts, m.From+": "+m.Text)
	}
	all := strings.Join(texts, "\n")
	if !strings.Contains(all, "human: use the new API") || !strings.Contains(all, "STOP a was put on hold by human: design changed") {
		t.Fatalf("builder's inbox:\n%s", all)
	}
	if a, _ := r.load("a"); a.State != Hold || a.HoldReason != "design changed" {
		t.Fatalf("after hold: %s %q", a.State, a.HoldReason)
	}
	if c, out := act("priority", "1", true); c != 200 {
		t.Fatalf("priority: %d %s", c, out)
	}
	if c, out := act("release", "", true); c != 200 {
		t.Fatalf("release: %d %s", c, out)
	}
	if a, _ := r.load("a"); a.State != Open || a.Priority != 1 || a.HoldReason != "" {
		t.Fatalf("after release: %s p%d %q", a.State, a.Priority, a.HoldReason)
	}
	if c, out := act("accept", "", true); c != http.StatusConflict || !strings.Contains(out, "not in review") {
		t.Fatalf("accept on an open ticket: %d %s", c, out)
	}
}

// A builder blocked in swairm wait on something else is woken by a message to it, not left until the wait ends.
func TestBuilderWaitWakesOnMessage(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--scope", "src/a.go")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "second", "--scope", "src/b.go")
	r, _ := openRepo(d)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		r.boardAct("a", "msg", "stop and use the new API")
	}()
	start := time.Now()
	out, code := sw(t, d, "a", "wait", "--for", "1", "landed:b")
	must(t, "MSG human>a", out, code)
	must(t, "swairm wait --for 1 landed:b", out, code)
	if el := time.Since(start); el > 20*time.Second {
		t.Fatalf("woke after %s, not on the message", el)
	}
}

// Every other place an agent blocks inside swairm hands it a message as it arrives: a foreground run, a reviewer's
// wait, a builder about to end. A STOP left unread when a held ticket is released is cancelled for the next builder,
// and the board's message about a ticket in review goes to the reviewer.
func TestMessagesReachBlockedAgents(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--scope", "src/a.go")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "second", "--scope", "src/b.go")
	r, _ := openRepo(d)
	later := func(to, text string) {
		go func() { time.Sleep(1500 * time.Millisecond); r.send("human", to, text) }()
	}

	// swairm run in the foreground: back with the message, the job still running.
	later("a", "check the log")
	start := time.Now()
	out, code := sw(t, d, "a", "run", "--name", "long", "--for", "1", "--", "sleep 30")
	must(t, "MSG human>a", out, code)
	must(t, "RUNNING job:long", out, code)
	if time.Since(start) > 20*time.Second {
		t.Fatal("run waited past the message")
	}
	sw(t, d, "a", "run", "--stop", "long")

	// A reviewer's wait on something else.
	later("reviewer", "look at b first")
	out, code = sw(t, d, "reviewer", "wait", "--for", "1", "landed:b")
	must(t, "MSG human>reviewer", out, code)

	// A builder about to end reads what came in during its last step, once.
	out, code = sw(t, d, "", "start", "a")
	must(t, "STARTED", out, code)
	write(t, r.p("agents", "builder-a-1.json"), `{"name":"builder-a-1","ticket":"a"}`)
	r.send("human", "a", "also update the docs")
	must(t, "also update the docs", stopHook(t, d, "a", "builder-a-1", `{"last_assistant_message":"BLOCKED a: x"}`), 0)
	if got := stopHook(t, d, "a", "builder-a-1", `{"last_assistant_message":"BLOCKED a: x"}`); got != "" {
		t.Fatalf("a read message blocked the end again:\n%s", got)
	}

	// Held while building, released before its builder read the STOP: the next builder is told it no longer holds.
	sw(t, d, "", "ticket", "set", "a", "state=hold", "reason=wait for design")
	sw(t, d, "", "ticket", "set", "a", "state=open")
	ms, _ := r.unread("a")
	if n := len(ms); n < 2 || !strings.HasPrefix(ms[n-1].Text, "RESUMED a") {
		t.Fatalf("no RESUMED after an unread STOP: %+v", ms)
	}

	// The board's message about a ticket in review reaches the reviewer.
	r.update("b", func(t *Ticket) error { t.State = InReview; return nil })
	_, seen := r.unread("reviewer")
	r.markSeen("reviewer", seen)
	if out, code := r.boardAct("b", "msg", "the API changed"); code != 0 {
		t.Fatal(out)
	}
	if ms, _ := r.unread("reviewer"); len(ms) != 1 || ms[0].Text != "about b: the API changed" {
		t.Fatalf("reviewer inbox: %+v", ms)
	}
}
