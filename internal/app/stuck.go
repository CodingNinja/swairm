package app

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The watcher: building tickets that look stuck although their agent is alive. A builder blocked in swairm run,
// done or wait is heard from every second, so stale_minutes never sees it. Two tickets once ran the same large
// build at once; one run was already known to be useless, the machine swapped, every agent looked blocked for most
// of an hour, and nothing in swairm noticed.
//
// The supervisor's loop checks three plain rules every 30 seconds (a few small files read: no model, no tokens).
// For a ticket that trips one it starts a short investigator agent, which may only stop a job or message the
// builder and ends with "fixed: ..." or "not fixed: ...". The owner is notified of what was not fixed. What was
// looked at is left alone for stuck.again minutes.

// StuckCfg is "stuck" in swairm.json: the rules' limits in minutes (-1 turns a rule off).
type StuckCfg struct {
	Job     int    `json:"job"`     // a job of a building ticket has run this long (default 30); time waiting for a heavy slot does not count
	Save    int    `json:"save"`    // a building ticket with no job or wait running has saved nothing this long (default 60)
	Wait    int    `json:"wait"`    // a building ticket has waited this long (default 30); waits for a landing or a job do not count
	Again   int    `json:"again"`   // what was looked at is not looked at again this long (default 120)
	Servers string `json:"servers"` // pattern for the names of jobs meant to run for hours: never counted

	Investigators       int `json:"investigators"`        // investigator agents at once in the repository (default 3)
	InvestigatorMinutes int `json:"investigator_minutes"` // one is stopped after this long (default 15)
}

func (c *StuckCfg) defaults() {
	for _, f := range []struct {
		v   *int
		def int
	}{{&c.Job, 30}, {&c.Save, 60}, {&c.Wait, 30}} {
		if *f.v == 0 {
			*f.v = f.def
		}
	}
	for _, f := range []struct {
		v   *int
		def int
	}{{&c.Again, 120}, {&c.Investigators, 3}, {&c.InvestigatorMinutes, 15}} {
		if *f.v <= 0 {
			*f.v = f.def
		}
	}
}

// server reports whether a job's name marks it as meant to run for hours. An unusable pattern matches nothing.
func (c StuckCfg) server(name string) bool {
	if c.Servers == "" {
		return false
	}
	re, err := regexp.Compile(c.Servers)
	return err == nil && re.MatchString(name)
}

// suspect is one thing that looks stuck.
type suspect struct {
	Key    string // job:<name>, save:<ticket> or wait:<ticket>:<conditions>: what is muted once looked at
	Ticket string
	Why    string
	More   string     // for the investigator only: where to look (the job's pid and log)
	Heavy  bool       // a job holding a heavy slot: looked at first
	Ask    bool       // a wait for an answer: only the one asked can end it, so the owner is told and no agent looks
	Asked  []Question // the open questions an Ask waits on, which the owner can answer from the alert
}

// suspects lists what looks stuck at now, heavy jobs first. It reads state only.
func (r *Repo) suspects(now time.Time) []suspect {
	c := r.Cfg.Stuck
	over := func(d time.Duration, min int) bool { return min >= 0 && d >= time.Duration(min)*time.Minute }
	building := map[string]*Ticket{}
	for _, t := range r.all() {
		if t.State == Building {
			building[t.ID] = t
		}
	}
	if len(building) == 0 {
		return nil
	}
	var out []suspect
	busy := map[string]bool{} // tickets with a job or a wait: each of those has its own rule
	var procs *procTable
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) != nil || !j.running() || building[j.Owner] == nil || c.server(j.Name) || j.Type == jobDaemon {
			continue
		}
		busy[j.Owner] = true
		since := j.Ran
		if since.IsZero() { // waiting for a heavy slot, or started by a swairm from before jobs recorded this
			if j.Queued != "" {
				continue
			}
			since = j.Started
		}
		d := now.Sub(since)
		if !over(d, c.Job) {
			continue
		}
		why := "job " + j.Name
		if j.Heavy {
			why += " (heavy slot)"
		}
		why += " running " + ago(d)
		if procs == nil {
			if procs = machineProcs(time.Time{}); procs == nil {
				procs = parseProcs("")
			}
		}
		if cpu, mb, _, ok := procs.usage(j.Pid); ok {
			why += fmt.Sprintf(", cpu %d%%, %d MB", cpu, mb)
		}
		if st, err := os.Stat(j.Log); err == nil {
			why += ", log last written " + ago(now.Sub(st.ModTime())) + " ago"
		}
		pids := strconv.Itoa(j.Pid)
		for _, d := range procs.detached(j.Pid) {
			pids += "," + strconv.Itoa(d)
		}
		out = append(out, suspect{Key: "job:" + j.Name, Ticket: j.Owner, Why: why, Heavy: j.Heavy,
			More: fmt.Sprintf(" (pids %s, log %s)", pids, j.Log)})
	}
	waits := map[string][]waitEdge{}
	for _, w := range r.waiting() {
		if building[w.Who] != nil {
			waits[w.Who] = append(waits[w.Who], w)
		}
	}
	for who, ws := range waits {
		busy[who] = true
		var conds []string
		planned, ask := false, false
		for _, w := range ws {
			k, _, _ := strings.Cut(w.Cond, ":")
			planned = planned || k == "landed" || k == "job" // a dep's landing is the plan; a job is judged as a job
			ask = ask || k == "answer"
			conds = append(conds, w.Cond)
		}
		d := now.Sub(ws[0].Since)
		if planned || !over(d, c.Wait) {
			continue
		}
		s := suspect{Key: "wait:" + who + ":" + strings.Join(conds, ","), Ticket: who, Ask: ask,
			Why: fmt.Sprintf("waiting on %s for %s", strings.Join(conds, " "), ago(d))}
		if ask {
			s.Asked = r.waitedOn(conds)
			s.Why += askedWhat(s.Asked)
		}
		out = append(out, s)
	}
	for id, t := range building {
		last := t.Updated
		if last.IsZero() {
			last = t.Started
		}
		if d := now.Sub(last); !busy[id] && over(d, c.Save) {
			out = append(out, suspect{Key: "save:" + id, Ticket: id, Why: "building, nothing saved for " + ago(d) + ", no job or wait running"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Heavy != out[j].Heavy {
			return out[i].Heavy
		}
		if out[i].Ticket != out[j].Ticket {
			return out[i].Ticket < out[j].Ticket
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// waitedOn are the open questions a wait's conditions are for (answer:<n>).
func (r *Repo) waitedOn(conds []string) []Question {
	var out []Question
	qs := r.questions()
	for _, c := range conds {
		v, ok := strings.CutPrefix(c, "answer:")
		if !ok {
			continue
		}
		for _, q := range qs {
			if fmt.Sprint(q.N) == strings.TrimPrefix(strings.ToUpper(v), "Q") && q.Answer == "" {
				out = append(out, q)
			}
		}
	}
	return out
}

// askedWhat names the open questions a wait is for: " (Q12 to human: ...)".
func askedWhat(qs []Question) string {
	var out []string
	for _, q := range qs {
		out = append(out, fmt.Sprintf("Q%d to %s: %s", q.N, q.To, oneLine(q.Text, 120)))
	}
	if len(out) == 0 {
		return ""
	}
	return " (" + strings.Join(out, "; ") + ")"
}

// looked records that a suspect was dealt with: when, by which investigator ("" when the owner was told
// directly) and how it ended ("" while the investigator still looks).
type looked struct {
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"`
	Result string    `json:"result,omitempty"`
}

func (r *Repo) lookedAt() map[string]looked {
	m := map[string]looked{}
	readJSON(r.p("stuck.json"), &m)
	return m
}

// setLooked changes the record; only the supervisor writes it. Entries past stuck.again are dropped.
func (r *Repo) setLooked(now time.Time, fn func(m map[string]looked)) {
	m := r.lookedAt()
	fn(m)
	for k, l := range m {
		if now.Sub(l.At) >= r.stuckAgain() {
			delete(m, k)
		}
	}
	writeJSON(r.p("stuck.json"), m)
}

func (r *Repo) stuckAgain() time.Duration { return time.Duration(r.Cfg.Stuck.Again) * time.Minute }

// investigatorMax is one investigator's deadline (stuck.investigator_minutes): past it it is stopped and the owner
// is told, so a hung investigator never holds a place. At most stuck.investigators run at once in one repository.
func (r *Repo) investigatorMax() time.Duration {
	return time.Duration(r.Cfg.Stuck.InvestigatorMinutes) * time.Minute
}

const investigatorPrompt = `You are a swairm investigator: one short look at one ticket that the supervisor's watcher found possibly stuck.
Nobody reads your replies as you work; the supervisor acts on your last line. Where a CLAUDE.md asks you to notify,
ask or report to a person, do not. Spend few tokens: short commands, never whole files, no docs, no board.

Find out why the ticket is stuck, and unstick it only if that is safe. Look with: swairm jobs, swairm status,
swairm ticket show <id> | tail -30 (its results and log), ps -o pid,pcpu,rss,etime,command -p <pids>, tail -5 <log>.
A job's pids are its own and the runs it detached; its CPU counts all of them and everything under them.
Usual causes: (a) the same heavy command running twice at once on the same data, so the machine swaps and
everything crawls; (b) a job whose result is already useless: the ticket's own log, a message or another ticket's
brief says it runs without a fix it needs; (c) a hung job: no CPU for minutes and a log that stopped growing;
(d) a wait on a ticket, file or message that will never come.
A log written in the last few minutes is progress, whatever the CPU: such a job is not hung.

You may do two things only: swairm run --stop <job> for a useless, duplicate or hung job, and
swairm msg <ticket> "one line: what you did and the exact next step" to tell its builder. A job that is slow but
still making progress needs no fix: leave it running.
Never: edit or commit, run the ticket's own work, answer a question, use --as, stop anything except through
swairm run --stop, or wait (no sleep, no swairm wait, no loops).

End with exactly one line: "fixed: <id> <what you did>" ("fixed: <id> no fix needed, <why>" when it is only slow),
or "not fixed: <id> <why, and what the owner should look at>".`

// stuckBrief is the investigator's task: the ticket, what the watcher found and the machine's state.
func (r *Repo) stuckBrief(id string, fs []suspect) string {
	var b strings.Builder
	if t, err := r.load(id); err == nil {
		fmt.Fprintf(&b, "Ticket %s (%s): %s\n", id, t.State, oneLine(t.Title, 100))
		for _, n := range t.Log[max(0, len(t.Log)-3):] {
			fmt.Fprintf(&b, "NOTE %s %s\n", n.At.Format("15:04"), oneLine(n.Text, 200))
		}
	}
	for _, f := range fs {
		fmt.Fprintf(&b, "SUSPECT %s%s\n", f.Why, f.More)
	}
	fmt.Fprintf(&b, "MACHINE %s\n", machineLine())
	b.WriteString("Look now, then end with your one line.")
	return b.String()
}

// watchStuck deals with each ticket that looks stuck and was not looked at in the last stuck.again minutes: the
// owner is told of a wait for an answer, an investigator looks at the rest (when can: agents may be started now).
func (s *supervisor) watchStuck(now time.Time, can bool) {
	all := s.r.suspects(now)
	if len(all) == 0 {
		return
	}
	seen := s.r.lookedAt()
	open := map[string][]suspect{}
	var order []string
	for _, f := range all {
		if l, ok := seen[f.Key]; ok && now.Sub(l.At) < s.r.stuckAgain() {
			continue
		}
		if open[f.Ticket] == nil {
			order = append(order, f.Ticket)
		}
		open[f.Ticket] = append(open[f.Ticket], f)
	}
	looking := map[string]bool{}
	for _, x := range s.agents {
		if x.a.Role == "investigator" {
			looking[x.a.About] = true
		}
	}
	for _, id := range order {
		var rest []suspect
		for _, f := range open[id] {
			if !f.Ask {
				rest = append(rest, f)
				continue
			}
			s.r.setLooked(now, func(m map[string]looked) { m[f.Key] = looked{At: now, Result: "the owner was told"} })
			s.r.event("SUSPECT %s %s: the owner was told", id, f.Why)
			told := s.r.alertWait(id, f.Why, f.Asked)
			s.r.noteTold(id, "stuck", f.Why+": the owner was told", s.r.by(), told)
			s.e.say("SUSPECT %s %s: the owner was told", id, f.Why)
		}
		if len(rest) == 0 || looking[id] || !can || s.count("investigator") >= s.r.Cfg.Stuck.Investigators {
			continue
		}
		_, last := s.r.unread("investigator") // it starts with an empty inbox, not every old message to all
		s.r.markSeen("investigator", last)
		a := s.launch("investigator", "", s.r.Main, investigatorPrompt, s.r.stuckBrief(id, rest), "investigator")
		if a == nil {
			continue
		}
		a.About = id
		s.save(a)
		var whys []string
		s.r.setLooked(now, func(m map[string]looked) {
			for _, f := range rest {
				m[f.Key] = looked{At: now, By: a.Name}
				whys = append(whys, f.Why)
			}
		})
		s.r.event("SUSPECT %s %s: %s looks", id, strings.Join(whys, "; "), a.Name)
		s.r.note(id, "stuck", strings.Join(whys, "; ")+": "+a.Name+" looks into it")
		s.e.say("SUSPECT %s %s: %s looks", id, strings.Join(whys, "; "), a.Name)
	}
}

// investigated takes an ended investigator's last line. "fixed: ..." is recorded; anything else (not fixed, no
// answer, stopped at its deadline) goes to the owner. retry: it never got to look (the API was unreachable, or it
// died at once as under a usage limit), so its suspects are open again and nobody is told.
func (s *supervisor) investigated(a *Agent, retry bool) {
	res := strings.TrimSpace(strings.Trim(strings.TrimSpace(a.Result), "`*\""))
	low := strings.ToLower(res)
	fixed := strings.HasPrefix(low, "fixed:")
	if !fixed && !strings.HasPrefix(low, "not fixed:") {
		res = "not fixed: " + a.About + " the investigator gave no answer"
		if a.Result != "" {
			res += " (it ended with: " + oneLine(a.Result, 120) + ")"
		}
	}
	now := time.Now()
	s.r.setLooked(now, func(m map[string]looked) {
		for k, l := range m {
			if l.By != a.Name {
				continue
			}
			if retry {
				delete(m, k)
			} else {
				l.Result = res
				m[k] = l
			}
		}
	})
	if retry {
		return
	}
	s.r.event("INVESTIGATED %s by %s: %s", a.About, a.Name, res)
	told := !fixed && s.r.notify("alert", a.About, "Swarm: look at "+a.About, strings.TrimSpace(res[len("not fixed:"):]))
	s.r.noteTold(a.About, "investigated", res, a.Name, told)
	s.e.say("INVESTIGATED %s by %s: %s", a.About, a.Name, res)
}

// suspectLine is status's line for what looks stuck, with what was done about each.
func (r *Repo) suspectLine(now time.Time) string {
	sus := r.suspects(now)
	if len(sus) == 0 {
		return ""
	}
	seen := r.lookedAt()
	var parts []string
	for _, f := range sus {
		p := f.Ticket + " " + f.Why
		if l, ok := seen[f.Key]; ok && now.Sub(l.At) < r.stuckAgain() {
			switch {
			case l.Result != "":
				p += fmt.Sprintf(" [%s ago: %s]", ago(now.Sub(l.At)), trim(l.Result, 120))
			case l.By != "":
				p += " [" + l.By + " is looking]"
			}
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " | ")
}
