package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An agent's tokens count each message once (the stream repeats its usage on every content block), a line the
// agent is still writing is read on the next pass, and the board totals every agent that worked on a ticket.
func TestAgentTokensCountEachMessageOnce(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "tk", "--title", "tokens")
	r, _ := openRepo(d)
	log := filepath.Join(t.TempDir(), "a.log")
	msg := func(id string, in, out int) string {
		return `{"type":"assistant","message":{"id":"` + id + `","usage":{"input_tokens":` + strconv.Itoa(in) + `,"output_tokens":` + strconv.Itoa(out) + `,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0}}}` + "\n"
	}
	write(t, log, msg("m1", 10, 5)+msg("m1", 10, 5)+msg("m2", 20, 1)[:30])
	x := &running{a: &Agent{Name: "builder-tk-1", Role: "builder", Ticket: "tk", Log: log, Started: time.Now()}}
	x.readLog()
	if x.a.Tokens != 1015 {
		t.Fatalf("m1 counted %d tokens, want 1015 once", x.a.Tokens)
	}
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString(msg("m2", 20, 1)[30:] + msg("m2", 20, 9))
	f.Close()
	x.readLog()
	if x.a.Tokens != 1015+1029 {
		t.Fatalf("after m2: %d tokens, want %d", x.a.Tokens, 1015+1029)
	}
	x.a.Ended = time.Now()
	os.MkdirAll(r.p("agents"), 0o755)
	writeJSON(r.p("agents", x.a.Name+".json"), x.a)
	writeJSON(r.p("agents", "builder-tk-2.json"), Agent{Name: "builder-tk-2", Role: "builder", Ticket: "tk", Tokens: 7, Started: time.Now(), Ended: time.Now()})
	seen := false
	for _, bt := range r.boardState().Tickets {
		seen = seen || bt.ID == "tk"
		if bt.ID == "tk" && bt.Tokens != 1015+1029+7 {
			t.Fatalf("board shows %d tokens for tk, want %d", bt.Tokens, 1015+1029+7)
		}
	}
	if !seen {
		t.Fatal("tk is not on the board")
	}
}

// A ticket past twice its token budget alerts the human once, counting the tokens its earlier agents used.
func TestTokenBudgetAlertsOnce(t *testing.T) {
	t.Setenv("SWAIRM_NO_NOTIFY", "")
	got := filepath.Join(t.TempDir(), "alerts")
	cfg, _ := json.Marshal(map[string]any{"token_warn": 1000, "notify": `echo "$TITLE: $MESSAGE" >> ` + got})
	d := newRepo(t, string(cfg))
	sw(t, d, "", "ticket", "new", "--id", "tb", "--title", "budget")
	r, _ := openRepo(d)
	os.MkdirAll(r.p("agents"), 0o755)
	writeJSON(r.p("agents", "builder-tb-1.json"), Agent{Name: "builder-tb-1", Role: "builder", Ticket: "tb", Tokens: 1500, Started: time.Now(), Ended: time.Now()})
	s := &supervisor{r: r, e: &Env{Out: &bytes.Buffer{}}}
	x := &running{a: &Agent{Name: "builder-tb-2", Role: "builder", Ticket: "tb", Tokens: 400}, prior: -1}
	s.watchOne(x)
	if _, err := os.Stat(got); err == nil {
		t.Fatal("alerted at 1900 tokens, under twice the 1000 budget")
	}
	x.a.Tokens = 600
	s.watchOne(x)
	s.watchOne(x)
	var b []byte
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && len(b) == 0; time.Sleep(50 * time.Millisecond) {
		b, _ = os.ReadFile(got)
	}
	time.Sleep(200 * time.Millisecond)
	b, _ = os.ReadFile(got)
	if n := strings.Count(string(b), "tb has used"); n != 1 {
		t.Fatalf("want one alert for tb, got %d:\n%s", n, b)
	}
}

// A ticket handed from agent to agent shows each one on the board, oldest first, with how its turn went.
func TestBoardShowsEachAgentOnATicket(t *testing.T) {
	d := newRepo(t, `{"max_context": 100000}`)
	sw(t, d, "", "ticket", "new", "--id", "ho", "--title", "handover")
	r, _ := openRepo(d)
	os.MkdirAll(r.p("agents"), 0o755)
	at := time.Now().Add(-time.Hour)
	for _, a := range []Agent{
		{Name: "builder-ho-10", Context: 50000, Started: at.Add(3 * time.Minute), Ended: at, Result: "Done.\nLANDED ho"},
		{Name: "builder-ho-9", Context: 104000, Warned: true, Started: at.Add(2 * time.Minute), Ended: at, Result: "BLOCKED ho: handed over at the context limit"},
		{Name: "builder-ho-8", Context: 150000, Warned: true, Started: at.Add(time.Minute), Ended: at, Exit: -1},
		{Name: "builder-ho-7", Context: 20000, Started: at, Ended: at, Exit: 2},
	} {
		a.Role, a.Ticket = "builder", "ho"
		writeJSON(r.p("agents", a.Name+".json"), a)
	}
	var got []string
	for _, bt := range r.boardState().Tickets {
		if bt.ID == "ho" {
			for _, run := range bt.Runs {
				got = append(got, run.Name+" "+run.How)
			}
		}
	}
	want := "builder-ho-7 exit 2,builder-ho-8 stopped,builder-ho-9 handed over,builder-ho-10 landed"
	if strings.Join(got, ",") != want {
		t.Fatalf("runs %q, want %q", strings.Join(got, ","), want)
	}
}
