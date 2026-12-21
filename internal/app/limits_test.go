package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A ticket's own max_context comes first, then type_context for its type, then the repository's. The stop grows
// with it and a raised limit raises the token budget. A raise holds up to three quarters of the model's context
// window, and not at all while the window is not known.
func TestTicketContextLimit(t *testing.T) {
	d := newRepo(t, `{"type_context": {"Review": 300000}}`)
	out, c := sw(t, d, "", "ticket", "new", "--id", "big", "--title", "big", "--max-context", "400k")
	must(t, "big", out, c)
	sw(t, d, "", "ticket", "new", "--id", "rv", "--title", "rv", "--type", "review")
	sw(t, d, "", "ticket", "new", "--id", "plain", "--title", "plain")
	sw(t, d, "", "ticket", "new", "--id", "low", "--title", "low")
	if out, c = sw(t, d, "", "ticket", "set", "low", "max_context=100000"); c != 0 {
		t.Fatalf("a lower limit was refused:\n%s", out)
	}
	out, _ = sw(t, d, "", "ticket", "show", "big")
	must(t, `"max_context": 400000`, out, 0)
	must(t, "max_context none -> 100000", mustLoad(t, mustRepo(t, d), "low").Dates[1].Note, 0) // the history says what it was and is
	// ticket show prints <, > and & as written: Go's encoder escapes them, and an escaped backslash is left alone.
	sw(t, d, "", "ticket", "set", "low", `brief=run a && b <fast>`)
	out, _ = sw(t, d, "", "ticket", "show", "low")
	must(t, "max_context none -> 100000", out, 0)
	must(t, "run a && b <fast>", out, 0)
	if got := string(plainJSON([]byte(`"x \\u003e y \u003e z \u00e9"`))); got != `"x \\u003e y > z \u00e9"` {
		t.Fatalf("plainJSON: %s", got)
	}

	for _, bad := range []string{"300", "abc", "-5k"} {
		if out, c = sw(t, d, "", "ticket", "set", "plain", "max_context="+bad); c == 0 || !strings.Contains(out, "REFUSED max_context") {
			t.Fatalf("max_context=%s was taken (exit %d):\n%s", bad, c, out)
		}
	}
	if out, c = sw(t, d, "big", "ticket", "set", "big", "max_context=900k"); c == 0 || !strings.Contains(out, "its own context limit") {
		t.Fatalf("a builder raised its own limit (exit %d):\n%s", c, out)
	}
	if out, c = sw(t, d, "", "ticket", "new", "--id", "typo", "--title", "typo", "--max-context", "300"); c == 0 {
		t.Fatalf("ticket new took a limit of 300 tokens:\n%s", out)
	}

	r := mustRepo(t, d)
	type want struct{ max, stop, tokens, asked int }
	for _, tc := range []struct {
		id     string
		window int
		want
	}{
		{"big", 0, want{150000, 210000, 1500000, 400000}}, // the window is not known: the repository's limit stays
		{"big", 1000000, want{400000, 560000, 4000000, 0}},
		{"big", 200000, want{150000, 210000, 1500000, 400000}}, // three quarters of 200k is the repository's limit
		{"big", 400000, want{300000, 420000, 3000000, 400000}},
		{"rv", 1000000, want{300000, 420000, 3000000, 0}},
		{"plain", 1000000, want{150000, 210000, 1500000, 0}},
		{"low", 0, want{100000, 140000, 1500000, 0}}, // a lower limit needs no window and keeps the token budget
	} {
		l := r.Cfg.limits(mustLoad(t, r, tc.id), tc.window)
		if got := (want{l.Max, l.Stop, l.Tokens, l.Asked}); got != tc.want {
			t.Errorf("%s with a %d window: got %+v, want %+v", tc.id, tc.window, got, tc.want)
		}
	}
	if l := r.Cfg.limits(nil, 1000000); l.Max != 150000 || l.Stop != 210000 {
		t.Errorf("an agent with no ticket: %+v", l)
	}

	// Setting a limit says at once how much of it holds: nothing while no model has reported its window, then up to
	// three quarters of the window of the ticket's model, or of the largest seen when its model is not listed.
	out, _ = sw(t, d, "", "ticket", "set", "plain", "max_context=900k")
	must(t, "NOTE max_context 900k holds once a run has ended here", out, 0)
	r.learnWindows(map[string]int{"m-big": 1000000, "m-small": 200000})
	out, _ = sw(t, d, "", "ticket", "set", "plain", "max_context=900k")
	must(t, "NOTE max_context 900k holds up to 750k: three quarters of the 1000k context window of the largest model seen here", out, 0)
	out, _ = sw(t, d, "", "ticket", "set", "plain", "model=m-small")
	if strings.Contains(out, "NOTE max_context") {
		t.Fatalf("a note about the limit though it was not set:\n%s", out)
	}
	out, _ = sw(t, d, "", "ticket", "set", "plain", "max_context=300k")
	must(t, "NOTE max_context 300k holds up to 150k: three quarters of the 200k context window of m-small", out, 0)
	if out, _ = sw(t, d, "", "ticket", "set", "rv", "max_context=700k"); strings.Contains(out, "NOTE") {
		t.Fatalf("700k fits a 1000k window, yet:\n%s", out)
	}
	out, _ = sw(t, d, "", "ticket", "new", "--id", "huge", "--title", "huge", "--max-context", "2m")
	must(t, "NOTE max_context 2000k holds up to 750k", out, 0)
	os.Remove(r.windowsFile())

	// Removed again with an empty value.
	sw(t, d, "", "ticket", "set", "big", "max_context=")
	if tk := mustLoad(t, r, "big"); tk.MaxContext != "" {
		t.Fatalf("max_context= left %q", tk.MaxContext)
	}

	// In a ticket file it is a number or short text, and is written back as a number.
	var tk Ticket
	if err := json.Unmarshal([]byte(`{"id":"f","title":"f","max_context":"300k"}`), &tk); err != nil {
		t.Fatal(err)
	}
	if err := tidySizing(&tk); err != nil || tk.MaxContext.Tokens() != 300000 {
		t.Fatalf("a file's \"300k\": %q, %v", tk.MaxContext, err)
	}
	if b, _ := json.Marshal(tk); !strings.Contains(string(b), `"max_context":300000`) {
		t.Fatalf("written as %s", b)
	}

	// The setting is listed and set like any other.
	if out, c = sw(t, d, "", "config", "type_context.test=250000"); c != 0 {
		t.Fatalf("config type_context.test=250000 (exit %d):\n%s", c, out)
	}
	if n := mustRepo(t, d).Cfg.TypeContext["test"]; n != 250000 {
		t.Fatalf("type_context.test is %d", n)
	}
}

// sleeper is an agent command that only sleeps: the test moves its context by hand.
func sleeper(t *testing.T) string {
	t.Helper()
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 30\n")
	os.Chmod(fake, 0o755)
	return fake
}

// builderOn starts the supervisor's builder on the one ready ticket.
func builderOn(t *testing.T, r *Repo, id string) (*supervisor, *running) {
	t.Helper()
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	s.fill()
	for _, x := range s.agents {
		if x.a.Ticket == id {
			t.Cleanup(func() { stopPid(x.a.Pid) })
			return s, x
		}
	}
	t.Fatalf("no builder on %s: %v", id, s.agents)
	return nil, nil
}

// The supervisor acts on the ticket's limit: no WRAP UP at the repository's, one at the ticket's, the stop at the
// same share above it, and the round-in-circles alert at twice the raised token budget. A limit set while the
// builder runs reaches it.
func TestSupervisorActsOnTheTicketLimit(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a")
	r := mustRepo(t, d)
	r.learnWindows(map[string]int{"m-big": 1000000})
	s, x := builderOn(t, r, "a")
	step := func(ctx, tokens int) {
		t.Helper()
		x.mu.Lock()
		x.a.Model, x.a.Context, x.a.Tokens = "m-big", ctx, tokens
		x.limAt = time.Time{} // as if limitsEvery had passed
		s.watchOne(x)
		x.mu.Unlock()
	}
	step(140000, 0)
	if x.a.Warned || x.a.Max != 150000 || x.a.Stop != 210000 {
		t.Fatalf("under the repository's limit: %+v", x.a)
	}
	if out, c := sw(t, d, "conductor", "ticket", "set", "a", "max_context=300k"); c != 0 {
		t.Fatalf("the limit was not set on a building ticket:\n%s", out)
	}
	step(250000, 3500000)
	if x.a.Warned || x.a.Max != 300000 || x.a.Stop != 420000 {
		t.Fatalf("at 250k with a 300k limit: warned %v, limits %d/%d", x.a.Warned, x.a.Max, x.a.Stop)
	}
	if _, err := os.Stat(r.p("alerts", "tokens-a")); err == nil {
		t.Fatal("3.5M tokens raised the alert, with a budget of 3M and the alert at twice that")
	}
	step(301000, 6100000)
	if !x.a.Warned || x.a.Stopped {
		t.Fatalf("at 301k with a 300k limit: warned %v stopped %v", x.a.Warned, x.a.Stopped)
	}
	if _, err := os.Stat(r.p("alerts", "tokens-a")); err != nil {
		t.Fatal("6.1M tokens raised no alert")
	}
	if ms, _ := r.unread("a"); len(ms) == 0 || !strings.Contains(ms[len(ms)-1].Text, "WRAP UP: your context is 301k") {
		t.Fatalf("no WRAP UP at the ticket's limit: %+v", ms)
	}
	step(421000, 6100000)
	if !x.a.Stopped {
		t.Fatal("not stopped at 1.4 times the ticket's limit")
	}
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the builder did not end")
	}
	s.reap()
	// Its run reads as stopped on the board, by its own stop, though the repository's is lower. Stopped after its
	// WRAP UP, it handed over: the next builder's limit is four times the ticket's, held to 3/4 of the window, and
	// its budget four times.
	for _, bt := range r.boardState().Tickets {
		if bt.ID != "a" {
			continue
		}
		if len(bt.Runs) != 1 || bt.Runs[0].How != "stopped" {
			t.Fatalf("runs: %+v", bt.Runs)
		}
		if bt.MaxContext != 300000 || bt.CtxMax != 750000 || bt.CtxStop != 1050000 || bt.TokWarn != 12000000 || bt.CtxAsked != 0 {
			t.Fatalf("the board's limits for a: own %d, %d/%d, tokens %d, asked %d", bt.MaxContext, bt.CtxMax, bt.CtxStop, bt.TokWarn, bt.CtxAsked)
		}
	}
}

// On a model whose window is not known the repository's limit stays, and the event log says why.
func TestTicketLimitWaitsForTheWindow(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--max-context", "300k")
	sw(t, d, "", "ticket", "new", "--id", "p", "--title", "p", "--deps", "a")
	r := mustRepo(t, d)
	s, x := builderOn(t, r, "a")
	x.mu.Lock()
	x.a.Model, x.a.Context = "m-new", 151000
	s.watchOne(x)
	x.mu.Unlock()
	if !x.a.Warned || x.a.Max != 150000 {
		t.Fatalf("at 151k on a model never seen: warned %v, limit %d", x.a.Warned, x.a.Max)
	}
	ev, _ := os.ReadFile(r.p("events.log"))
	must(t, "LIMIT "+x.a.Name+" was told to wrap up at 151k: its ticket asks for 300k, which holds once a run on m-new has ended", string(ev), 0)
	for _, bt := range r.boardState().Tickets {
		switch {
		case bt.ID == "a" && (bt.CtxMax != 150000 || bt.CtxAsked != 300000 || bt.CtxWindow != 0):
			t.Fatalf("the board's limits for a: %d, asked %d, window %d", bt.CtxMax, bt.CtxAsked, bt.CtxWindow)
		case bt.ID == "p" && (bt.CtxMax != 0 || bt.TokWarn != 0 || bt.MaxContext != 0):
			t.Fatalf("a ticket on the repository's limits carries its own: %+v", bt)
		}
	}
	// The owner raises it from the board while it is being built.
	if out, c := r.boardEdit("a", map[string]string{"max_context": "350k"}); c != 0 {
		t.Fatalf("the board could not set the limit of a building ticket: %s", out)
	}
	if tk := mustLoad(t, r, "a"); tk.MaxContext.Tokens() != 350000 {
		t.Fatalf("the board's 350k was stored as %q", tk.MaxContext)
	}
}

// A model's context window is learned as a run on it ends, and from the runs already on disk when a repository
// has none recorded. Every agent is started with the point where the agent command may shorten the conversation
// set past any limit.
func TestWindowIsLearnedFromRuns(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake-claude")
	write(t, fake, `#!/bin/bash
echo "$CLAUDE_CODE_AUTO_COMPACT_WINDOW" > "$(dirname "$0")/window.out"
echo '{"type":"system","subtype":"init","model":"m-small"}'
echo '{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":5,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0}}}'
t=$(basename "$PWD"); echo "$t" > "$t.out"; swairm done "fake built $t" >&2
echo '{"type":"result","total_cost_usd":0.1,"result":"done","modelUsage":{"m-helper":{"contextWindow":1000000},"m-small":{"contextWindow":200000}}}'
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "w1", "--title", "one", "--accept", "out :: test -f w1.out")
	out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
	must(t, "STOPPED", out, c)
	r := mustRepo(t, d)
	if w := r.windows(); w["m-small"] != 200000 || w["m-helper"] != 1000000 {
		t.Fatalf("windows after the run: %v", w)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "window.out")); strings.TrimSpace(string(b)) != "1000000" {
		t.Fatalf("the agent's CLAUDE_CODE_AUTO_COMPACT_WINDOW was %q", b)
	}

	// A repository with runs on disk and no windows recorded reads them once, newest first.
	os.Remove(r.windowsFile())
	old := r.p("agents", "builder-old-1.log")
	write(t, old, strings.Repeat(`{"type":"assistant","message":{"id":"x","usage":{"input_tokens":1}}}`+"\n", 3)+
		`{"type":"result","result":"done","modelUsage":{"m-old":{"contextWindow":400000}}}`+"\n")
	writeJSON(r.p("agents", "builder-old-1.json"), Agent{Name: "builder-old-1", Role: "builder", Log: old, // a record from before models were kept
		Started: time.Now().Add(-time.Hour), Ended: time.Now().Add(-time.Hour)})
	// The command that sets a limit reads them too: no supervisor may have started yet.
	sw(t, d, "", "ticket", "new", "--id", "w2", "--title", "two")
	if out, _ := sw(t, d, "", "ticket", "set", "w2", "max_context=600k"); strings.Contains(out, "NOTE") {
		t.Fatalf("600k fits the 1000k window a run on disk reported, yet:\n%s", out)
	}
	os.Remove(r.windowsFile())
	if _, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 1); err != nil {
		t.Fatal(err)
	}
	if w := r.windows(); w["m-old"] != 400000 || w["m-small"] != 200000 || w["m-helper"] != 1000000 {
		t.Fatalf("windows read from the runs on disk: %v", w)
	}
}

// Each hand-over multiplies the ticket's limit and token budget by handover_grow: the limit up to three quarters of
// the model's window, the budget regardless. handover_grow=1 keeps them.
func TestHandOverGrowsTheLimits(t *testing.T) {
	c := Config{MaxContext: 150000, StopContext: 210000, TokenWarn: 1_500_000, HandoverGrowth: 4}
	for _, tc := range []struct{ n, window, max, stop, tokens int }{
		{0, 1_000_000, 150000, 210000, 1_500_000},
		{1, 1_000_000, 600000, 840000, 6_000_000},
		{2, 1_000_000, 750000, 1_050_000, 24_000_000},
		{1, 0, 150000, 210000, 6_000_000}, // a window not known yet: the limit stays, the budget grows
	} {
		l := c.limits(&Ticket{Live: Live{HandOvers: tc.n}}, tc.window)
		if l.Max != tc.max || l.Stop != tc.stop || l.Tokens != tc.tokens || l.Asked != 0 {
			t.Errorf("%d hand-overs, window %d: %+v, want %d/%d, tokens %d", tc.n, tc.window, l, tc.max, tc.stop, tc.tokens)
		}
	}
	c.HandoverGrowth = 1
	if l := c.limits(&Ticket{Live: Live{HandOvers: 3}}, 1_000_000); l.Max != 150000 || l.Tokens != 1_500_000 {
		t.Errorf("handover_grow=1 changed the limits: %+v", l)
	}
}

// Below its limit an agent is told at every max_context that it carries a lot, once per step of 150k, and a
// builder is pointed at follow-up tickets. The reminder is for that agent only: the next builder's card leaves it out.
func TestAgentIsRemindedEveryMaxContext(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a")
	r := mustRepo(t, d)
	r.learnWindows(map[string]int{"m-big": 1000000})
	r.update("a", func(t *Ticket) error { t.HandOvers = 1; return nil })
	s, x := builderOn(t, r, "a")
	reminders := func(ctx int) int {
		t.Helper()
		x.mu.Lock()
		x.a.Model, x.a.Context = "m-big", ctx
		x.limAt = time.Time{}
		s.watchOne(x)
		x.mu.Unlock()
		n := 0
		ms, _ := r.unread("a")
		for _, m := range ms {
			if strings.HasPrefix(m.Text, "TOKENS") {
				n++
			}
		}
		return n
	}
	for _, step := range []struct{ ctx, want int }{{140000, 0}, {160000, 1}, {290000, 1}, {310000, 2}, {610000, 2}} {
		if got := reminders(step.ctx); got != step.want {
			t.Fatalf("at %dk: %d reminders, want %d", step.ctx/1000, got, step.want)
		}
	}
	ms, _ := r.unread("a")
	var last string
	for _, m := range ms {
		if strings.HasPrefix(m.Text, "TOKENS") {
			last = m.Text
		}
	}
	for _, want := range []string{"TOKENS: your context is 310k", "swairm ticket new --follow-up", "WRAP UP comes at 600k"} {
		if !strings.Contains(last, want) {
			t.Fatalf("the reminder lacks %q: %s", want, last)
		}
	}
	if !x.a.Warned {
		t.Fatal("no WRAP UP at the grown limit of 600k")
	}
	if !forAgent(Msg{From: "swairm", Text: last}) {
		t.Fatal("a TOKENS reminder would reach the next builder's card")
	}
}
