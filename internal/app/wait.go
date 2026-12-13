package app

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// cmdWait blocks inside the binary (no tokens) until one condition holds or the deadline passes.
// With no condition it waits for anything addressed to the caller: a message or a question.
func cmdWait(e *Env, r *Repo, who string, args []string) int {
	forMin := waitMin()
	var conds []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--for" && i+1 < len(args) {
			fmt.Sscan(args[i+1], &forMin)
			i++
			continue
		}
		conds = append(conds, args[i])
	}
	if len(conds) == 0 && who == "main" {
		return e.usage("wait [--for MIN] <landed:ID|ticket:ID|answer[:N]|settled:N|msg|question:ROLE|job:NAME|ready|free:PATH>...")
	}
	if len(conds) == 0 {
		conds = []string{"msg", "question:" + who}
	}
	for _, c := range conds {
		k, _, _ := strings.Cut(c, ":")
		switch k {
		case "landed", "ticket", "answer", "settled", "msg", "question", "job", "ready", "free":
		default:
			return e.usage("wait [--for MIN] <landed:ID|ticket:ID|answer[:N]|settled:N|msg|question:ROLE|job:NAME|ready|free:PATH>...")
		}
	}
	for i, c := range conds {
		k, v, _ := strings.Cut(c, ":")
		if (k == "landed" || k == "ticket") && !r.ticketExists(v) {
			e.say("ERROR no ticket %s", v)
			return 1
		}
		if k == "answer" {
			n, err := r.asked(who, v)
			if err != nil {
				e.say("ERROR %v", err)
				return 1
			}
			conds[i] = "answer:" + strconv.Itoa(n)
		}
	}
	// Recorded while it waits, so status, the board and the daemon (deadlocks, what starts first) can see who waits
	// on what. The owner's sessions are all "main": each keeps its own record.
	timedOut, met := false, false
	isTicket := idRe.MatchString(who) && r.ticketExists(who)
	{
		key := who
		if who == "main" {
			key = fmt.Sprintf("main-%d", os.Getpid())
		}
		os.MkdirAll(r.p("waits"), 0o755)
		wf := r.p("waits", key+".json")
		rec := waitRec{Who: who, Conds: conds, Since: time.Now(), Pid: os.Getpid()}
		// The same wait asked again after its deadline is one wait: it keeps the time it first began, so status and
		// the watcher see 40 minutes, not a new wait every 9.
		var old waitRec
		if readJSON(wf, &old) == nil && old.bridges() && slices.Equal(old.Conds, conds) {
			rec.Since = old.Since
		} else if who != "main" {
			r.announceOn(who, "waiting", "for "+strings.Join(conds, " "), "")
			for _, c := range conds {
				if p, ok := strings.CutPrefix(c, "free:"); ok {
					r.event("WAITED %s %s", who, p) // the shared-files health check counts these
				}
			}
		}
		writeJSON(wf, rec)
		callStart := time.Now()
		defer func() {
			r.activity(span{Start: callStart, Kind: "wait", Ticket: r.ticketOf(who), Who: who, What: strings.Join(conds, " "),
				Result: map[bool]string{true: "timeout", false: "ended"}[timedOut]})
			if timedOut {
				rec.Until = time.Now()
				writeJSON(wf, rec)
			} else {
				os.Remove(wf)
			}
			// A builder's wait that ended unmet (its deadline, or a message woke it) is kept apart from the live
			// record: should the builder end soon after, its ticket waits for the same thing (awaitsAtEnd).
			if lf := r.p("waits", who+".last"); isTicket && !met {
				rec.Until = time.Now()
				writeJSON(lf, rec)
			} else if isTicket {
				os.Remove(lf)
			}
		}()
		if who != "main" {
			defer r.conductorSeen(who) // the ten minutes it has to act start when the wait returns
		}
	}
	// ticket:ID fires on any change of state from now.
	initial := map[string]string{}
	for _, c := range conds {
		if id, ok := strings.CutPrefix(c, "ticket:"); ok {
			if t, err := r.load(id); err == nil {
				initial[id] = t.State
			}
		}
	}
	deadline := time.Now().Add(time.Duration(forMin * float64(time.Minute)))
	standby := who == "conductor" && os.Getenv("SWAIRM_AGENT") == "" && conductIsOn(r)
	for _, c := range conds {
		if c != "msg" && c != "question:conductor" {
			standby = false
		}
	}
	// A wait also ends on a message to the waiter, whatever it waits for: the owner's line from the board, a STOP
	// or a deadlock notice must not sit unread for the length of a wait (55 minutes under the daemon).
	wakeOnMsg := who != "main" && !slices.Contains(conds, "msg")
	for {
		for _, c := range conds {
			if code, ok := r.check(e, who, c, initial); ok {
				met = true
				return code
			}
		}
		if wakeOnMsg {
			if code, ok := r.check(e, who, "msg", initial); ok {
				e.say("then, unless a message changes the plan: swairm wait %s", strings.Join(args, " "))
				return code
			}
		}
		// A conductor session does not stand by while the daemon runs the swarm: each wake re-reads its whole
		// context (two sessions passed 340k tokens a wake this way), and fresh coordinator shifts cover.
		if standby {
			e.say("NO WAIT conduct is on: nothing for you now. End your turn and do not wait again: coordinator shifts answer builders once you have been quiet 10 minutes, and the owner is notified of questions for them. To watch one thing: swairm wait landed:<id> or job:<name>")
			return 0
		}
		if time.Now().After(deadline) {
			timedOut = true
			e.say("RUNNING nothing yet after %s%s: run the same wait again", ago(time.Duration(forMin*float64(time.Minute))), r.jobsNote(conds))
			return 0
		}
		if isTicket {
			r.touch(who)
		}
		time.Sleep(time.Second)
	}
}

// asked is the question a wait answer[:<n>] is for. A wait on a question that does not exist never ends: a fresh
// builder that knew only "the builder before me asked" ran `swairm wait answer` and sat 30 minutes. With no number
// it is the latest question who asked (a ticket's, whichever of its builders asked it); no such question is an
// error that names the ones who has.
func (r *Repo) asked(who, v string) (int, error) {
	var own []string
	latest := 0
	n, err := qNum(v)
	for _, q := range r.questions() {
		if v != "" && err == nil && q.N == n {
			return n, nil
		}
		if q.From == who {
			own = append(own, qKey(q.N))
			latest = max(latest, q.N)
		}
	}
	name := "Q" + strings.TrimPrefix(strings.ToUpper(v), "Q")
	switch {
	case v == "" && latest > 0:
		return latest, nil
	case v == "":
		return 0, fmt.Errorf("%s has asked no question: swairm ask conductor \"...\"", who)
	case len(own) == 0:
		return 0, fmt.Errorf("no question %s", name)
	}
	return 0, fmt.Errorf("no question %s. %s asked %s: swairm wait answer:%d", name, who, strings.Join(own[max(0, len(own)-3):], ", "), latest)
}

func (r *Repo) ticketExists(id string) bool {
	_, err := r.load(id)
	return err == nil
}

// check tests one wait condition and prints its line when it holds.
func (r *Repo) check(e *Env, who, c string, initial map[string]string) (int, bool) {
	k, v, _ := strings.Cut(c, ":")
	switch k {
	case "landed":
		if t, err := r.load(v); err == nil && (t.State == Landed || t.State == Cancelled) {
			e.say("%s %s %s", strings.ToUpper(t.State), v, short(t.Commit))
			for _, l := range r.handOff(v, who, byID(r.all())) {
				e.say("%s", l)
			}
			return 0, true
		}
	case "ticket":
		if t, err := r.load(v); err == nil && t.State != initial[v] {
			e.say("CHANGED %s %s -> %s", v, initial[v], t.State)
			return 0, true
		}
	case "answer":
		n, _ := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(v), "Q"))
		for _, q := range r.questions() {
			if q.N == n && q.Answer != "" {
				e.say("ANSWER Q%d by %s: %s", n, q.By, q.Answer)
				if q.To == "conductor" && r.answererOn(n) != "" {
					e.say("%s", confirmHint(n))
				}
				// The answer was also sent as a message; it is read now. Any other unread message is shown
				// with it, never marked read unseen.
				ms, last := r.unread(who)
				for _, m := range ms {
					if !strings.HasPrefix(m.Text, fmt.Sprintf("ANSWER Q%d:", n)) && !strings.HasPrefix(m.Text, fmt.Sprintf("ANSWER Q%d ", n)) {
						e.say("%s", fmtMsg(m))
					}
				}
				r.markSeen(who, last)
				return 0, true
			}
		}
	case "settled":
		return r.settled(e, v)
	case "msg":
		if ms, last := r.unread(who); len(ms) > 0 {
			for _, m := range ms {
				e.say("%s", fmtMsg(m))
			}
			r.markSeen(who, last)
			return 0, true
		}
	case "question":
		if v == "" {
			v = who
		}
		if qs := r.openQuestions(v); len(qs) > 0 {
			for _, q := range qs {
				e.say("QUESTION %s   -> swairm answer %d \"...\"", fmtQ(q), q.N)
			}
			return 0, true
		}
	case "job":
		if j, err := r.job(v); err == nil && !j.running() {
			if j.Ended.IsZero() {
				r.waitJob(v, 0, "") // records DIED
			}
			return r.sayJob(e, v), true
		} else if err != nil {
			e.say("ERROR no job %s", v)
			return 1, true
		}
	case "ready":
		ts := r.all()
		idx := byID(ts)
		h := r.holdersOf(ts)
		locks := r.locks(h.live)
		for _, t := range ts {
			if shown(t, idx) == "ready" && r.filesBusy(t, h, locks) == "" && r.awaitsOn(t) == "" {
				e.say("READY %s %s", t.ID, t.Title)
				return 0, true
			}
		}
	case "free":
		if r.owner(v, who) == "" {
			if r.takeFile(who, v) {
				e.say("FREE %s: it is yours now, save your change", v)
			} else {
				e.say("FREE %s", v)
			}
			return 0, true
		}
	}
	return 0, false
}

type waitRec struct {
	Who   string    `json:"who"`
	Conds []string  `json:"conds"`
	Since time.Time `json:"since"`
	Pid   int       `json:"pid"`
	Until time.Time `json:"until,omitzero"` // when it ended at its deadline with nothing yet
}

// waitBridge: how long after a wait's deadline the same wait, asked again, still counts as one.
const waitBridge = 5 * time.Minute

// over: nobody waits on this record any more (its process went, or it ended at its deadline).
func (w waitRec) over() bool { return !w.Until.IsZero() || !alive(w.Pid) }

// bridges: the wait ended at its deadline a moment ago, so its record is kept for the agent to ask again.
func (w waitRec) bridges() bool { return !w.Until.IsZero() && time.Since(w.Until) < waitBridge }

// waiting lists the live waits: who waits, on which ticket (for free: the file's owner, for landed: the ticket).
type waitEdge struct {
	Who, On, Cond string
	Since         time.Time
}

func (r *Repo) waiting() []waitEdge {
	var out []waitEdge
	for _, f := range listJSON(r.p("waits")) {
		var w waitRec
		if readJSON(f, &w) != nil {
			continue
		}
		if w.over() {
			if !w.bridges() {
				os.Remove(f)
			}
			continue
		}
		for _, c := range w.Conds {
			k, v, _ := strings.Cut(c, ":")
			on := ""
			switch k {
			case "free":
				on = r.owner(v, w.Who)
			case "landed", "ticket":
				on = v
			}
			out = append(out, waitEdge{Who: w.Who, On: on, Cond: c, Since: w.Since})
		}
	}
	for _, t := range r.all() { // a ticket held for what its last builder waited on waits too: shown, and in rings
		if r.awaitsOn(t) != "" {
			for _, c := range t.Awaits.Conds {
				out = append(out, waitEdge{Who: t.ID, On: r.waitTarget(t.ID, c), Cond: c, Since: t.Awaits.Since})
			}
		}
	}
	return out
}

// awaitWindow: a builder that ends this soon after a wait that had not ended was most likely stopped by it.
const awaitWindow = 10 * time.Minute

// awaitsAtEnd is what a ticket's builder that started at started and ended at ended was still waiting on: a wait
// cut off when it ended, or one that ended unmet in the last awaitWindow. Only waits a new builder cannot get past
// any sooner count (landed:, free:, answer:, job:), and only those that still do not hold. Seen once: the record
// of the unmet wait is removed.
func (r *Repo) awaitsAtEnd(id string, started, ended time.Time) []string {
	var w waitRec
	lf := r.p("waits", id+".last")
	cut := readJSON(r.p("waits", id+".json"), &w) == nil && w.Until.IsZero() && !alive(w.Pid)
	if !cut && (readJSON(lf, &w) != nil || w.Until.Before(started) || ended.Sub(w.Until) > awaitWindow) {
		w.Conds = nil
	}
	os.Remove(lf)
	var out []string
	for _, c := range w.Conds {
		if k, _, _ := strings.Cut(c, ":"); (k == "landed" || k == "free" || k == "answer" || k == "job") && !r.holdsNow(id, c) {
			out = append(out, c)
		}
	}
	return out
}

// awaitsOn is what an open ticket waits for before it starts again, as its last builder did (Ticket.Awaits): ""
// once any of it holds.
func (r *Repo) awaitsOn(t *Ticket) string {
	if t.Awaits == nil || t.State != Open {
		return ""
	}
	for _, c := range t.Awaits.Conds {
		if r.holdsNow(t.ID, c) {
			return ""
		}
	}
	return strings.Join(t.Awaits.Conds, " ")
}

// holdsNow tests a wait condition for who without acting on it, as check would. A ticket, question or job that is
// not there holds: nothing waits for what cannot come.
func (r *Repo) holdsNow(who, c string) bool {
	k, v, _ := strings.Cut(c, ":")
	switch k {
	case "landed":
		t, err := r.load(v)
		return err != nil || t.State == Landed || t.State == Cancelled
	case "free":
		return r.owner(v, who) == ""
	case "answer":
		n, _ := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(v), "Q"))
		for _, q := range r.questions() {
			if q.N == n {
				return q.Answer != ""
			}
		}
	case "job":
		j, err := r.job(v)
		return err != nil || !j.running()
	}
	return true
}

// deadlocks finds tickets that wait on each other in a ring: none of them can move until one gives way.
func deadlocks(ws []waitEdge) [][]waitEdge {
	next := map[string]waitEdge{}
	for _, w := range ws {
		if w.On != "" && w.On != w.Who {
			if _, seen := next[w.Who]; !seen {
				next[w.Who] = w
			}
		}
	}
	var out [][]waitEdge
	done := map[string]bool{}
	for start := range next {
		var ring []waitEdge
		pos := map[string]int{}
		for at := start; ; {
			if done[at] {
				break
			}
			if i, ok := pos[at]; ok {
				out = append(out, ring[i:])
				break
			}
			w, ok := next[at]
			if !ok {
				break
			}
			pos[at] = len(ring)
			ring = append(ring, w)
			at = w.On
		}
		for at := range pos {
			done[at] = true
		}
	}
	return out
}

// countingWaits is the waits that count for what starts first and who is told to hurry: live ones, and ones that
// just ended at their deadline while they bridge to the same wait asked again.
func (r *Repo) countingWaits() []waitRec {
	var out []waitRec
	for _, f := range listJSON(r.p("waits")) {
		var w waitRec
		if readJSON(f, &w) != nil || w.over() && !w.bridges() {
			continue
		}
		out = append(out, w)
	}
	return out
}

// waitTarget is the ticket one wait condition waits on: landed:<id> and ticket:<id> name it, free:<path> waits on
// the ticket that holds the file, job:<name> on the ticket that started the job. "" for anything else, and for a
// wait on the waiter's own ticket.
func (r *Repo) waitTarget(who, c string) string {
	k, v, _ := strings.Cut(c, ":")
	switch k {
	case "free":
		v = r.owner(v, who)
	case "job":
		v = ""
		if j, err := r.job(strings.TrimPrefix(c, "job:")); err == nil {
			v = j.Owner
		}
	case "landed", "ticket":
	default:
		v = ""
	}
	if v == who {
		return ""
	}
	return v
}

// awaitedSet is the tickets someone waits on, from an agent or the owner's own session (wait landed:<id>,
// ticket:<id>, free:<path> for the ticket that holds the file, job:<name> for the ticket that started it), and the
// unlanded deps they wait for, and what a ticket held for its last builder's wait waits on (awaitsOn): they start after a red base's fix, before the owner's focus, and
// their checks go first for a heavy slot. A wait that just ended at its deadline still counts while it bridges
// to the same wait asked again, so the ticket keeps its place between two waits.
func (r *Repo) awaitedSet(ts []*Ticket) map[string]bool {
	on := map[string]bool{}
	for _, w := range r.countingWaits() {
		for _, c := range w.Conds {
			if v := r.waitTarget(w.Who, c); v != "" {
				on[v] = true
			}
		}
	}
	for _, t := range ts {
		if r.awaitsOn(t) != "" {
			for _, c := range t.Awaits.Conds {
				if v := r.waitTarget(t.ID, c); v != "" {
					on[v] = true
				}
			}
		}
	}
	if len(on) == 0 {
		return nil
	}
	return closure(ts, func(t *Ticket) bool { return on[t.ID] })
}

// lentTo is what builders lend their lanes to while they wait on another ticket that has not landed (wait
// landed:<id>, ticket:<id>, free:<path>): those tickets and the unlanded deps they wait for, and how many builders
// lend. A waiting builder does no work, so when every lane is busy the ticket it waits on starts beside them in its
// place (decision 0048), rather than waiting for a lane its own waiter holds.
func (r *Repo) lentTo(ts []*Ticket) (map[string]bool, int) {
	idx := byID(ts)
	on, lenders := map[string]bool{}, map[string]bool{}
	for _, w := range r.countingWaits() {
		if t := idx[w.Who]; t == nil || t.State != Building {
			continue
		}
		for _, c := range w.Conds {
			if k, _, _ := strings.Cut(c, ":"); k != "landed" && k != "ticket" && k != "free" {
				continue
			}
			if v := r.waitTarget(w.Who, c); idx[v] != nil && idx[v].State != Landed && idx[v].State != Cancelled {
				on[v], lenders[w.Who] = true, true
			}
		}
	}
	if len(on) == 0 {
		return nil, 0
	}
	return closure(ts, func(t *Ticket) bool { return on[t.ID] }), len(lenders)
}

func ringText(ring []waitEdge) string {
	var parts []string
	for _, w := range ring {
		parts = append(parts, fmt.Sprintf("%s waits on %s (%s)", w.Who, w.On, w.Cond))
	}
	return strings.Join(parts, ", ")
}

// jobsNote says how long each awaited job has run and waited for a slot, so a builder can see one that runs far
// longer than its ticket needs (a full serial suite once held a heavy slot 29 minutes beside the gate).
func (r *Repo) jobsNote(conds []string) string {
	var out []string
	for _, c := range conds {
		name, ok := strings.CutPrefix(c, "job:")
		if !ok {
			continue
		}
		j, err := r.job(name)
		if err != nil {
			continue
		}
		n := fmt.Sprintf("job:%s has run %s", name, ago(time.Since(j.Started)))
		if j.Queued != "" {
			n += ", still waiting for a heavy slot (swairm jobs: who holds them)"
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return ""
	}
	return " (" + strings.Join(out, "; ") + ")"
}
