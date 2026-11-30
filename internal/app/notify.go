package app

import (
	"cmp"
	"encoding/json"
	"fmt"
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
// is in the repository's thread. Each notification has tags, and notify_tags picks the ones sent (decision 0039;
// noteTags, wants). A question for the owner is an input notification: a reply box, Yes and No when it is a yes-or-no question, and a button for the asker's default.
// What the owner types or picks is the answer. A small swairm process (notify-reply) waits for it, since Herald
// blocks until the owner responds. When the question is answered anywhere else, by the owner on the board or in
// a terminal, or by a coordinator shift, the notification is withdrawn; unanswered, it goes after
// questionNoteSecs.

const (
	questionNoteSecs = 12 * 60 * 60
	useDefault       = "Use your default"
)

// defaultNotifyTags are the notifications sent when notify_tags is not set: what is for the owner and what needs a
// look, no routine events.
var defaultNotifyTags = []string{"question", "message", "alert", "look"}

// noteTags are one notification's tags, which notify_tags picks by: all; its kind (question, message, alert, event,
// job, wait); look when it needs a look, else routine; its event, if any, with "-" for spaces (job-failed); and
// for a ticket ticket, p1 to p3 and urgent, for a role role. t is id's ticket when it is loaded already.
func (r *Repo) noteTags(kind, event string, look bool, id string, t *Ticket) []string {
	tags := []string{"all", kind, map[bool]string{true: "look", false: "routine"}[look]}
	if event != "" {
		tags = append(tags, strings.ReplaceAll(event, " ", "-"))
	}
	switch {
	case id == "":
	case !fileExists(r.ticketFile(id)):
		tags = append(tags, "role")
	default:
		if t == nil {
			t, _ = r.load(id)
		}
		tags = append(tags, "ticket")
		if t != nil {
			tags = append(tags, fmt.Sprintf("p%d", prio(t)))
			if t.Urgent {
				tags = append(tags, "urgent")
			}
		}
	}
	return tags
}

// wants is whether a notification with these tags is sent: a notify_tags rule matches it and no "-" rule does. A
// rule is a tag, or tags joined by "+" that must all be there.
func (r *Repo) wants(tags []string) bool {
	send := false
	for _, rule := range r.Cfg.NotifyTags {
		rule = strings.ToLower(strings.TrimSpace(rule))
		not := strings.HasPrefix(rule, "-")
		rule = strings.TrimPrefix(rule, "-")
		if rule == "" || slices.ContainsFunc(strings.Split(rule, "+"), func(p string) bool { return !slices.Contains(tags, p) }) {
			continue
		}
		if not {
			return false
		}
		send = true
	}
	return send
}

// heraldPath is the herald command, "" when it is not installed.
var heraldPath = func() string {
	p, _ := exec.LookPath("herald")
	return p
}

// startReply starts the process that waits for the owner's answer to question n in Herald.
var startReply = func(r *Repo, n int) {
	c := exec.Command(selfPath(), "notify-reply", strconv.Itoa(n))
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
	return fmt.Sprintf("http://127.0.0.1:%d/?repo=%s", boardPort(), r.Name())
}

// heraldNote is one Herald notification.
type heraldNote struct {
	Title, Subtitle, Message string
	Thread                   string  // its group in Notification Center
	Level                    string  // passive (silent), active, timeSensitive (through Focus)
	Relevance                float64 // its place in the thread's stack, 0 to 1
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
	"stuck":   {"Looks stuck", .85, "active"},
	"waiting": {"Waiting", .35, "passive"}, "job started": {"Job started", .3, "passive"},
	"job finished": {"Job finished", .4, "passive"}, "job failed": {"Job failed", .7, "active"},
}

// announceOn tells the owner of one event about id, a ticket or a role, that its dates do not hold: a job, a wait.
func (r *Repo) announceOn(id, what, note string) {
	if heraldPath() == "" || os.Getenv("SWAIRM_NO_NOTIFY") != "" || id == "" {
		return
	}
	t := &Ticket{ID: id}
	if x, err := r.load(id); err == nil {
		t = x
	}
	r.announce(t, []Dated{{At: time.Now(), What: what, Note: note}})
}

// announce tells the owner of the events just added to ticket t's dates, each in the ticket's thread. Only
// Herald is told: a repository's own notify command hears questions, messages and alerts only.
func (r *Repo) announce(t *Ticket, events []Dated) {
	h := heraldPath()
	if h == "" || len(events) == 0 || os.Getenv("SWAIRM_NO_NOTIFY") != "" {
		return
	}
	for _, d := range events {
		k, ok := dateNotes[d.What]
		if !ok {
			k.Say, k.Rel, k.Level = d.What, .2, "passive"
		}
		kind := map[bool]string{true: "job", false: "event"}[strings.HasPrefix(d.What, "job ")]
		if d.What == "waiting" {
			kind = "wait"
		}
		if !r.wants(r.noteTags(kind, d.What, k.Level != "passive", t.ID, t)) {
			continue
		}
		msg := cmp.Or(d.Note, k.Say)
		if d.By != "" && d.By != "swairm" {
			msg += " (" + d.By + ")"
		}
		thread, sub := r.about(t.ID, t)
		r.herald(h, heraldNote{Title: t.ID + " · " + k.Say, Subtitle: sub, Message: msg, Thread: thread,
			Level: k.Level, Relevance: k.Rel})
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
// none), in its thread.
func (r *Repo) notify(kind, id, title, message string) { r.tellOwner(kind, id, title, message, nil) }

// notifyQuestion tells the owner of question q, which they can answer from the notification.
func (r *Repo) notifyQuestion(q Question) {
	r.tellOwner("question", q.From, "Swarm question from "+q.From, q.Text, &q)
}

func (r *Repo) tellOwner(kind, id, title, message string, q *Question) {
	if os.Getenv("SWAIRM_NO_NOTIFY") != "" || !r.wants(r.noteTags(kind, "", true, id, nil)) {
		return
	}
	url := r.boardURL()
	var c *exec.Cmd
	switch h := heraldPath(); {
	case r.Cfg.Notify != "":
		c = exec.Command("sh", "-c", r.Cfg.Notify)
		c.Env = append(os.Environ(), "TITLE="+title, "MESSAGE="+message, "URL="+url)
	case h == "":
		return // no notifier: doctor says how to get one
	case q != nil:
		startReply(r, q.N)
		return
	default:
		thread, sub := r.about(id, nil)
		c = exec.Command(h, r.heraldArgs(heraldNote{Title: title, Subtitle: sub, Message: message, Thread: thread, Level: "active", Relevance: .9})...)
	}
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// heraldArgs are a notification's flags; a click on it opens the repository's board. A passive one is silent.
func (r *Repo) heraldArgs(n heraldNote) []string {
	return []string{"--title", n.Title, "--subtitle", n.Subtitle, "--message", n.Message, "--thread", n.Thread,
		"--on-click", "open:" + r.boardURL(), "--sound", map[bool]string{true: "none", false: "default"}[n.Level == "passive"],
		"--level", n.Level, "--relevance", strconv.FormatFloat(n.Relevance, 'f', 2, 64)}
}

// noteID names question n's notification, so it can be withdrawn.
func (r *Repo) noteID(n int) string { return fmt.Sprintf("swairm-%s-q%d", r.Name(), n) }

// questionArgs make question q an input notification that waits for the owner for secs and prints what they did
// as JSON. Shown again, it is passive: it replaces the one already there without a banner or a sound.
func (r *Repo) questionArgs(q Question, secs int, again bool) []string {
	thread, sub := r.about(q.From, nil)
	a := append(r.heraldArgs(heraldNote{Title: "Swarm question from " + q.From, Subtitle: sub, Message: q.Text,
		Thread: thread, Level: map[bool]string{false: "timeSensitive", true: "passive"}[again], Relevance: 1}),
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

// cmdNotifyReply is the process notifyQuestion starts: it shows question n in Herald, waits for the owner, and
// records what they answered. It is not in the help: nobody runs it by hand.
//
// Herald hands a click on any of its notifications to whichever herald process is waiting, and its reply does not
// say which notification it came from. So one question notification is shown on the machine at a time (the others
// queue on questionLock), any other question notification left over is removed first, and a dismissal or click
// that leaves this question's notification in place was for another one: the question is shown again, quietly.
func cmdNotifyReply(e *Env, r *Repo, args []string) int {
	if len(args) != 1 {
		return e.usage("notify-reply <n>")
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
			left := questionNoteSecs - int(time.Since(q.At).Seconds())
			if left <= 0 {
				r.event("NOTIFY Q%d closed with no answer: timeout", n)
				break
			}
			out, err := exec.Command(h, r.questionArgs(q, left, again)...).Output()
			if text, ok := heraldAnswer(out, q); ok {
				if _, err := r.answer(n, "human", text, false); err == nil {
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
// Herald removes it from Notification Center.
func (r *Repo) withdrawQuestion(n int) {
	pidf := r.p("notify", fmt.Sprintf("q%d.pid", n))
	if b, err := os.ReadFile(pidf); err == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 1 && pid != os.Getpid() && alive(pid) {
			stopPid(pid)
		}
		os.Remove(pidf)
	}
	if h := heraldPath(); h != "" && os.Getenv("SWAIRM_NO_NOTIFY") == "" {
		c := exec.Command(h, "remove", "--id", r.noteID(n))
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
