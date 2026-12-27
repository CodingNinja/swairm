package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The login is the account and its organisation, as Claude Code's own file has them; none with no login, and none
// while the file cannot be read.
func TestClaudeIdentity(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	f := filepath.Join(dir, ".claude.json")
	if got := claudeIdentity() + claudeAccount(); got != "" {
		t.Fatalf("with no file: %q", got)
	}
	for _, c := range []struct{ file, login, account string }{
		{`{"oauthAccount": {"accountUuid": "a-1", "organizationUuid": "o-1", "emailAddress": "x"}}`, "a-1/o-1", "a-1"},
		{`{"oauthAccount": {"accountUuid": "a-1", "organizationUuid": "o-2"}}`, "a-1/o-2", "a-1"},
		{`{"oauthAccount": {"accountUuid": "a-1"}}`, "a-1/", "a-1"},
		{`{"oauthAccount": {"organizationUuid": "o-1"}}`, "", ""},
		{`{"numStartups": 3}`, "", ""},
		{`{"oauthAccount": {"accountUuid": "a-1", "organiz`, "", ""},
	} {
		write(t, f, c.file)
		if got := claudeIdentity(); got != c.login || claudeAccount() != c.account {
			t.Errorf("%s: login %q, account %q", c.file, got, claudeAccount())
		}
	}
}

// An agent refused for the usage limit costs its ticket no try, and launching waits, on the whole machine, until the
// reset the stream gave; then it starts again by itself.
func TestUsageLimitWaitsForReset(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	real := claudeAccount
	defer func() { claudeAccount = real }()
	old := func() string { return "acct-a" }
	claudeAccount = old
	dir := t.TempDir()
	launches := filepath.Join(dir, "launches")
	fake := filepath.Join(dir, "fake-claude")
	reset := time.Now().Add(3 * time.Hour).Unix()
	write(t, fake, `#!/bin/bash
echo x >> `+launches+`
cat <<'END'
{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":`+strconv.FormatInt(reset, 10)+`,"rateLimitType":"five_hour"}}
{"type":"result","total_cost_usd":0,"result":"You've hit your limit"}
END
exit 1
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "u", "--title", "limited")
	out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "0.05")
	must(t, "LIMITED usage limit (five_hour)", out, c)
	if strings.Contains(out, "PAUSED") {
		t.Fatalf("a usage limit waits for its reset, not a back-off:\n%s", out)
	}
	if b, _ := os.ReadFile(launches); strings.Count(string(b), "x") != 1 {
		t.Fatalf("want 1 launch while limited, got %q:\n%s", b, out)
	}
	r, _ := openRepo(d)
	tk, _ := r.load("u")
	if tk.State != Open || tk.Attempts != 0 || tk.NotBefore.After(time.Now()) {
		t.Fatalf("want the ticket open, no try counted: %s attempts %d not before %v", tk.State, tk.Attempts, tk.NotBefore)
	}
	if l := readLimit(claudeAccount()); l.Until.Unix() != reset+60 {
		t.Fatalf("want the machine to wait until the reset plus a minute, got %v", l.Until)
	}

	// The reset passes: launching starts again.
	var o strings.Builder
	s, err := newSupervisor(r, &Env{Out: &o}, 1) // re-reads the old log: the limit still holds
	if err != nil {
		t.Fatal(err)
	}
	if !s.limited() {
		t.Fatal("a new supervisor must still wait for the reset")
	}
	// Another account is logged in: its limit is its own, so launching starts again.
	claudeAccount = func() string { return "other" }
	if s.limited() {
		t.Fatal("another account waits for the spent one's reset")
	}
	claudeAccount = old
	s.limitSaid = time.Time{}
	if !s.limited() {
		t.Fatal("back on the spent account: it waits again")
	}
	_ = writeJSON(limitFile(), map[string]usageLimit{old(): {Until: time.Now().Add(-time.Second)}})
	if s.limited() {
		t.Fatal("still limited after the reset")
	}
	must(t, "RESUMED usage limit reset", o.String(), 0)
	if !limitFromResult("Claude AI usage limit reached|1797123600").Equal(time.Unix(1797123600, 0)) {
		t.Fatal("an older Claude Code's result names the reset after a bar")
	}
}

// A schedule holds the tickets its selectors match and the daemon releases them when the event comes: the usage
// reset (known now or learned later), a time, or another ticket landing.
func TestScheduleReleasesHolds(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	real := claudeAccount
	defer func() { claudeAccount = real }()
	claudeAccount = func() string { return "acct-a" }
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--label", "night")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "b", "--label", "night")
	sw(t, d, "", "ticket", "new", "--id", "c", "--title", "c")
	sw(t, d, "", "ticket", "new", "--id", "dep", "--title", "dep")
	sw(t, d, "", "ticket", "new", "--id", "h", "--title", "h", "--label", "night")
	sw(t, d, "", "ticket", "set", "h", "state=hold", "reason=waiting on design")
	out, c := sw(t, d, "", "schedule", "reset", "label:night")
	must(t, "SCHEDULED 2 on hold", out, c)
	must(t, "h hold (name it with id: to take it)", out, c)
	out, c = sw(t, d, "", "schedule", "2h", "id:h")
	must(t, "SCHEDULED 1 on hold", out, c)
	out, c = sw(t, d, "", "schedule", "landed:dep", "id:c")
	must(t, "SCHEDULED 1 on hold, start when dep lands", out, c)
	r, _ := openRepo(d)
	for _, id := range []string{"a", "b", "c"} {
		if tk, _ := r.load(id); tk.State != Hold || !strings.HasPrefix(tk.HoldReason, schedPrefix) {
			t.Fatalf("%s: want on hold by the schedule, got %s %q", id, tk.State, tk.HoldReason)
		}
	}
	r.runSchedules(time.Now()) // no reset known yet, dep not landed
	if tk, _ := r.load("a"); tk.State != Hold {
		t.Fatal("released before the reset was known")
	}
	// The owner says when it resets; the time passes.
	out, c = sw(t, d, "", "schedule", "reset-at", "2h")
	must(t, "RESETS usage resets", out, c)
	r.runSchedules(time.Now().Add(3 * time.Hour))
	for _, id := range []string{"a", "b"} {
		if tk, _ := r.load(id); tk.State != Open {
			t.Fatalf("%s: want open after the reset, got %s", id, tk.State)
		}
	}
	if tk, _ := r.load("c"); tk.State != Hold {
		t.Fatal("c waits for dep, not the reset")
	}
	if tk, _ := r.load("h"); tk.State != Open {
		t.Fatalf("h, named by id, was taken into its 2h schedule and released: got %s", tk.State)
	}
	r.update("dep", func(tk *Ticket) error { tk.State = Landed; return nil })
	r.runSchedules(time.Now())
	if tk, _ := r.load("c"); tk.State != Open {
		t.Fatalf("c: want open once dep landed, got %s", tk.State)
	}
	out, _ = sw(t, d, "", "schedule")
	must(t, "NONE nothing scheduled", out, 0)
	if _, err := parseWhen("tomorrow", time.Now()); err == nil {
		t.Fatal("an unknown time is refused")
	}
}

// A limit reset used by hand ends the wait: the daemon's reading shows the usage fell before its window's reset, so
// launching starts again and schedules on reset are released, and the refused agent's log read again does not bring
// the wait back. A figure that only rounded, or a window that reset at its time, is no early reset (decision 0091).
func TestLimitResetEndsWait(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	real := claudeAccount
	defer func() { claudeAccount = real }()
	claudeAccount = func() string { return "acct-a" }
	now := time.Now()
	week, session := now.Add(72*time.Hour), now.Add(3*time.Hour)
	reading := func(at time.Time, w, s float64) planQuota { // s < 0: no five-hour window
		q := planQuota{Week: &quotaWindow{Used: w, Resets: week}, At: at}
		if s >= 0 {
			q.Session = &quotaWindow{Used: s, Resets: session}
		}
		return q
	}
	started := now.Add(-10 * time.Minute)
	noteLimit("acct-a", started, true, session, "five_hour")
	if l := readLimit("acct-a"); !l.Until.Equal(session.Add(limitMargin)) || l.Since.IsZero() {
		t.Fatalf("the refusal sets the wait: %+v", l)
	}
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "n", "--title", "night")
	out, c := sw(t, d, "", "schedule", "reset", "id:n")
	must(t, "SCHEDULED 1 on hold", out, c)
	r, _ := openRepo(d)
	var o strings.Builder
	s, err := newSupervisor(r, &Env{Out: &o}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !s.limited() {
		t.Fatal("refused: launching waits")
	}

	noteReading("acct-a", reading(time.Now(), 40, 100)) // the first reading: nothing to compare it with
	noteReading("acct-a", reading(time.Now(), 40.6, 100))
	r.runSchedules(time.Now())
	if !s.limited() || !readLimit("acct-a").Early.IsZero() {
		t.Fatal("usage that grows is no reset")
	}
	if tk, _ := r.load("n"); tk.State != Hold {
		t.Fatal("released before the reset")
	}

	noteReading("acct-a", reading(time.Now(), 0, -1)) // a limit reset used: no usage left
	if s.limited() {
		t.Fatal("the reset was used: launching starts again")
	}
	must(t, "RESUMED usage limit reset early (a limit reset was used)", o.String(), 0)
	r.runSchedules(time.Now())
	if tk, _ := r.load("n"); tk.State != Open {
		t.Fatalf("the schedule on reset is due once the limit reset early: %s", tk.State)
	}

	// The refused agent's log, read again by a new supervisor, does not bring the wait back; a new agent's refusal does.
	noteLimit("acct-a", started, true, session, "five_hour")
	if l := readLimit("acct-a"); !l.Until.IsZero() {
		t.Fatalf("an old refusal brought the wait back: %+v", l)
	}
	noteLimit("acct-a", time.Now(), true, session, "five_hour")
	if l := readLimit("acct-a"); !l.Until.Equal(session.Add(limitMargin)) {
		t.Fatalf("a new refusal waits again: %+v", l)
	}

	a := reading(now, 67.7, 50)
	for _, x := range []struct {
		why  string
		b    planQuota
		want bool
	}{
		{"the session reset early", reading(now.Add(time.Minute), 67.7, -1), true},
		{"the week fell early", reading(now.Add(time.Minute), 3, 50), true},
		{"the limit was raised", reading(now.Add(time.Minute), 34, 25), true},
		{"a figure that only rounded", reading(now.Add(time.Minute), 67, 50), false},
		{"the session ended at its time", reading(session.Add(time.Minute), 67.7, -1), false},
		{"the week reset at its time", planQuota{Week: &quotaWindow{Used: 1, Resets: week.AddDate(0, 0, 7)}, At: week.Add(time.Minute)}, false},
	} {
		if got := fellEarly(a, x.b); got != x.want {
			t.Errorf("%s: fellEarly %v, want %v", x.why, got, x.want)
		}
	}
}
