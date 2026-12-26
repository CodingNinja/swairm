package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Msg struct {
	N    int       `json:"n"`
	At   time.Time `json:"at"`
	From string    `json:"from"`
	To   string    `json:"to"`
	Text string    `json:"text"`
}

type Question struct {
	N        int       `json:"n"`
	At       time.Time `json:"at"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Text     string    `json:"text"`
	Default  string    `json:"default,omitempty"`
	Answer   string    `json:"answer,omitempty"`
	By       string    `json:"by,omitempty"`
	Answered time.Time `json:"answered,omitzero"`
	// Confirmed: the asker said the answer settles it (swairm confirm), so its answerer ends. Followups: how often
	// the asker said the answer left something open (swairm followup); each is added to Text.
	Confirmed time.Time `json:"confirmed,omitzero"`
	Followups int       `json:"followups,omitempty"`
	Repo      string    `json:"repo,omitempty"` // its repository, on the board's All projects only
	On        string    `json:"on,omitempty"`   // the machine whose part of the project it was asked in: it is answered there
}

func (r *Repo) send(from, to, text string) (Msg, error) {
	n, err := r.next("msg")
	if err != nil {
		return Msg{}, err
	}
	m := Msg{N: n, At: time.Now(), From: from, To: strings.ToLower(to), Text: text}
	return m, writeJSON(r.p("msgs", fmt.Sprintf("%08d.json", n)), m)
}

// msgCache holds every message read, by file: a message never changes once sent, and the board's transcripts
// read them all every two seconds.
var msgCache sync.Map

func (r *Repo) msgsAfter(n int) []Msg {
	var out []Msg
	for _, f := range listJSON(r.p("msgs")) {
		k, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json"))
		if k <= n {
			continue
		}
		if m, ok := readMsg(f); ok {
			out = append(out, m)
		}
	}
	return out
}

func readMsg(f string) (Msg, bool) {
	if m, ok := msgCache.Load(f); ok {
		return m.(Msg), true
	}
	var m Msg
	if readJSON(f, &m) != nil {
		return m, false
	}
	msgCache.Store(f, m)
	return m, true
}

// msgsSince returns the messages sent after t, oldest first. It reads back from the newest and stops at the first
// older one, never the whole history.
func (r *Repo) msgsSince(t time.Time) []Msg {
	fs := listJSON(r.p("msgs"))
	var out []Msg
	for i := len(fs) - 1; i >= 0; i-- {
		m, ok := readMsg(fs[i])
		if !ok {
			continue
		}
		if !m.At.After(t) {
			break
		}
		out = append(out, m)
	}
	slices.Reverse(out)
	return out
}

// handedOn: how many messages the builder before read after its last save that the next builder's card repeats.
const handedOn = 5

// everyoneFresh: how long a message to everyone still reaches a ticket that starts (decision 0086).
const everyoneFresh = 24 * time.Hour

// staleNews: a message to everyone, not the gate's, that is over a day old. It was news for who was at work when
// it was sent. A ticket that started weeks later was still shown it as not yet acted on: a call to stop for a
// restart long done, and a rule for one day's demo three weeks after the day. A rule for every later builder
// belongs on the card itself (brief_common), where it can be changed and taken away.
func staleNews(m Msg) bool {
	return m.To == "all" && m.From != "gate" && time.Since(m.At) > everyoneFresh
}

// forAgent: a message to the agent that was running, not to its ticket. The next builder must not obey it.
func forAgent(m Msg) bool {
	return m.From == "swairm" && (strings.HasPrefix(m.Text, "WRAP UP") || strings.HasPrefix(m.Text, "TOKENS"))
}

// handover is what was sent to a ticket that its next builder cannot know from the save note, and the ticket's
// questions still without an answer. The messages are every unread one (of those to everyone only the last day's,
// staleNews, and of the gate's notices only the one that still holds, gateNow) and the last handedOn that its
// builder read after its last save, since it ended without recording them; an answer is a message too. They go on
// the card and are marked read: the card is the builder's prompt, which no pipe cuts short.
// One builder asked a question as it wrapped up at its context limit and ended; the answer came a minute later.
// The fresh builder's first command printed it above a `| tail`, and it then waited 30 minutes for an answer.
func (r *Repo) handover(t *Ticket) (ms []Msg, open []Question) {
	since := t.Started
	if n := len(t.Log); n > 0 {
		since = t.Log[n-1].At
	}
	seen := r.seen(t.ID)
	if !since.IsZero() {
		for _, m := range r.msgsSince(since) {
			if m.N <= seen && m.To == t.ID && m.From != t.ID && !forAgent(m) {
				ms = append(ms, m)
			}
		}
		ms = ms[max(0, len(ms)-handedOn):]
	}
	last := seen
	var unread []Msg
	for _, m := range r.msgsAfter(seen) {
		last = m.N
		if forMe(m, t.ID) && !forAgent(m) && !staleNews(m) {
			unread = append(unread, m)
		}
	}
	ms = append(ms, gateNow(unread)...)
	r.markSeen(t.ID, last)
	for _, q := range r.questions() {
		if q.From == t.ID && q.Answer == "" {
			open = append(open, q)
		}
	}
	return ms, open
}

// gateNow drops the gate's notices to everyone (RED base ..., GREEN base ...) that a later one replaced, and the
// last one too unless it is RED (decision 0085). Each was true when it was sent, and a ticket that starts needs
// the base as it is now: every new card in one repository listed 18 red runs, three weeks of them, as not yet
// acted on. A builder at work gets each notice as it comes, through unread.
func gateNow(ms []Msg) []Msg {
	notice := func(m Msg) bool { return m.From == "gate" && m.To == "all" }
	last := -1
	for i, m := range ms {
		if notice(m) {
			last = i
		}
	}
	var out []Msg
	for i, m := range ms {
		if notice(m) && (i != last || !strings.HasPrefix(m.Text, "RED")) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func forMe(m Msg, who string) bool {
	return m.From != who && (m.To == who || m.To == "all")
}

func (r *Repo) seen(who string) int {
	b, _ := os.ReadFile(r.p("seen", who))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func (r *Repo) markSeen(who string, n int) {
	if n > r.seen(who) {
		_ = os.WriteFile(r.p("seen", who), []byte(strconv.Itoa(n)), 0o644)
	}
}

// unread returns the messages for who after their cursor, and the newest message number looked at.
func (r *Repo) unread(who string) ([]Msg, int) {
	var out []Msg
	last := r.seen(who)
	for _, m := range r.msgsAfter(last) {
		last = m.N
		if forMe(m, who) {
			out = append(out, m)
		}
	}
	return out, last
}

// sayUnread prints who's unread messages and marks them read; it reports whether there were any.
func (r *Repo) sayUnread(e *Env, who string) bool {
	if who == "" || who == "main" {
		return false
	}
	ms, last := r.unread(who)
	for _, m := range ms {
		e.say("%s", fmtMsg(m))
	}
	if len(ms) > 0 {
		r.markSeen(who, last)
	}
	return len(ms) > 0
}

// fmtMsg is a message as it is shown: its time, and its date too when it was not sent today, so its reader can
// tell this morning's from last week's.
func fmtMsg(m Msg) string {
	at, now := m.At.Local(), time.Now()
	when := at.Format("15:04")
	if at.Year() != now.Year() || at.YearDay() != now.YearDay() {
		when = at.Format("01-02 15:04")
	}
	return fmt.Sprintf("MSG %s>%s %s: %s", m.From, m.To, when, m.Text)
}

// hooked: the caller is a daemon agent with the message hook (hook.go). Its messages reach it after the tool call,
// as context it cannot cut short; printed at the top of a command they were lost to `swairm ... | tail`.
func hooked() bool { return os.Getenv("SWAIRM_HOOK") != "" }

// banner prints up to five unread messages and open questions for who at the top of a command's output. A hooked
// agent's messages are left to its hook.
func (r *Repo) banner(e *Env, who string) {
	if !hooked() {
		ms, last := r.unread(who)
		for i, m := range ms {
			if i == 5 {
				e.say("... %d more: swairm inbox", len(ms)-5)
				last = ms[4].N
				break
			}
			e.say("%s", fmtMsg(m))
		}
		r.markSeen(who, last)
	}
	if qs := r.openQuestions(who); len(qs) > 0 {
		e.say("QUESTIONS for you: %d (swairm inbox)", len(qs))
	}
	if who == "conductor" && os.Getenv("SWAIRM_AGENT") == "" {
		r.shiftBanner(e)
	}
}

// shiftBanner tells a conductor session that a coordinator shift started while it was away is still working: the
// shift owns the questions it picked up. Without it a session came back, worked on a question the shift answered
// a minute later, and filed a duplicate ticket.
func (r *Repo) shiftBanner(e *Env) {
	for _, a := range r.runningAgents() {
		if a.Role == "conductor" {
			e.say("SHIFT %s has been coordinating since %s: it answers the open questions. Leave them to it until it ends (swairm status).", a.Name, a.Started.Format("15:04"))
		}
	}
}

// ownerBanner is the front end's one line: questions only the owner can answer.
func (r *Repo) ownerBanner(e *Env) {
	if qs := r.openQuestions("human"); len(qs) > 0 {
		e.say("QUESTIONS for the owner: %d (swairm inbox --as human)", len(qs))
	}
}

func (r *Repo) questions() []Question {
	var out []Question
	for _, f := range listJSON(r.p("questions")) {
		var q Question
		if readJSON(f, &q) == nil {
			out = append(out, q)
		}
	}
	return out
}

// openQuestions are unanswered questions addressed to who. The conductor also sees the human's, but none asked in a
// part another machine builds: that machine's conductor has those.
func (r *Repo) openQuestions(who string) []Question {
	var out []Question
	for _, q := range r.questions() {
		if q.Answer == "" && (q.To == who || who == "conductor" && q.To == "human") && (who != "conductor" || r.questionOn(q) == "") {
			out = append(out, q)
		}
	}
	return out
}

func fmtQ(q Question) string {
	from := q.From
	if q.On != "" {
		from += " on " + q.On
	}
	s := fmt.Sprintf("Q%d %s>%s: %s", q.N, from, q.To, q.Text)
	if q.Default != "" {
		s += fmt.Sprintf(" (default: %s)", q.Default)
	}
	return s
}

// resolveTo turns owner:<path> into the ticket that owns the path. A recipient that is no role here (human,
// conductor, reviewer, all) and no ticket becomes the conductor: only the conductor's questions start a shift, so one
// to a role nobody plays would wait unseen. note then says so, ready to follow the reply line.
func (r *Repo) resolveTo(to string) (to2, note string, err error) {
	if p, ok := strings.CutPrefix(to, "owner:"); ok {
		if o := r.owner(p, ""); o != "" {
			return o, "", nil
		}
		return "", "", fmt.Errorf("nobody owns %s", p)
	}
	to = strings.ToLower(to)
	switch to {
	case "human", "conductor", "reviewer", "all":
		return to, "", nil
	}
	if r.ticketExists(to) {
		return to, "", nil
	}
	return "conductor", fmt.Sprintf(" (nobody is %q here)", to), nil
}

func cmdMsg(e *Env, r *Repo, who string, args []string) int {
	if len(args) < 2 {
		return e.usage(`msg <ticket|role|all|human|owner:<path>> "one line"`)
	}
	to, note, err := r.resolveTo(args[0])
	if err != nil {
		return e.fail(err)
	}
	m, err := r.send(who, to, strings.Join(args[1:], " "))
	if err != nil {
		return e.fail(err)
	}
	if to == "human" {
		told := r.notify("message", who, "Swarm message from "+who, m.Text)
		if fileExists(r.ticketFile(who)) { // in its dates, so its notification opens where the message is
			r.noteTold(who, "messaged", "to the owner: "+m.Text, r.by(), told)
		}
	}
	if fileExists(r.ticketFile(m.To)) {
		r.dateMsg(m.To, who, m.Text)
	}
	if to == "all" {
		// Said at the moment of sending: a rule sent this way reaches no ticket that starts after a day.
		note += `: those at work now, and tickets that start within a day. A rule for every later builder goes in brief_common (swairm config brief_common="...")`
	}
	e.say("SENT %d to %s%s", m.N, to, note)
	return 0
}

func cmdAsk(e *Env, r *Repo, who string, args []string) int {
	var def string
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--default" && i+1 < len(args) {
			def = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	if len(rest) < 2 {
		return e.usage(`ask <ticket|role|human> "question" [--default "what I do if nobody answers"]`)
	}
	to, note, err := r.resolveTo(rest[0])
	if err != nil {
		return e.fail(err)
	}
	n, err := r.next("question")
	if err != nil {
		return e.fail(err)
	}
	q := Question{N: n, At: time.Now(), From: who, To: to, Text: strings.Join(rest[1:], " "), Default: def}
	if err := writeJSON(r.p("questions", fmt.Sprintf("%06d.json", n)), q); err != nil {
		return e.fail(err)
	}
	r.event("ASK Q%d %s>%s %s", n, who, to, q.Text)
	told := false
	switch {
	case to == "human":
		told = r.notifyQuestion(q)
	case fileExists(r.ticketFile(who)):
		told = r.notifyAsked(q)
	}
	if fileExists(r.ticketFile(who)) {
		r.noteTold(who, "asked", fmt.Sprintf("Q%d to %s: %s", n, to, q.Text), r.by(), told)
	}
	if def != "" {
		e.say("ASKED Q%d to %s%s. Go on with the default; an answer arrives as a message.", n, to, note)
	} else {
		e.say("ASKED Q%d to %s%s. Wait for it: swairm wait answer:%d", n, to, note, n)
	}
	return 0
}

// answerArgs reads answer's arguments: <n> [--replace] "text".
func answerArgs(args []string) (n int, text string, replace, ok bool) {
	var rest []string
	for _, a := range args {
		if a == "--replace" {
			replace = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) < 2 {
		return 0, "", false, false
	}
	n, err := qNum(rest[0])
	return n, strings.Join(rest[1:], " "), replace, err == nil
}

func cmdAnswer(e *Env, r *Repo, who string, args []string) int {
	n, text, replace, ok := answerArgs(args)
	if !ok {
		return e.usage(`answer <n> [--replace] "text"`)
	}
	q, err := r.answer(n, who, text, replace)
	if err != nil {
		return e.fail(err)
	}
	e.say("ANSWERED Q%d (sent to %s)", q.N, q.From)
	return 0
}

// answer records the answer and sends it to the asker. A question has one answer: a second one is refused unless
// replace is set, and then the asker is told it replaces the earlier one. A question asked in a part that another
// machine builds is answered there.
func (r *Repo) answer(n int, by, text string, replace bool) (Question, error) {
	if q, ok := r.question(n); ok {
		if on := r.questionOn(q); on != "" {
			out, err := r.answerThere(on, n, by, text, replace)
			if err == nil && out.Code != 0 {
				err = errors.New(oneLine(out.Out, 300))
			}
			q, _ = r.question(n)
			return q, err
		}
	}
	f := r.p("questions", fmt.Sprintf("%06d.json", n))
	var q Question
	var was, wasBy string
	err := withLock(f+".lock", func() error {
		if err := readJSON(f, &q); err != nil {
			return fmt.Errorf("no question Q%d", n)
		}
		if q.Answer != "" && !replace {
			return fmt.Errorf("Q%d was already answered by %s: %s\nTo correct it: swairm answer %d --replace \"...\"", n, q.By, q.Answer, n)
		}
		was, wasBy = q.Answer, q.By
		q.Answer, q.By, q.Answered = text, by, time.Now()
		return writeJSON(f, q)
	})
	if err != nil {
		return q, err
	}
	if was == "" {
		r.activity(span{Start: q.At, End: q.Answered, Kind: "question", Ticket: r.ticketOf(q.From), Who: q.From,
			What: fmt.Sprintf("Q%d to %s", n, q.To), Result: "answered by " + by, Note: q.Text})
	}
	if q.To == "human" || r.replyWaiting(n) || r.guestOf() != "" { // a guest's may have been shown on the other machine
		r.withdrawQuestion(n)
	}
	if fileExists(r.ticketFile(q.From)) {
		r.noteBy(q.From, "answered", fmt.Sprintf("Q%d by %s: %s", n, by, text), map[bool]string{true: "owner", false: r.by()}[by == "human"])
	}
	if was != "" {
		r.send(by, q.From, fmt.Sprintf("ANSWER Q%d CORRECTED (this replaces %s's \"%s\"): %s", n, wasBy, trim(was, 80), text))
		r.event("ANSWER Q%d corrected by %s %s", n, by, text)
		return q, nil
	}
	hint := ""
	if q.To == "conductor" && r.answererOn(n) != "" {
		hint = "\n" + confirmHint(n)
	}
	r.send(by, q.From, fmt.Sprintf("ANSWER Q%d: %s%s", n, text, hint))
	r.event("ANSWER Q%d by %s %s", n, by, text)
	return q, nil
}

func cmdInbox(e *Env, r *Repo, who string, args []string) int {
	ms, last := r.unread(who)
	for _, m := range ms {
		e.say("%s", fmtMsg(m))
	}
	r.markSeen(who, last)
	qs := r.openQuestions(who)
	for _, q := range qs {
		if a := r.answererOn(q.N); a != "" && who == "conductor" {
			e.say("%s   (%s answers it: leave it)", fmtQ(q), a)
			continue
		}
		e.say("%s   -> swairm answer %d \"...\"", fmtQ(q), q.N)
	}
	if len(ms) == 0 && len(qs) == 0 {
		e.say("EMPTY inbox for %s", who)
	}
	if who == "conductor" && os.Getenv("SWAIRM_AGENT") == "" {
		r.shiftBanner(e)
	}
	return 0
}

// dateMsg adds a message someone sent about a ticket to its dates. Notes that follow a change already dated (a
// bounce, a stop, a release, changed checks) are not added.
func (r *Repo) dateMsg(id, from, text string) {
	by := r.by()
	switch from {
	case "human":
		by = "owner"
	case "swairm":
		by = "swairm"
	}
	r.noteBy(id, "messaged", "from "+from+": "+text, by)
}

// tell sends swairm's or the owner's word to a ticket's builder and adds it to the ticket's dates.
func (r *Repo) tell(from, id, text string) {
	if _, err := r.send(from, id, text); err == nil && fileExists(r.ticketFile(id)) {
		r.dateMsg(id, from, text)
	}
}
