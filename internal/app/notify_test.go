package app

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestYesNo(t *testing.T) {
	for q, want := range map[string]bool{
		"Should I skip the flaky test?":                            true,
		"The build fails on the old runner. Can I drop it?":        true,
		"Is it ok to rename the package or not?":                   true,
		"Deploy now (y/n)":                                         true,
		"Should I use the cache or rebuild?":                       false,
		"Which port should the server use?":                        false,
		"Proceed with the migration":                               false,
		"What do you want: a, b or c? Do you have a preference?":   true,
		"I renamed it. Tell me if that is wrong.":                  false,
		"Do we keep the old API, the new one, or both?":            false,
		"Want me to split ticket a1 into two?":                     true,
		"is the base red because of my change?":                    true,
		"Should the gate run nightly, or after every landing?":     false,
		"Should I go ahead and land it, or wait for a review? Ok?": true,
	} {
		if got := yesNo(q); got != want {
			t.Errorf("yesNo(%q) = %v, want %v", q, got, want)
		}
	}
}

// notify_tags: a notification is sent when its kind is ticked and, for a ticket's, the ticket's priority. Every
// event has a box, the settings window shows them, and swairm config takes no other value.
func TestNotifyTags(t *testing.T) {
	boxes := map[string]bool{}
	for _, n := range notifyTags {
		boxes[n.Tag] = true
	}
	for what := range dateNotes {
		if !boxes[strings.ReplaceAll(what, " ", "-")] {
			t.Errorf("event %q has no box in notifyTags", what)
		}
	}
	d := newRepo(t, `{"conduct": false}`)
	r, _ := openRepo(d)
	write(t, filepath.Join(d, "imp.json"), `[{"id": "a1", "title": "A", "brief": "b", "priority": 1}, {"id": "b3", "title": "B", "brief": "b", "priority": 3}, {"id": "c0", "title": "C", "brief": "b"}]`)
	sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	type note struct{ what, id string }
	created1, landed3, job1, q3, alertRole, landed0 := note{"created", "a1"}, note{"landed", "b3"},
		note{"job started", "a1"}, note{"question", "b3"}, note{"alert", "conductor"}, note{"landed", "c0"}
	for _, c := range []struct {
		ticked      []string
		sent, muted []note
	}{
		{nil, []note{landed3, q3, alertRole, landed0}, []note{created1, job1}},
		{[]string{}, nil, []note{landed3, q3, alertRole}},
		{[]string{"question", "landed", "job-started", "p1"}, []note{job1}, []note{landed3, q3, created1, alertRole, landed0}},
		{[]string{"landed", "alert", "p2", "p3"}, []note{landed3, alertRole, landed0}, []note{created1, q3}},
	} {
		r.Cfg = loadConfig(d)
		if c.ticked != nil {
			r.Cfg.NotifyTags = c.ticked
		}
		for _, n := range append(c.sent, c.muted...) {
			if got, want := r.sends(n.what, n.id, nil), slices.Contains(c.sent, n); got != want {
				t.Errorf("ticked %q: %+v sent = %v, want %v", c.ticked, n, got, want)
			}
		}
	}
	if out, code := sw(t, d, "", "config", "notify_tags=question,lots"); code == 0 || !strings.Contains(out, `has no "lots"`) {
		t.Fatalf("an unknown box was taken (exit %d): %s", code, out)
	}
	out, code := sw(t, d, "", "config", "notify_tags=question,p1")
	must(t, `SET notify_tags=["question","p1"]`, out, code)
	// A profile by name: kept as its name, its boxes in effect.
	out, code = sw(t, d, "", "config", "notify_tags=quiet")
	must(t, `SET notify_tags=["quiet"]`, out, code)
	r.Cfg = loadConfig(d)
	if !r.sends("question", "b3", nil) || r.sends("landed", "b3", nil) || !r.sends("alert", "", nil) {
		t.Fatalf("quiet in effect: %v", r.Cfg.NotifyTags)
	}
	r.Cfg.NotifyTags = expandNotifyTags([]string{"verbose"})
	if !r.sends("created", "a1", nil) || !r.sends("waiting", "conductor", nil) {
		t.Fatalf("verbose in effect: %v", r.Cfg.NotifyTags)
	}
	for _, s := range settingsOf(r).Settings {
		if s.Key == "notify_tags" && (s.Type.Kind != "checks" || len(s.Type.Checks) != len(notifyTags) || len(s.Type.Profiles) != 3) {
			t.Fatalf("the settings window does not show notify_tags as boxes: %+v", s.Type)
		}
	}
}

func TestHeraldAnswer(t *testing.T) {
	q := Question{N: 3, Text: "Should I skip it?", Default: "skip it"}
	for out, want := range map[string]string{
		`{"activationType":"replied","activationValue":null,"userText":"  keep it, fix the test "}`: "keep it, fix the test",
		`{"activationType":"actionClicked","activationValue":"Yes","activationValueIndex":0}`:       "yes",
		`{"activationType":"actionClicked","activationValue":"No"}`:                                 "no",
		`{"activationType":"actionClicked","activationValue":"Use your default"}`:                   "Go with your default: skip it",
		`{"activationType":"dismissed"}`:                                                            "",
		`{"activationType":"timeout"}`:                                                              "",
		`{"activationType":"replied","userText":"   "}`:                                             "",
		`not json`: "",
	} {
		got, ok := heraldAnswer([]byte(out), q)
		if got != want || ok != (want != "") {
			t.Errorf("heraldAnswer(%s) = %q %v, want %q", out, got, ok, want)
		}
	}
}

// heraldStub stands in for Herald: it logs each call to calls, answers a waiting send with the file reply (then
// reply.next, if there is one, becomes the reply) and lists the notifications in the file listed. seen waits for
// a call with every one of want.
func heraldStub(t *testing.T) (dir, calls string, seen func(want ...string) string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in herald is a shell script")
	}
	t.Setenv("SWAIRM_NO_NOTIFY", "")
	dir = t.TempDir()
	calls, stub := filepath.Join(dir, "calls"), filepath.Join(dir, "herald")
	write(t, stub, "#!/bin/sh\ncd "+dir+"\nprintf '%s\\n' \"$*\" >> calls\ncase \"$1\" in\n"+
		"list) cat listed 2>/dev/null || echo '[]';;\nremove) ;;\n"+
		"*) case \"$*\" in *--json*) cat reply; [ -f reply.next ] && mv reply.next reply;; esac;;\nesac\n")
	os.Chmod(stub, 0o755)
	oldPath, oldStart, oldLag := heraldPath, startReply, heraldListLag
	heraldPath = func() string { return stub }
	heraldListLag = 0
	startReply = func(r *Repo, n int, why string) {
		var b bytes.Buffer
		cmdNotifyReply(&Env{Out: &b, Cwd: r.Main}, r, []string{strconv.Itoa(n), why})
	}
	t.Cleanup(func() { heraldPath, startReply, heraldListLag = oldPath, oldStart, oldLag })
	seen = func(want ...string) string {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			b, _ := os.ReadFile(calls)
			for _, l := range strings.Split(string(b), "\n") {
				if !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(l, w) }) {
					return l
				}
			}
			if time.Now().After(end) {
				t.Fatalf("no herald call with %q in:\n%s", want, b)
			}
		}
	}
	return dir, calls, seen
}

// Herald hands a click on any of its notifications to the herald process that waits. A question is shown again,
// quietly, when a dismissal leaves its notification in place; a question notification left over from before is
// removed so that it cannot catch the owner's answer.
func TestHeraldQuestionShownAgain(t *testing.T) {
	dir, calls, seen := heraldStub(t)
	d := newRepo(t, `{"conduct": false}`)
	r, _ := openRepo(d)
	write(t, filepath.Join(dir, "listed"), `[{"id": "swairm-other-q7"}, {"id": "swairm-`+r.Name()+`-q1"}, {"id": "swairm-x-n1"}]`)
	write(t, filepath.Join(dir, "reply"), `{"activationType":"dismissed"}`)
	write(t, filepath.Join(dir, "reply.next"), `{"activationType":"actionClicked","activationValue":"No"}`)
	sw(t, d, "", "ask", "human", "Should I skip the flaky test?")
	seen("remove --id swairm-other-q7")
	seen("--id swairm-"+r.Name()+"-q1", "--level passive", "--sound none")
	var q Question
	readJSON(r.p("questions", "000001.json"), &q)
	if q.Answer != "no" {
		t.Fatalf("the answer after a stray dismissal: %+v", q)
	}
	must(t, "NOTIFY Q1 shown again: Herald passed it a dismissed", readFile(r.p("events.log")), 0)
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "remove --id swairm-x-n1") {
		t.Fatalf("removed a notification that is no question:\n%s", b)
	}

	// Dismissed for real: its notification is gone, so it is not shown again.
	write(t, filepath.Join(dir, "listed"), `[]`)
	write(t, filepath.Join(dir, "reply"), `{"activationType":"dismissed"}`)
	sw(t, d, "", "ask", "human", "Which port should it use?")
	must(t, "NOTIFY Q2 closed with no answer: dismissed", readFile(r.p("events.log")), 0)
}

// With Herald installed: a question for the owner is an input notification they answer from, withdrawn when it is
// answered elsewhere; each ticket event and job is a notification in the ticket's thread.
func TestHeraldNotifications(t *testing.T) {
	dir, calls, seen := heraldStub(t)

	var all []string
	for _, n := range notifyTags {
		all = append(all, `"`+n.Tag+`"`)
	}
	d := newRepo(t, `{"conduct": false, "notify_tags": [`+strings.Join(all, ", ")+`]}`)
	r, _ := openRepo(d)
	write(t, filepath.Join(dir, "reply"), `{"activationType":"actionClicked","activationValue":"Yes"}`)
	out, _ := sw(t, d, "", "ask", "human", "Should I skip the flaky test?", "--default", "skip it")
	must(t, "ASKED Q1", out, 0)
	l := seen("--id swairm-"+r.Name()+"-q1", "--reply")
	for _, w := range []string{"--on-click open:http://127.0.0.1:", "&question=1#board", "--actions Yes,No,Use your default", "--level timeSensitive", "--relevance 1.00", "--json", "--thread swairm-" + r.Name()} {
		if !strings.Contains(l, w) {
			t.Fatalf("the question's notification lacks %q: %s", w, l)
		}
	}
	var q Question
	readJSON(r.p("questions", "000001.json"), &q)
	if q.Answer != "yes" || q.By != "human" {
		t.Fatalf("answered from the notification: %+v", q)
	}

	// Answered on the board or in a terminal first: the notification is withdrawn.
	write(t, filepath.Join(dir, "reply"), `{"activationType":"timeout"}`)
	sw(t, d, "", "ask", "human", "Which port should it use?")
	seen("--id swairm-"+r.Name()+"-q2", "--reply")
	if strings.Contains(seen("-q2", "--reply"), "--actions") {
		t.Fatal("a question that is not yes or no got buttons")
	}
	if _, err := r.answer(2, "human", "8080", false); err != nil {
		t.Fatal(err)
	}
	seen("remove --id swairm-" + r.Name() + "-q2")
	must(t, "NOTIFY Q2 closed with no answer: timeout", readFile(r.p("events.log")), 0)

	// A ticket's events and its jobs, in its thread: routine ones silent, the ones to look at with a sound.
	write(t, filepath.Join(d, "imp.json"), `[{"id": "n1", "title": "Tell the owner", "brief": "b"}]`)
	sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	thread := "--thread swairm-" + r.Name() + "-n1"
	seen("n1 · Created", thread, "--level passive", "--sound none", "--relevance 0.10")
	sw(t, d, "", "ticket", "set", "n1", "state=hold", "hold_reason=needs a decision")
	seen("n1 · Put on hold", thread, "--level active", "--sound default", "--relevance 0.80", "needs a decision", "&ticket=n1 ")
	r.announceOn("n1", "job failed", "build: exit 2 after 3s", "")
	seen("n1 · Job failed", thread, "--level active", "build: exit 2", "&ticket=n1 ")
	sw(t, d, "n1", "run", "--name", "n1-build", "--", "true")
	seen("n1 · Job started", thread, "&job=n1-build#jobs")

	// The ticket's question is in its thread too, and told once: no "Asked" beside it.
	write(t, filepath.Join(dir, "reply"), `{"activationType":"timeout"}`)
	sw(t, d, "n1", "ask", "human", "Can I drop the old runner?")
	seen("--id swairm-"+r.Name()+"-q3", "--reply", thread, "Tell the owner")
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "n1 · Asked") {
		t.Fatalf("the question was told twice:\n%s", b)
	}
	var tk Ticket
	readJSON(r.ticketFile("n1"), &tk)
	if !slices.ContainsFunc(tk.Dates, func(x Dated) bool { return x.What == "asked" }) {
		t.Fatalf("the question is not in the ticket's dates: %+v", tk.Dates)
	}
	// A message from it is in its thread and its dates, and opens the ticket.
	sw(t, d, "n1", "msg", "human", "the runner is gone")
	seen("Swarm message from n1", thread, "the runner is gone", "&ticket=n1 ")
	readJSON(r.ticketFile("n1"), &tk)
	if !slices.ContainsFunc(tk.Dates, func(x Dated) bool {
		return x.What == "messaged" && strings.Contains(x.Note, "to the owner: the runner")
	}) {
		t.Fatalf("the message is not in the ticket's dates: %+v", tk.Dates)
	}
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "n1 · Message") {
		t.Fatalf("the message was told twice:\n%s", b)
	}
}

// Every notification about an open question is answered from: the "Asked" one when a ticket's agent asks another
// agent (silent), and the alert when a ticket has waited too long, which replaces one still waiting with a sound.
func TestHeraldAnswersAnyQuestion(t *testing.T) {
	dir, calls, seen := heraldStub(t)
	d := newRepo(t, `{"conduct": false, "notify_tags": ["asked", "alert", "p2"]}`)
	r, _ := openRepo(d)
	write(t, filepath.Join(d, "imp.json"), `[{"id": "n1", "title": "Ask around", "brief": "b"}]`)
	sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	thread := "--thread swairm-" + r.Name() + "-n1"

	write(t, filepath.Join(dir, "reply"), `{"activationType":"replied","userText":"use port 8080"}`)
	out, code := sw(t, d, "n1", "ask", "conductor", "Which port should it use?")
	must(t, "ASKED Q1 to conductor", out, code)
	l := seen("--id swairm-"+r.Name()+"-q1", "--reply")
	for _, w := range []string{"Swarm question from n1 to conductor", "--level passive", "--sound none", "&question=1#board", thread} {
		if !strings.Contains(l, w) {
			t.Fatalf("the Asked notification lacks %q: %s", w, l)
		}
	}
	var q Question
	readJSON(r.p("questions", "000001.json"), &q)
	if q.Answer != "use port 8080" || q.By != "human" {
		t.Fatalf("answered from the Asked notification: %+v", q)
	}
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "n1 · Asked") {
		t.Fatalf("the question was told twice:\n%s", b)
	}

	// Waited too long: the alert shows it again with a sound, in place of the one still waiting.
	write(t, filepath.Join(dir, "reply"), `{"activationType":"timeout"}`)
	sw(t, d, "n1", "ask", "conductor", "Should I drop the old runner?")
	readJSON(r.p("questions", "000002.json"), &q)
	old := exec.Command("sleep", "60")
	detach(old)
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	defer old.Process.Kill()
	done := make(chan struct{})
	go func() { old.Wait(); close(done) }()
	write(t, r.p("notify", "q2.pid"), strconv.Itoa(old.Process.Pid))
	write(t, filepath.Join(dir, "reply"), `{"activationType":"actionClicked","activationValue":"Yes"}`)
	if !r.alertWait("n1", "waiting on answer:2 for 31m", r.waitedOn([]string{"answer:2"})) {
		t.Fatal("the alert was not sent")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the notification still waiting was not replaced")
	}
	l = seen("Swarm: n1 waits for an answer", "--reply", "--level timeSensitive")
	for _, w := range []string{"Q2 to conductor, asked", "--actions Yes,No", "&question=2#board"} {
		if !strings.Contains(l, w) {
			t.Fatalf("the alert lacks %q: %s", w, l)
		}
	}
	readJSON(r.p("questions", "000002.json"), &q)
	if q.Answer != "yes" || q.By != "human" {
		t.Fatalf("answered from the alert: %+v", q)
	}
}

// A ticket the owner watches has every event sent, whatever is ticked, in its thread, each one shown: routine ones
// silently. Watching is the owner's: an agent cannot set it.
func TestWatchedTicket(t *testing.T) {
	_, _, seen := heraldStub(t)
	d := newRepo(t, `{"conduct": false, "notify_tags": ["question"]}`)
	r, _ := openRepo(d)
	write(t, filepath.Join(d, "imp.json"), `[{"id": "w1", "title": "Watch me", "brief": "b", "priority": 3}]`)
	sw(t, d, "", "ticket", "import", filepath.Join(d, "imp.json"))
	if r.sends("job started", "w1", nil) {
		t.Fatal("an unticked event was sent before the ticket was watched")
	}
	out, code := sw(t, d, "w1", "ticket", "set", "w1", "watch=true")
	if code == 0 || !strings.Contains(out, "REFUSED watch") {
		t.Fatalf("an agent set watch (exit %d): %s", code, out)
	}
	sw(t, d, "", "ticket", "set", "w1", "watch=true")
	thread := "--thread swairm-" + r.Name() + "-w1"
	seen("w1 · Updated", "watched: every event", thread, "--level active", "--sound none")
	sw(t, d, "w1", "run", "--name", "w1-build", "--", "true")
	seen("w1 · Job started", thread, "--level active", "--sound none")
	r.announceOn("w1", "job failed", "build: exit 2", "")
	seen("w1 · Job failed", thread, "--level active", "--sound default")
	if !r.sends("created", "w1", nil) || !r.sends("alert", "w1", nil) {
		t.Fatal("a watched ticket's events are not all sent")
	}
	sw(t, d, "", "ticket", "set", "w1", "watch=false")
	if r.sends("job started", "w1", nil) {
		t.Fatal("an unwatched ticket still has every event sent")
	}
}

// The usage limit is told once for the machine, by the first repository that sends it, with a click that opens
// Claude's usage settings; it is taken away when launching starts again. A repository's own notify command gets the
// settings page as $URL (decision 0091).
func TestUsageLimitNotice(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	_, calls, seen := heraldStub(t)
	until := time.Now().Add(3 * time.Hour)
	off, _ := openRepo(newRepo(t, `{"conduct": false, "notify_tags": ["question"]}`))
	off.tellLimit("acct-a", until) // it sends no usage-limit notice, so it leaves the telling to one that does
	a, _ := openRepo(newRepo(t, `{"conduct": false}`))
	b, _ := openRepo(newRepo(t, `{"conduct": false}`))
	a.tellLimit("acct-a", until)
	l := seen("Swarm: usage limit reached", "--id "+limitNoteID)
	for _, w := range []string{"--on-click open:" + usageSettings, "--level timeSensitive", "Building waits until " + until.Local().Format("Mon 15:04")} {
		if !strings.Contains(l, w) {
			t.Fatalf("the usage-limit notification lacks %q: %s", w, l)
		}
	}
	b.tellLimit("acct-a", until) // another repository sees the same wait
	withdrawLimitNote()
	seen("remove --id " + limitNoteID)
	if got, _ := os.ReadFile(calls); strings.Count(string(got), "usage limit reached") != 1 {
		t.Fatalf("want the wait told once for the machine:\n%s", got)
	}

	told := filepath.Join(t.TempDir(), "told")
	own, _ := openRepo(newRepo(t, `{"conduct": false, "notify": "echo \"$TITLE|$URL\" > `+told+`"}`))
	own.tellLimit("acct-a", until.Add(time.Hour)) // a later wait
	for end := time.Now().Add(5 * time.Second); readFile(told) == "" && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	if got := readFile(told); got != "Swarm: usage limit reached|"+usageSettings+"\n" {
		t.Fatalf("the notify command was told %q", got)
	}
}
