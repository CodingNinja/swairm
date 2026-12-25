package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Telling the owner (decision 0037). One notifier is used: the repository's own notify command when it sets one,
// else Herald (github.com/mdsakalu/herald) where it is installed, else none, and nothing is sent. Herald's
// notifications open the board when clicked. Every event in a ticket's dates (started, taken over, agent
// stopped, landed, bounced, on hold and the rest), each job it starts and ends and each wait its builder begins
// is a notification in the ticket's own thread (a role's jobs and waits in the role's), with a relevance
// that orders it in the stack and a level: routine ones arrive silently, the ones that need a look with a sound
// (dateNotes). Everything about one ticket or role is one thread, as Messages keeps a conversation: its events, and
// its questions, messages and alerts for the owner too, each told once (noteTold); what is about no ticket or role
// is in the repository's thread. The owner ticks what they want sent in notify_tags (decision 0041; sends). A question for the owner is an input notification: a reply box, Yes and No when it is a yes-or-no question, and a button for the asker's default.
// What the owner types or picks is the answer. So is every notification about an open question (decision 0047): the
// "Asked" one, when a ticket's agent asks another agent, and the alert when a ticket has waited too long for an
// answer, which shows the question again with a sound. A small swairm process (notify-reply) waits for it, since Herald
// blocks until the owner responds. When the question is answered anywhere else, by the owner on the board or in
// a terminal, or by a coordinator shift, the notification is withdrawn; unanswered, it goes after
// questionNoteSecs.

const (
	questionNoteSecs = 12 * 60 * 60
	useDefault       = "Use your default"
)

// notifyTag is one box the owner can tick in notify_tags (decision 0041): what a notification is about, or a
// ticket's priority. On: ticked by default.
type notifyTag struct {
	Tag   string `json:"value"`
	Group string `json:"group"`
	Help  string `json:"help"`
	On    bool   `json:"on,omitempty"`
}

// notifyTags are every box in notify_tags, in the order the board's Settings show them. Every event in dateNotes
// has one, its spaces as "-" (a test keeps it complete).
var notifyTags = []notifyTag{
	{"question", "For you", "An agent asks you something only you can decide; answer from the notification", true},
	{"message", "For you", "An agent sends you a message", true},
	{"alert", "For you", "Something needs your look: a ticket waits for an answer (answer from the notification), an investigator could not fix it, an agent was stopped or used twice its token budget", true},
	{"usage-limit", "For you", "The Claude plan's usage limit stopped new agents: the notification opens Claude's usage settings, where a limit reset, if you have one, starts them again", true},
	{"p1", "Ticket priority", "About priority 1 tickets", true},
	{"p2", "Ticket priority", "About priority 2 tickets and tickets with no priority", true},
	{"p3", "Ticket priority", "About priority 3 tickets", true},
	{"landed", "Tickets: needs a look", "A ticket landed on the base", true},
	{"bounced", "Tickets: needs a look", "A reviewer sent a ticket back", true},
	{"hold", "Tickets: needs a look", "A ticket was put on hold", true},
	{"stuck", "Tickets: needs a look", "A ticket looks stuck", true},
	{"stopped", "Tickets: needs a look", "A ticket's agent was stopped before it finished", true},
	{"resumed", "Tickets: needs a look", "Another agent took a ticket over", true},
	{"cancelled", "Tickets: needs a look", "A ticket was cancelled", true},
	{"created", "Tickets: progress", "A ticket was created", false},
	{"started", "Tickets: progress", "A builder started a ticket", false},
	{"review", "Tickets: progress", "A ticket was sent for review", false},
	{"released", "Tickets: progress", "A ticket on hold was released", false},
	{"reopened", "Tickets: progress", "A landed or cancelled ticket was opened again", false},
	{"asked", "Tickets: progress", "A ticket's agent asked another agent a question; answer from the notification", false},
	{"answered", "Tickets: progress", "A ticket's question was answered", false},
	{"messaged", "Tickets: progress", "A ticket's agent was sent a message", false},
	{"investigated", "Tickets: progress", "An investigator looked into a stuck ticket", false},
	{"modified", "Tickets: progress", "A ticket's title, brief or other fields changed", false},
	{"updated", "Tickets: progress", "A ticket’s progress or watch setting changed", false},
	{"focus", "Tickets: progress", "A ticket joined or left the focus", false},
	{"checks-failed", "Tickets: progress", "A ticket's acceptance checks failed; the reason is on the ticket", false},
	{"health", "Repository", "A health check found something new in how the repository is set up (swairm doctor lists them)", true},
	{"job-failed", "Jobs and waits", "A job failed", true},
	{"job-started", "Jobs and waits", "A job started: a build, a test run, a check", false},
	{"job-finished", "Jobs and waits", "A job finished", false},
	{"waiting", "Jobs and waits", "A builder started waiting: for a landing, an answer, a job", false},
}

// defaultNotifyTags are the boxes ticked when notify_tags is not set.
func defaultNotifyTags() []string {
	var on []string
	for _, n := range notifyTags {
		if n.On {
			on = append(on, n.Tag)
		}
	}
	return on
}

// notifyProfile is a named set of boxes: picking it on the board ticks them, and notify_tags may name it
// (["quiet"]), so it follows the profile when boxes are added.
type notifyProfile struct {
	Name  string   `json:"value"`
	Title string   `json:"name"`
	Help  string   `json:"help"`
	Ticks []string `json:"ticks"`
}

// notifyProfiles, quietest first; standard is the default.
var notifyProfiles = func() []notifyProfile {
	var quiet, all []string
	for _, n := range notifyTags {
		all = append(all, n.Tag)
		if n.Group == "For you" || n.Group == "Ticket priority" {
			quiet = append(quiet, n.Tag)
		}
	}
	return []notifyProfile{
		{"quiet", "Quiet", "Only what is for you: questions, messages and alerts", quiet},
		{"standard", "Standard", "What is for you and what needs a look: landings, bounces, holds, stuck or stopped work, failed jobs", defaultNotifyTags()},
		{"verbose", "Verbose", "Everything: every ticket step, every job and wait", all},
	}
}()

// expandNotifyTags is notify_tags with each profile it names replaced by the profile's boxes.
func expandNotifyTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		add := []string{t}
		for _, p := range notifyProfiles {
			if p.Name == t {
				add = p.Ticks
			}
		}
		for _, a := range add {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// sends is whether a notification about what (a notifyTags box) on id, a ticket, a role or "", is sent: its box is
// ticked and, for a ticket, so is the ticket's priority. A ticket the owner watches has every one sent (decision
// 0054). t is id's ticket when it is loaded already.
func (r *Repo) sends(what, id string, t *Ticket) bool {
	if t == nil && id != "" && fileExists(r.ticketFile(id)) {
		t, _ = r.load(id)
	}
	if t != nil && bool(t.Watch) {
		return true
	}
	tags := r.Cfg.NotifyTags
	if !slices.Contains(tags, strings.ReplaceAll(what, " ", "-")) {
		return false
	}
	if id == "" || !fileExists(r.ticketFile(id)) {
		return true
	}
	return t == nil || slices.Contains(tags, fmt.Sprintf("p%d", prio(t)))
}

// heraldPath is the herald command, "" when it is not installed.
var heraldPath = func() string {
	p, _ := exec.LookPath("herald")
	return p
}

// startReply starts the process that waits for the owner's answer to question n in Herald; why is what the
// notification is (questionArgs).
var startReply = func(r *Repo, n int, why string) {
	c := exec.Command(selfPath(), "notify-reply", strconv.Itoa(n), why)
	c.Dir = r.Main
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// about is the thread and subtitle of what is about id, a ticket or a role, whose ticket t is when it is loaded
// already: the ticket's or role's own thread, and the repository's name with the ticket's title. An empty id is the
// repository's thread.
func (r *Repo) about(id string, t *Ticket) (thread, sub string) {
	thread, sub = "swairm-"+r.Name(), r.Name()
	if id == "" {
		return
	}
	if t == nil {
		t, _ = r.load(id)
	}
	if t != nil && t.Title != "" {
		sub += " · " + oneLine(t.Title, 80)
	}
	return thread + "-" + id, sub
}

func (r *Repo) boardURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?repo=%s", boardPort(), url.QueryEscape(r.Name()))
}

// linkFor is the board page a notification about id opens: a ticket's sheet, else the project's board.
func (r *Repo) linkFor(id string) string {
	if id != "" && fileExists(r.ticketFile(id)) {
		return r.boardURL() + "&ticket=" + url.QueryEscape(id)
	}
	return r.boardURL()
}

// jobLink opens the board's Jobs at job name; questionLink, the board's questions at question n, ready to answer.
func (r *Repo) jobLink(name string) string {
	return r.boardURL() + "&job=" + url.QueryEscape(name) + "#jobs"
}

func (r *Repo) questionLink(n int) string {
	return fmt.Sprintf("%s&question=%d#board", r.boardURL(), n)
}

// heraldNote is one Herald notification.
type heraldNote struct {
	Title, Subtitle, Message string
	Thread                   string  // its group in Notification Center
	Level                    string  // passive (silent), active, timeSensitive (through Focus)
	Relevance                float64 // its place in the thread's stack, 0 to 1
	Open                     string  // the page a click on it opens (linkFor, jobLink, questionLink)
	Quiet                    bool    // no sound, whatever its level
}

// dateNotes are how each kind of event in a ticket's dates is told: what it is called, its relevance and its
// level. A kind not listed is told as routine.
var dateNotes = map[string]struct {
	Say   string
	Rel   float64
	Level string
}{
	"created": {"Created", .1, "passive"}, "modified": {"Changed", .15, "passive"}, "updated": {"Updated", .3, "passive"},
	"focus": {"Focus", .3, "passive"}, "messaged": {"Message", .25, "passive"}, "answered": {"Answered", .35, "passive"},
	"started": {"Started", .4, "passive"}, "review": {"Sent for review", .5, "passive"}, "released": {"Released", .45, "passive"},
	"reopened": {"Reopened", .45, "passive"}, "investigated": {"Investigated", .55, "passive"}, "asked": {"Asked", .6, "passive"},
	"resumed": {"Taken over", .55, "active"}, "stopped": {"Agent stopped", .6, "active"}, "cancelled": {"Cancelled", .6, "active"},
	"landed": {"Landed", .7, "active"}, "bounced": {"Bounced", .75, "active"}, "hold": {"Put on hold", .8, "active"},
	"stuck": {"Looks stuck", .85, "active"}, "checks failed": {"Checks failed", .5, "passive"},
	"waiting": {"Waiting", .35, "passive"}, "job started": {"Job started", .3, "passive"},
	"job finished": {"Job finished", .4, "passive"}, "job failed": {"Job failed", .7, "active"},
}

// announceOn tells the owner of one event about id, a ticket or a role, that its dates do not hold: a job, a wait.
// open is the page a click opens; "" is id's (linkFor).
func (r *Repo) announceOn(id, what, note, open string) {
	if heraldPath() == "" && r.guestOf() == "" || os.Getenv("SWAIRM_NO_NOTIFY") != "" || id == "" {
		return
	}
	t := &Ticket{ID: id}
	if x, err := r.load(id); err == nil {
		t = x
	}
	r.announceAt(t, []Dated{{At: time.Now(), What: what, Note: note}}, open)
}

// announce tells the owner of the events just added to ticket t's dates, each in the ticket's thread. Only
// Herald is told: a repository's own notify command hears questions, messages and alerts only.
func (r *Repo) announce(t *Ticket, events []Dated) { r.announceAt(t, events, "") }

func (r *Repo) announceAt(t *Ticket, events []Dated, open string) {
	h, guest := heraldPath(), r.guestOf() != ""
	if h == "" && !guest || len(events) == 0 || os.Getenv("SWAIRM_NO_NOTIFY") != "" {
		return
	}
	for _, d := range events {
		k, ok := dateNotes[d.What]
		if !ok {
			k.Say, k.Rel, k.Level = d.What, .2, "passive"
		}
		if !r.sends(d.What, t.ID, t) {
			continue
		}
		msg := cmp.Or(d.Note, k.Say)
		if d.By != "" && d.By != "swairm" {
			msg += " (" + d.By + ")"
		}
		quiet := k.Level == "passive"
		if quiet && bool(t.Watch) { // a watched ticket's routine events come up too, silently, to stay until closed
			k.Level = "active"
		}
		thread, sub := r.about(t.ID, t)
		n := heraldNote{Title: t.ID + " · " + k.Say, Subtitle: sub, Message: msg, Thread: thread,
			Level: k.Level, Relevance: k.Rel, Open: cmp.Or(open, r.linkFor(t.ID)), Quiet: quiet}
		if guest { // built here for another machine: kept for it to tell the owner there (away.go)
			n.Open = strings.TrimPrefix(n.Open, r.boardURL())
			r.outbox(outNote{Note: &n})
			continue
		}
		r.herald(h, n)
	}
}

func (r *Repo) herald(h string, n heraldNote) {
	c := exec.Command(h, r.heraldArgs(n)...)
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// notify tells the owner, without blocking, of a message or an alert (kind) about id, a ticket or a role ("" for
// none), in its thread. It is whether Herald told them, so the date of the same event need not (noteTold).
func (r *Repo) notify(kind, id, title, message string) bool {
	return r.tellOwner(kind, id, title, message, nil)
}

// notifyQuestion tells the owner of question q, which they can answer from the notification.
func (r *Repo) notifyQuestion(q Question) bool {
	return r.tellOwner("question", q.From, "Swarm question from "+q.From, q.Text, &q)
}

// notifyAsked tells the owner that a ticket's agent asked another agent question q, in an "Asked" notification
// they can answer from. Only Herald is told, as of every ticket event.
func (r *Repo) notifyAsked(q Question) bool { return r.tellOwner("asked", q.From, "", "", &q) }

// alertWait tells the owner that id has waited too long (why) for the answers to qs: each question is shown again,
// with a sound, to answer from its notification. A repository's notify command, or a wait with no open question,
// gets one plain alert.
func (r *Repo) alertWait(id, why string, qs []Question) bool {
	title, msg := "Swarm: "+id+" waits for an answer", id+" "+why
	if len(qs) == 0 || r.Cfg.Notify != "" {
		return r.notify("alert", id, title, msg)
	}
	told := false
	for i := range qs {
		told = r.tellOwner("alert", id, title, msg, &qs[i]) || told
	}
	return told
}

func (r *Repo) tellOwner(kind, id, title, message string, q *Question) bool {
	if os.Getenv("SWAIRM_NO_NOTIFY") != "" || !r.sends(kind, id, nil) {
		return false
	}
	if r.guestOf() != "" { // built here for another machine: kept for it to tell the owner there (away.go)
		r.outbox(outNote{Kind: kind, ID: id, Title: title, Message: message, Q: q})
		return true
	}
	return r.tellNow(kind, id, title, message, q)
}

// tellNow tells the owner on this machine, through the repository's notify command or Herald; it is whether
// Herald told them. A question, message or alert is also queued for the Remote Control session (rcTell), whether
// or not there is a notifier.
func (r *Repo) tellNow(kind, id, title, message string, q *Question) bool {
	if kind == "question" || kind == "message" || kind == "alert" {
		ev := rcEvent{Project: r.Name(), Kind: kind, Who: id, Text: message}
		if q != nil {
			ev.N = q.N
		}
		rcTell(ev)
	}
	return r.showNow(kind, id, title, message, q)
}

// showNow is tellNow without the Remote Control session.
func (r *Repo) showNow(kind, id, title, message string, q *Question) bool {
	link := r.linkFor(id)
	if q != nil {
		link = r.questionLink(q.N)
	}
	var c *exec.Cmd
	switch h := heraldPath(); {
	case r.Cfg.Notify != "" && kind != "asked":
		c = exec.Command("sh", "-c", r.Cfg.Notify)
		c.Env = append(os.Environ(), "TITLE="+title, "MESSAGE="+message, "URL="+link)
	case h == "":
		return false // no notifier: doctor says how to get one
	case q != nil:
		r.showQuestion(q.N, kind)
		return true
	default:
		thread, sub := r.about(id, nil)
		c = exec.Command(h, r.heraldArgs(heraldNote{Title: title, Subtitle: sub, Message: message, Thread: thread, Level: "active", Relevance: .9, Open: link})...)
	}
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
	return r.Cfg.Notify == ""
}

// heraldArgs are a notification's flags; a click on it opens its page (Open), else the repository's board. A
// passive or quiet one is silent.
func (r *Repo) heraldArgs(n heraldNote) []string {
	return []string{"--title", n.Title, "--subtitle", n.Subtitle, "--message", n.Message, "--thread", n.Thread,
		"--on-click", "open:" + cmp.Or(n.Open, r.boardURL()), "--sound", map[bool]string{true: "none", false: "default"}[n.Level == "passive" || n.Quiet],
		"--level", n.Level, "--relevance", strconv.FormatFloat(n.Relevance, 'f', 2, 64)}
}

// noteID names question n's notification, so it can be withdrawn.
func (r *Repo) noteID(n int) string { return fmt.Sprintf("swairm-%s-q%d", r.Name(), n) }

// showQuestion shows question n as a notification the owner answers from; why is what it is (questionArgs). One
// already shown or queued is kept, except for an alert: that replaces it, so the question comes up again with a
// sound.
func (r *Repo) showQuestion(n int, why string) {
	if r.replyWaiting(n) {
		if why != "alert" {
			return
		}
		r.stopReply(n, true)
	}
	startReply(r, n, why)
}

// replyWaiting is whether a notify-reply process shows question n, or waits its turn to.
func (r *Repo) replyWaiting(n int) bool {
	b, err := os.ReadFile(r.p("notify", fmt.Sprintf("q%d.pid", n)))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && pid > 1 && pid != os.Getpid() && alive(pid)
}

// questionArgs make question q an input notification that waits for the owner for secs and prints what they did
// as JSON. why is what it is: "question", one to the owner; "asked", one agent asking another, shown silently; or
// "alert", a question that has waited too long for its answer. Shown again, it is passive: it replaces the one
// already there without a banner or a sound.
func (r *Repo) questionArgs(q Question, why string, secs int, again bool) []string {
	thread, sub := r.about(q.From, nil)
	title, msg, level, rel := "Swarm question from "+q.From, q.Text, "timeSensitive", 1.0
	switch {
	case why == "alert":
		title = "Swarm: " + q.From + " waits for an answer"
		msg = fmt.Sprintf("Q%d to %s, asked %s ago: %s", q.N, cmp.Or(map[bool]string{true: "you"}[q.To == "human"], q.To), ago(time.Since(q.At)), q.Text)
	case q.To != "human":
		title = fmt.Sprintf("Swarm question from %s to %s", q.From, q.To)
	}
	if why == "asked" {
		level, rel = "passive", dateNotes["asked"].Rel
	}
	if again {
		level = "passive"
	}
	a := append(r.heraldArgs(heraldNote{Title: title, Subtitle: sub, Message: msg,
		Thread: thread, Level: level, Relevance: rel, Open: r.questionLink(q.N)}),
		"--id", r.noteID(q.N), "--reply", "Type your answer…", "--timeout", strconv.Itoa(secs), "--json")
	var acts []string
	if yesNo(q.Text) {
		acts = append(acts, "Yes", "No")
	}
	if q.Default != "" {
		acts = append(acts, useDefault)
	}
	if len(acts) > 0 {
		a = append(a, "--actions", strings.Join(acts, ","))
	}
	return a
}

var (
	ynAsk   = regexp.MustCompile(`(?i)^(should|shall|can|could|may|might|do|does|did|is|are|was|were|will|would|have|has|had|ok|okay|want|proceed|continue|go ahead)\b`)
	ynMark  = regexp.MustCompile(`(?i)\(y/n\)|\[y/n\]|\byes/no\b|\byes or no\b`)
	ynOr    = regexp.MustCompile(`(?i)\bor\b`)
	ynOrNot = regexp.MustCompile(`(?i)\bor not\s*\?\s*$`)
	ynSplit = regexp.MustCompile(`[.!?:;\n]\s+`)
)

// yesNo is whether a question can be answered yes or no: its last sentence asks with "should", "can", "is" and
// the like, and offers no choice ("A or B?"), or it says (y/n) or yes/no.
func yesNo(text string) bool {
	t := strings.TrimSpace(text)
	if ynMark.MatchString(t) {
		return true
	}
	if !strings.HasSuffix(t, "?") {
		return false
	}
	parts := ynSplit.Split(t, -1)
	last := strings.TrimSpace(parts[len(parts)-1])
	return ynAsk.MatchString(last) && (!ynOr.MatchString(last) || ynOrNot.MatchString(last))
}

// heraldAnswer is the answer in Herald's JSON reply to question q: what the owner typed, Yes or No, or the
// asker's default; false when they dismissed it or it timed out.
func heraldAnswer(out []byte, q Question) (string, bool) {
	var v struct {
		Type  string  `json:"activationType"`
		Value string  `json:"activationValue"`
		Text  *string `json:"userText"`
	}
	if json.Unmarshal(out, &v) != nil {
		return "", false
	}
	switch {
	case v.Type == "replied" && v.Text != nil && strings.TrimSpace(*v.Text) != "":
		return strings.TrimSpace(*v.Text), true
	case v.Type != "actionClicked":
		return "", false
	case v.Value == useDefault:
		return "Go with your default: " + q.Default, q.Default != ""
	case v.Value == "Yes", v.Value == "No":
		return strings.ToLower(v.Value), true
	}
	return v.Value, v.Value != ""
}

// cmdNotifyReply is the process showQuestion starts: it shows question n in Herald, waits for the owner, and
// records what they answered. It is not in the help: nobody runs it by hand. An alert is shown for
// questionNoteSecs from when it starts; a question or an "Asked", for questionNoteSecs from when it was asked.
//
// Herald hands a click on any of its notifications to whichever herald process is waiting, and its reply does not
// say which notification it came from. So one question notification is shown on the machine at a time (the others
// queue on questionLock), any other question notification left over is removed first, and a dismissal or click
// that leaves this question's notification in place was for another one: the question is shown again, quietly.
func cmdNotifyReply(e *Env, r *Repo, args []string) int {
	if len(args) < 1 || len(args) > 2 {
		return e.usage("notify-reply <n> [question|asked|alert]")
	}
	why, start := "question", time.Time{}
	if len(args) == 2 {
		why = args[1]
	}
	if why == "alert" {
		start = time.Now()
	}
	n, err := strconv.Atoi(args[0])
	h := heraldPath()
	if err != nil || h == "" {
		return 1
	}
	qf := r.p("questions", fmt.Sprintf("%06d.json", n))
	var q Question
	if readJSON(qf, &q) != nil || q.Answer != "" {
		return 0
	}
	os.MkdirAll(r.p("notify"), 0o755)
	pidf := r.p("notify", fmt.Sprintf("q%d.pid", n))
	os.WriteFile(pidf, []byte(strconv.Itoa(os.Getpid())), 0o644)
	defer os.Remove(pidf)
	withLock(filepath.Join(machineHome(), "herald-question.lock"), func() error {
		for _, id := range heraldListed(h) {
			if heraldQuestionID.MatchString(id) && id != r.noteID(n) {
				exec.Command(h, "remove", "--id", id).Run()
			}
		}
		for again := false; ; again = true {
			if readJSON(qf, &q) != nil || q.Answer != "" {
				return nil
			}
			left := questionNoteSecs - int(time.Since(cmp.Or(start, q.At)).Seconds())
			if left <= 0 {
				r.event("NOTIFY Q%d closed with no answer: timeout", n)
				break
			}
			out, err := exec.Command(h, r.questionArgs(q, why, left, again)...).Output()
			if text, ok := heraldAnswer(out, q); ok {
				if err := r.answerOwner(n, text); err == nil {
					e.say("ANSWERED Q%d from the notification", n)
				}
				return nil
			}
			var v struct {
				Type string `json:"activationType"`
			}
			json.Unmarshal(out, &v)
			how := cmp.Or(v.Type, oneLine(string(out), 120))
			if err != nil {
				how = cmp.Or(how, err.Error())
			}
			if (v.Type == "dismissed" || v.Type == "defaultActionClicked") && r.stillShown(h, n) {
				r.event("NOTIFY Q%d shown again: Herald passed it a %s meant for another notification", n, v.Type)
				continue
			}
			// Closed with no answer (dismissed, timed out): the events log says how, the board still asks.
			r.event("NOTIFY Q%d closed with no answer: %s", n, how)
			break
		}
		exec.Command(h, "remove", "--id", r.noteID(n)).Run()
		return nil
	})
	return 0
}

var (
	heraldQuestionID = regexp.MustCompile(`^swairm-.+-q[0-9]+$`)
	heraldListLag    = 3 * time.Second // herald list shows a change only after a moment
)

// heraldListed are the ids of the notifications Herald has in Notification Center.
func heraldListed(h string) []string {
	out, _ := exec.Command(h, "list", "--json").Output()
	var v []struct {
		ID string `json:"id"`
	}
	json.Unmarshal(out, &v)
	ids := make([]string, len(v))
	for i, x := range v {
		ids[i] = x.ID
	}
	return ids
}

// stillShown is whether question n's notification is still in Notification Center.
func (r *Repo) stillShown(h string, n int) bool {
	time.Sleep(heraldListLag)
	return slices.Contains(heraldListed(h), r.noteID(n))
}

// withdrawQuestion takes question n's notification away once it is answered: the process waiting on it stops, and
// Herald removes it from Notification Center. Its event for the Remote Control session is taken back too.
func (r *Repo) withdrawQuestion(n int) { r.stopReply(n, false) }

// stopReply stops the process that shows question n, or waits its turn to, and removes its notification; wait:
// before returning, so that a new one can take its place. Without wait the question is answered, here or on the
// machine that builds its project (tellFrom), so its Remote Control event goes too.
func (r *Repo) stopReply(n int, wait bool) {
	if !wait {
		rcWithdraw(r.Name(), n)
	}
	if r.guestOf() != "" { // its notification is on the machine the project is built for (away.go)
		if os.Getenv("SWAIRM_NO_NOTIFY") == "" {
			r.outbox(outNote{Withdraw: n})
		}
		return
	}
	pidf := r.p("notify", fmt.Sprintf("q%d.pid", n))
	if b, err := os.ReadFile(pidf); err == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 1 && pid != os.Getpid() && alive(pid) {
			stopPid(pid)
		}
		os.Remove(pidf)
	}
	if h := heraldPath(); h != "" && os.Getenv("SWAIRM_NO_NOTIFY") == "" {
		c := exec.Command(h, "remove", "--id", r.noteID(n))
		if wait {
			c.Run()
			return
		}
		detach(c)
		if c.Start() == nil {
			go c.Wait()
		}
	}
}

// notifierName is the notifier in use for doctor: the repository's command, herald, or "".
func notifierName(cfgNotify string) string {
	return cmp.Or(map[bool]string{true: "notify command"}[cfgNotify != ""], map[bool]string{true: "herald"}[heraldPath() != ""])
}

// usageSettings is the page of Claude's settings where the owner uses a limit reset (decision 0091).
const (
	usageSettings = "https://claude.ai/settings/usage"
	limitNoteID   = "swairm-usage-limit"
)

// tellLimit tells the owner that account acct's usage limit stopped launching until until, once for the machine:
// the first repository's supervisor to see the wait tells (usageLimit.Told). A click opens Claude's usage settings;
// a limit reset used there ends the wait at the daemon's next reading (noteReading). A repository's own notify
// command is told instead of Herald, with the settings page as $URL.
func (r *Repo) tellLimit(acct string, until time.Time) {
	h := heraldPath()
	if os.Getenv("SWAIRM_NO_NOTIFY") != "" || h == "" && r.Cfg.Notify == "" || !r.sends("usage-limit", "", nil) {
		return
	}
	first := false
	setLimit(acct, func(l *usageLimit) bool {
		first = !l.Told.Equal(until)
		l.Told = until
		return first
	})
	if !first {
		return
	}
	title := "Swarm: usage limit reached"
	msg := fmt.Sprintf("Building waits until %s. Have a limit reset? Click to use it and building carries on.", until.Local().Format("Mon 15:04"))
	var c *exec.Cmd
	if r.Cfg.Notify != "" {
		c = exec.Command("sh", "-c", r.Cfg.Notify)
		c.Env = append(os.Environ(), "TITLE="+title, "MESSAGE="+msg, "URL="+usageSettings)
	} else {
		c = exec.Command(h, append(r.heraldArgs(heraldNote{Title: title, Subtitle: "Claude usage limit", Message: msg,
			Thread: "swairm", Level: "timeSensitive", Relevance: .8, Open: usageSettings}), "--id", limitNoteID)...)
	}
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// withdrawLimitNote takes the usage-limit notification away: launching has started again.
func withdrawLimitNote() {
	h := heraldPath()
	if h == "" || os.Getenv("SWAIRM_NO_NOTIFY") != "" {
		return
	}
	c := exec.Command(h, "remove", "--id", limitNoteID)
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}
