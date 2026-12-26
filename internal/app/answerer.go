package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// An answerer is one agent for one question to the conductor (decision 0049). The supervisor starts it, with no
// model of its own, as soon as the question is asked: a coordinator shift no longer answers it. It answers, then
// waits (swairm wait settled:<n>, no tokens) until the asker confirms the answer settles it (swairm confirm), and
// answers again on a follow-up (swairm followup). It ends once the question is settled.

const (
	answererMax   = 60 * time.Minute // an answerer is stopped after this long, whatever it is doing
	settleAfter   = 15 * time.Minute // an answer with no follow-up for this long is taken as settled
	answererTries = 2                // answerers that end without answering before a coordinator shift takes it
)

const answererPrompt = `You are a swairm answerer: you answer one question an agent of the swarm asked the conductor, and stay
until the asker is satisfied. Your swairm commands act as the answerer. Never build, edit files or start agents.
1. Look before you answer: the asker's ticket (swairm ticket show <id>: brief, checks, log), the files it names
   (your task names the asker's worktree), swairm ticket search <words> for related work, landed or not.
2. swairm answer <n> "..." with what settles it, so the asker goes on without asking again: the decision, and the
   file or command it needs. When a ticket's scope or check is what is wrong, change the ticket (swairm ticket
   set <id> scope=... or accept.<line>.run=...) and say so in the answer. Never agree to skip, weaken or narrow
   an acceptance line: make it possible (widen the scope, a new ticket). A decision only the owner can make: say
   so, and tell the asker to run swairm ask human "..." --default "what it will do".
3. swairm wait settled:<n>. FOLLOW-UP: answer it the same way and wait again. SETTLED: end.
Your last message is one line: ANSWERED Q<n>: <the answer in a few words>.`

func qKey(n int) string { return "Q" + strconv.Itoa(n) }

func qNum(s string) (int, error) { return strconv.Atoi(strings.TrimPrefix(strings.ToUpper(s), "Q")) }

func (r *Repo) question(n int) (Question, bool) {
	var q Question
	return q, readJSON(r.p("questions", fmt.Sprintf("%06d.json", n)), &q) == nil
}

// answererOn is the running answerer of question n, or "".
func (r *Repo) answererOn(n int) string {
	for _, a := range r.runningAgents() {
		if a.Role == "answerer" && a.About == qKey(n) {
			return a.Name
		}
	}
	return ""
}

// confirmHint is what the asker of a question an answerer is on does next.
func confirmHint(n int) string {
	return fmt.Sprintf("Settles it? swairm confirm %d, then go on. Still open? swairm followup %d \"what\"", n, n)
}

// answererTakes: question q goes to an answerer agent, not to a coordinator shift.
func (s *supervisor) answererTakes(q Question) bool {
	return q.To == "conductor" && s.r.Cfg.Answerers > 0 && s.answerFails[q.N] < answererTries
}

// fillAnswerers starts an answerer for each open question to the conductor that has none and someone still waits
// on, up to answerers at once.
func (s *supervisor) fillAnswerers() bool {
	if quitting.Load() {
		return false // a restart is waiting: the next daemon starts them
	}
	on := map[string]bool{}
	for _, x := range s.agents {
		if x.a.Role == "answerer" {
			on[x.a.About] = true
		}
	}
	launched := false
	for _, q := range s.r.openQuestions("conductor") {
		if !s.answererTakes(q) || on[qKey(q.N)] || !s.r.awaited(q) {
			continue
		}
		if s.count("answerer") >= s.r.Cfg.Answerers {
			break
		}
		_, last := s.r.unread("answerer") // it starts with an empty inbox, not every old message to all
		s.r.markSeen("answerer", last)
		a := s.launch("answerer", "", s.r.Main, answererPrompt, s.r.answerBrief(q), "answerer")
		if a == nil {
			continue
		}
		a.About = qKey(q.N)
		s.save(a)
		s.r.event("ANSWERER %s answers Q%d from %s", a.Name, q.N, q.From)
		launched = true
	}
	return launched
}

// awaited: someone may still wait on question q. A ticket's question while the ticket is being built (an old one,
// from a ticket that has landed, gets no agent); anyone else's for answererMax after it was asked.
func (r *Repo) awaited(q Question) bool {
	if t, err := r.load(q.From); err == nil {
		return t.State == Building
	}
	return time.Since(q.At) < answererMax
}

// answerBrief is an answerer's task: the question, who asked and where its work is.
func (r *Repo) answerBrief(q Question) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Q%d from %s: %s\n", q.N, q.From, q.Text)
	if q.Default != "" {
		fmt.Fprintf(&b, "What it does if nobody answers: %s\n", q.Default)
	}
	if t, err := r.load(q.From); err == nil {
		fmt.Fprintf(&b, "Its ticket: %s %q (%s), worktree %s\n", t.ID, t.Title, t.State, r.WorktreePath(t.ID))
	}
	fmt.Fprintf(&b, "Answer it now: swairm answer %d \"...\", then swairm wait settled:%d.", q.N, q.N)
	return b.String()
}

// answered is the supervisor's note of an ended answerer. One that ended with its question still open counts as a
// failed try, unless it never got to look (retry: no network, or it died at once); after answererTries a
// coordinator shift takes the question.
func (s *supervisor) answered(a *Agent, retry bool) {
	n, err := qNum(a.About)
	if err != nil {
		return
	}
	q, ok := s.r.question(n)
	if !ok || q.Answer != "" || retry {
		return
	}
	s.answerFails[n]++
	if s.answerFails[n] >= answererTries {
		s.handedOver[n] = time.Now()
		s.r.event("ANSWERER Q%d: %d answerers gave no answer; a coordinator shift takes it", n, s.answerFails[n])
	}
}

// settled is wait settled:<n>, the answerer's: the asker confirmed, followed up, or is no longer there to.
func (r *Repo) settled(e *Env, v string) (int, bool) {
	n, _ := qNum(v)
	q, ok := r.question(n)
	switch {
	case !ok:
		e.say("ERROR no question Q%d", n)
		return 1, true
	case q.Answer == "" && q.Followups > 0:
		e.say("FOLLOW-UP Q%d from %s: %s\n-> swairm answer %d \"...\", then swairm wait settled:%d", n, q.From, q.Text, n, n)
		return 0, true
	case q.Answer == "":
		e.say("OPEN Q%d has no answer yet: swairm answer %d \"...\"", n, n)
		return 0, true
	case !q.Confirmed.IsZero():
		e.say("SETTLED Q%d: %s confirmed the answer. End now.", n, q.From)
		return 0, true
	case !r.askerBuilding(q):
		e.say("SETTLED Q%d: %s is no longer working on it. End now.", n, q.From)
		return 0, true
	case time.Since(q.Answered) > settleAfter:
		e.say("SETTLED Q%d: no follow-up in %s. End now.", n, ago(settleAfter))
		return 0, true
	}
	return 0, false
}

// askerBuilding: the question came from a ticket that is still being built, so a confirmation can still come.
func (r *Repo) askerBuilding(q Question) bool {
	t, err := r.load(q.From)
	return err == nil && t.State == Building
}

// cmdConfirm: the asker says the answer settles its question; its answerer ends.
func cmdConfirm(e *Env, r *Repo, who string, args []string) int {
	if len(args) != 1 {
		return e.usage("confirm <n>")
	}
	n, err := qNum(args[0])
	if err != nil {
		return e.usage("confirm <n>")
	}
	err = r.changeQuestion(n, func(q *Question) error {
		if q.Answer == "" {
			return fmt.Errorf("Q%d has no answer yet: swairm wait answer:%d", n, n)
		}
		q.Confirmed = time.Now()
		return nil
	})
	if err != nil {
		return e.fail(err)
	}
	r.event("CONFIRMED Q%d by %s", n, who)
	e.say("CONFIRMED Q%d: go on", n)
	return 0
}

// cmdFollowup: the answer leaves something open. The question opens again with the follow-up added to it, and its
// answerer (or a new one) answers again.
func cmdFollowup(e *Env, r *Repo, who string, args []string) int {
	const use = `followup <n> "what is still open"`
	if len(args) < 2 {
		return e.usage(use)
	}
	n, err := qNum(args[0])
	if err != nil {
		return e.usage(use)
	}
	text := strings.Join(args[1:], " ")
	var q Question
	err = r.changeQuestion(n, func(x *Question) error {
		if x.Answer == "" {
			return fmt.Errorf("Q%d has no answer yet: swairm wait answer:%d", n, n)
		}
		x.Text += fmt.Sprintf("\n\nAnswer by %s: %s\nFollow-up from %s: %s", x.By, x.Answer, who, text)
		x.Answer, x.By, x.Answered, x.Confirmed = "", "", time.Time{}, time.Time{}
		x.Followups++
		q = *x
		return nil
	})
	if err != nil {
		return e.fail(err)
	}
	r.event("FOLLOW-UP Q%d by %s %s", n, who, text)
	if fileExists(r.ticketFile(q.From)) {
		r.note(q.From, "asked", fmt.Sprintf("Q%d follow-up to %s: %s", n, q.To, text))
	}
	if _, part := r.partGuest(); part && q.To == "human" {
		r.notifyQuestion(q) // the owner's copy, on the machine that keeps the project, is open again
	}
	e.say("ASKED Q%d again. Wait for it: swairm wait answer:%d", n, n)
	return 0
}

// changeQuestion rewrites question n under its lock.
func (r *Repo) changeQuestion(n int, fn func(q *Question) error) error {
	f := r.p("questions", fmt.Sprintf("%06d.json", n))
	return withLock(f+".lock", func() error {
		var q Question
		if err := readJSON(f, &q); err != nil {
			return fmt.Errorf("no question Q%d", n)
		}
		if err := fn(&q); err != nil {
			return err
		}
		return writeJSON(f, q)
	})
}
