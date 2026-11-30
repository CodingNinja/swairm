package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	Repo     string    `json:"repo,omitempty"` // its repository, on the board's All projects only
}

func (r *Repo) send(from, to, text string) (Msg, error) {
	n, err := r.next("msg")
	if err != nil {
		return Msg{}, err
	}
	m := Msg{N: n, At: time.Now(), From: from, To: strings.ToLower(to), Text: text}
	return m, writeJSON(r.p("msgs", fmt.Sprintf("%08d.json", n)), m)
}

func (r *Repo) msgsAfter(n int) []Msg {
	var out []Msg
	for _, f := range listJSON(r.p("msgs")) {
		k, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json"))
		if k <= n {
			continue
		}
		var m Msg
		if readJSON(f, &m) == nil {
			out = append(out, m)
		}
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

func fmtMsg(m Msg) string {
	return fmt.Sprintf("MSG %s>%s %s: %s", m.From, m.To, m.At.Format("15:04"), m.Text)
}

// banner prints up to five unread messages and open questions for who at the top of a command's output.
func (r *Repo) banner(e *Env, who string) {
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

// openQuestions are unanswered questions addressed to who. The conductor also sees the human's.
func (r *Repo) openQuestions(who string) []Question {
	var out []Question
	for _, q := range r.questions() {
		if q.Answer == "" && (q.To == who || who == "conductor" && q.To == "human") {
			out = append(out, q)
		}
	}
	return out
}

func fmtQ(q Question) string {
	s := fmt.Sprintf("Q%d %s>%s: %s", q.N, q.From, q.To, q.Text)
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
		r.notify("Swarm message from "+who, m.Text)
	}
	if fileExists(r.ticketFile(m.To)) {
		r.dateMsg(m.To, who, m.Text)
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
	if fileExists(r.ticketFile(who)) {
		r.note(who, "asked", fmt.Sprintf("Q%d to %s: %s", n, to, q.Text))
	}
	if to == "human" {
		r.notify("Swarm question from "+who, q.Text)
	}
	if def != "" {
		e.say("ASKED Q%d to %s%s. Go on with the default; an answer arrives as a message.", n, to, note)
	} else {
		e.say("ASKED Q%d to %s%s. Wait for it: swairm wait answer:%d", n, to, note, n)
	}
	return 0
}

func cmdAnswer(e *Env, r *Repo, who string, args []string) int {
	const use = `answer <n> [--replace] "text"`
	replace := false
	var rest []string
	for _, a := range args {
		if a == "--replace" {
			replace = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) < 2 {
		return e.usage(use)
	}
	n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(rest[0]), "Q"))
	if err != nil {
		return e.usage(use)
	}
	q, err := r.answer(n, who, strings.Join(rest[1:], " "), replace)
	if err != nil {
		return e.fail(err)
	}
	e.say("ANSWERED Q%d (sent to %s)", q.N, q.From)
	return 0
}

// answer records the answer and sends it to the asker. A question has one answer: a second one is refused unless
// replace is set, and then the asker is told it replaces the earlier one.
func (r *Repo) answer(n int, by, text string, replace bool) (Question, error) {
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
	if fileExists(r.ticketFile(q.From)) {
		r.noteBy(q.From, "answered", fmt.Sprintf("Q%d by %s: %s", n, by, text), map[bool]string{true: "owner", false: r.by()}[by == "human"])
	}
	if was != "" {
		r.send(by, q.From, fmt.Sprintf("ANSWER Q%d CORRECTED (this replaces %s's \"%s\"): %s", n, wasBy, trim(was, 80), text))
		r.event("ANSWER Q%d corrected by %s %s", n, by, text)
		return q, nil
	}
	r.send(by, q.From, fmt.Sprintf("ANSWER Q%d: %s", n, text))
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

// notify tells the human, without blocking: the configured command, else terminal-notifier on macOS.
func (r *Repo) notify(title, message string) {
	if os.Getenv("SWAIRM_NO_NOTIFY") != "" {
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/?repo=%s", boardPort(), r.Name())
	var c *exec.Cmd
	if r.Cfg.Notify != "" {
		c = exec.Command("sh", "-c", r.Cfg.Notify)
	} else if p, err := exec.LookPath("terminal-notifier"); err == nil {
		c = exec.Command(p, "-title", title, "-message", message, "-open", url, "-group", "swairm-"+r.Name(), "-sound", "default")
	} else {
		return
	}
	c.Env = append(os.Environ(), "TITLE="+title, "MESSAGE="+message, "URL="+url)
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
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
