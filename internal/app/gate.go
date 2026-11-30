package app

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// GateState is the base branch's health, as the last batch gate found it.
type GateState struct {
	State     string    `json:"state"` // "", green, red
	LastGreen string    `json:"last_green,omitempty"`
	Tested    string    `json:"tested,omitempty"`
	Ran       time.Time `json:"ran,omitzero"`
	Since     []string  `json:"since,omitempty"`    // landed since the last gate run started
	Suspects  []string  `json:"suspects,omitempty"` // landings in the batch that went red
	FixTicket string    `json:"fix_ticket,omitempty"`
	Pid       int       `json:"pid,omitempty"`
}

func (g GateState) Running() bool { return g.Pid != 0 && alive(g.Pid) }
func (g GateState) Culprits() string {
	if len(g.Suspects) == 0 {
		return "?"
	}
	return strings.Join(g.Suspects, ",")
}

func (r *Repo) gateState() GateState {
	var g GateState
	_ = readJSON(r.p("gate.json"), &g)
	return g
}

func (r *Repo) gateUpdate(fn func(g *GateState)) GateState {
	var g GateState
	withLock(r.p("gate.lock"), func() error {
		g = r.gateState()
		fn(&g)
		return writeJSON(r.p("gate.json"), g)
	})
	return g
}

// afterLanding records the landing for the next gate run. It starts nothing, not even for a red base's fix
// ticket: the gate runs daily (gateByTime) and on request (swairm gate), never per landing.
func (r *Repo) afterLanding(id string) {
	r.gateUpdate(func(g *GateState) { g.Since = append(g.Since, id) })
}

// gateMoment is the most recent local HH:MM at or before now, and the next one after it. A malformed at is
// the default.
func gateMoment(at string, now time.Time) (last, next time.Time) {
	tm, err := time.Parse("15:04", at)
	if err != nil {
		tm, _ = time.Parse("15:04", defaultGateAt)
	}
	last = time.Date(now.Year(), now.Month(), now.Day(), tm.Hour(), tm.Minute(), 0, 0, now.Location())
	if last.After(now) {
		last = last.AddDate(0, 0, -1)
	}
	return last, last.AddDate(0, 0, 1)
}

// gateDue says whether the daily gate should start: landings are untested and the last run was before the most
// recent gate_at moment (so a machine that was off at gate_at runs it at its next tick).
func gateDue(g GateState, at string, now time.Time) bool {
	last, _ := gateMoment(at, now)
	return len(g.Since) > 0 && g.Ran.Before(last)
}

// gateByTime is the daily gate job: it starts the gate in the background when gateDue and none is running.
// Called by the supervisor's loop.
func (r *Repo) gateByTime() {
	g := r.gateState()
	if r.Cfg.Gate == "" || g.Running() || !gateDue(g, r.Cfg.GateAt, time.Now()) {
		return
	}
	r.startJob("gate", []string{selfPath(), "--as", "gate", "gate"}, r.Main, true, aloneWord(r.Cfg, r.Cfg.Gate), "gate")
}

// gateParts splits a command on &&, ||, ; and | into its commands, trimmed, without the ones that only change
// directory.
func gateParts(run string) []string {
	run = strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n").Replace(run)
	var ps []string
	for _, p := range strings.Split(run, "\n") {
		p = strings.TrimSpace(p)
		if p == "" || p == "cd" || strings.HasPrefix(p, "cd ") {
			continue
		}
		ps = append(ps, p)
	}
	return ps
}

// wholeSuite says why a check is the whole suite, or "". The repository's own gate is the only definition of the
// whole suite (swairm knows no test runner or build tool): a check is whole-suite when one of its commands is a
// command the gate runs. A check tests only its ticket's changes; what two tickets break together is the daily
// gate's job.
func (r *Repo) wholeSuite(run string) string {
	if r.Cfg.Gate == "" {
		return ""
	}
	in := map[string]bool{}
	for _, p := range gateParts(r.Cfg.Gate) {
		in[p] = true
	}
	for _, p := range gateParts(run) {
		if in[p] {
			return p
		}
	}
	return ""
}

// isGate says whether a check's command runs the whole suite.
func (r *Repo) isGate(run string) bool { return r.wholeSuite(run) != "" }

// refuseGateChecks: no ticket checks with a command the gate runs (the gate's own fix ticket is filed by addTicket
// and may, when it cannot tell which tests failed).
func (r *Repo) refuseGateChecks(t *Ticket) error {
	for _, c := range t.Accept {
		if p := r.wholeSuite(c.Run); p != "" {
			return fmt.Errorf("REFUSED %s: check %s runs `%s`, which the gate runs (the whole suite). A check tests only this ticket's changes: name the test files, packages or paths it touches. The full suite runs daily on %s and on request (swairm gate)", t.ID, c.ID, p, r.Cfg.Base)
		}
	}
	return nil
}

// narrowTickets are the open or building tickets that still check with a command the gate runs.
func (r *Repo) narrowTickets(ts []*Ticket) []string {
	var ids []string
	for _, t := range ts {
		if t.State != Open && t.State != Building {
			continue
		}
		for _, c := range t.Accept {
			if r.isGate(c.Run) {
				ids = append(ids, t.ID)
				break
			}
		}
	}
	return ids
}

// fixChecks are a red base's fix ticket's checks: per gate_rerun rule (in name order) that matched failed tests
// in the log, its run with those tests. With no rule matching anything, the full gate (and false).
func (r *Repo) fixChecks(log string) (Checks, bool) {
	var cs Checks
	for _, f := range failedTestsByRule(r.Cfg.GateRerun, log) {
		q := make([]string, len(f.Tests))
		for i, id := range f.Tests {
			q[i] = shq(id)
		}
		cs = append(cs, Check{ID: fmt.Sprintf("a%d", len(cs)+1),
			Text: fmt.Sprintf("the %d test(s) the gate failed, found by gate_rerun rule %s, pass", len(f.Tests), f.Rule),
			Run:  strings.ReplaceAll(f.Run, "{tests}", strings.Join(q, " "))})
	}
	if len(cs) == 0 {
		return Checks{{ID: "a1", Text: "the full gate passes", Run: r.Cfg.Gate}}, false
	}
	return cs, true
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// ruleTests are the failed tests one gate_rerun rule found in a log.
type ruleTests struct {
	Rule, Run string
	Tests     []string
}

// failedTestsByRule applies the usable rules in name order to a gate log (colours stripped): each line a rule's
// match fits gives one test, the group's text, once each and in order. Rules that found nothing are left out.
func failedTestsByRule(rules map[string]RerunRule, log string) []ruleTests {
	names := make([]string, 0, len(rules))
	for n := range rules {
		names = append(names, n)
	}
	sort.Strings(names)
	lines := strings.Split(ansiRe.ReplaceAllString(log, ""), "\n")
	var out []ruleTests
	for _, n := range names {
		re := rules[n].pattern()
		if re == nil {
			continue
		}
		seen := map[string]bool{}
		rt := ruleTests{Rule: n, Run: rules[n].Run}
		for _, l := range lines {
			if m := re.FindStringSubmatch(strings.TrimRight(l, "\r")); m != nil && m[1] != "" && !seen[m[1]] {
				seen[m[1]] = true
				rt.Tests = append(rt.Tests, m[1])
			}
		}
		if len(rt.Tests) > 0 {
			out = append(out, rt)
		}
	}
	return out
}

// unusableRules are the gate_rerun rules that have no usable match, in name order.
func (r *Repo) unusableRules() []string {
	var ns []string
	for n, rule := range r.Cfg.GateRerun {
		if rule.pattern() == nil {
			ns = append(ns, n)
		}
	}
	sort.Strings(ns)
	return ns
}

func cmdGate(e *Env, r *Repo, args []string) int {
	if len(args) > 0 {
		e.say("USAGE swairm gate takes no arguments: it runs the full gate now. For its state: swairm status")
		return 2
	}
	if r.Cfg.Gate == "" {
		e.say(`NO GATE: set "gate" in swairm.json to the command that runs all of this repository's tests`)
		return 1
	}
	var started bool
	var batch []string
	sha := rev(r.Main, "refs/heads/"+r.Cfg.Base)
	r.gateUpdate(func(g *GateState) {
		if g.Running() {
			return
		}
		started = true
		batch, g.Since, g.Pid = g.Since, nil, os.Getpid()
	})
	if !started {
		e.say("RUNNING gate already (swairm wait job:gate)")
		return 0
	}
	dir := r.WorktreePath("_gate")
	var err error
	if _, serr := os.Stat(dir); serr != nil {
		_, err = git(r.Main, "worktree", "add", "--quiet", "--detach", dir, sha)
	} else {
		_, err = git(dir, "checkout", "--quiet", "--detach", "--force", sha)
	}
	if err != nil {
		r.gateUpdate(func(g *GateState) { g.Pid, g.Since = 0, append(batch, g.Since...) })
		return e.fail(err)
	}
	log := r.p("gate.log")
	start := time.Now()
	if d := droppedOptions(); len(d) > 0 {
		e.say(droppedNote, strings.Join(d, ", "), "the gate")
	}
	code := runShell(r.Cfg.Gate, dir, log, append(r.cfgEnv(), "SWAIRM_GATE=1"))
	secs := time.Since(start).Seconds()
	prev := r.gateState()
	if code == 0 {
		r.gateUpdate(func(g *GateState) {
			g.State, g.LastGreen, g.Tested, g.Ran, g.Suspects, g.FixTicket, g.Pid = "green", sha, sha, time.Now(), nil, "", 0
		})
		if prev.State == "red" {
			r.send("gate", "all", "GREEN base "+r.Cfg.Base+" passes the gate again")
		}
		r.event("GATE green %s", short(sha))
		e.say("GREEN %s gate passed in %.0fs", short(sha), secs)
		return 0
	}
	fix := prev.FixTicket
	if prev.State != "red" || fix == "" || r.isLanded(fix) {
		n, _ := r.next("fix")
		fix = fmt.Sprintf("fix-%d", n)
		accept, narrowed := r.fixChecks(readFile(log))
		how := "Its checks rerun only the tests that failed; the full gate runs again daily at " + r.Cfg.GateAt + ", or swairm gate."
		if !narrowed {
			how = "The failures could not be read as test names, so its check is the full gate: ask the conductor to narrow it to what failed (swairm ask conductor \"...\")."
		}
		t := &Ticket{ID: fix, Title: "Base is red: the gate fails after " + orQ(batch), Priority: 1, Milestone: "fix",
			Brief: fmt.Sprintf("The full gate (%s) fails on %s at %s. Landings in the failing batch: %s. %s Last lines of the log (%s):\n%s",
				r.Cfg.Gate, r.Cfg.Base, short(sha), orQ(batch), how, log, lastLines(readFile(log), 30)),
			Accept: accept}
		r.addTicket(t, false)
		r.send("gate", "all", fmt.Sprintf("RED base %s fails the gate since %s. Fix ticket %s is filed: keep building.", r.Cfg.Base, orQ(batch), fix))
	}
	r.gateUpdate(func(g *GateState) {
		g.State, g.Tested, g.Ran, g.FixTicket, g.Pid = "red", sha, time.Now(), fix, 0
		if fix != prev.FixTicket || prev.State != "red" { // a new fix ticket names this run's batch
			g.Suspects = batch
		}
	})
	r.event("GATE red %s %s", short(sha), fix)
	e.say("RED %s gate failed (exit %d, %.0fs). Fix ticket %s. Log %s\n%s", short(sha), code, secs, fix, log, lastLines(readFile(log), 15))
	return 1
}

func orQ(ids []string) string {
	if len(ids) == 0 {
		return "an unknown landing"
	}
	return strings.Join(ids, ",")
}

func (r *Repo) isLanded(id string) bool {
	t, err := r.load(id)
	return err == nil && (t.State == Landed || t.State == Cancelled)
}

// cmdDoctor checks the machine (Claude Code settings, daemon, skill, PATH, old kit) and, inside a repository,
// what crashed or forgotten agents left behind. --fix repairs what it can. r is nil outside a repository.
func cmdDoctor(e *Env, r *Repo, args []string) int {
	fix := len(args) > 0 && args[0] == "--fix"
	issues := 0
	report := func(format string, a ...any) {
		issues++
		tag := "FOUND"
		if fix {
			tag = "FIXED"
		}
		e.say(tag+" "+format, a...)
	}
	machineChecks(e, fix, report)
	if r == nil {
		if issues == 0 {
			e.say("OK nothing to fix")
		} else if !fix {
			e.say("run swairm doctor --fix to repair these")
		}
		return 0
	}
	for _, t := range r.all() {
		if t.State == Building && r.heard(t.ID) >= r.stale() {
			report("%s building but not heard from in %s: back to ready (its worktree is kept, the next builder resumes it)", t.ID, ago(r.heard(t.ID)))
			if fix {
				r.update(t.ID, func(t *Ticket) error { t.State = Open; return nil })
				r.releaseLocks(t.ID)
			}
		}
		if t.State == Landed {
			if _, err := os.Stat(r.WorktreePath(t.ID)); err == nil {
				if fix {
					if _, err := git(r.Main, "worktree", "remove", r.WorktreePath(t.ID)); err != nil {
						e.say("WARN %s worktree kept (it has changes): %s", t.ID, r.WorktreePath(t.ID))
						continue
					}
				}
				report("%s landed: worktree removed", t.ID)
			}
		}
	}
	if missing := r.landedWithoutTime(); len(missing) > 0 {
		report("%d landed tickets have no landing time: taken from their commits", len(missing))
		if fix {
			r.fillLandedAt(missing)
		}
	}
	for _, f := range listJSON(r.p("locks")) {
		var l fileLock
		if readJSON(f, &l) == nil {
			if t, _ := r.load(l.Ticket); !live(t) {
				report("lock on %s held by finished %s: released", l.Path, l.Ticket)
				if fix {
					os.Remove(f)
				}
			}
		}
	}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && j.Ended.IsZero() && j.Pid != 0 && !alive(j.Pid) {
			report("job %s died without an exit code: marked DIED", j.Name)
			if fix {
				j.Ended, j.Exit = time.Now(), -2
				writeJSON(f, j)
			}
		}
	}
	if g := r.gateState(); g.Pid != 0 && !alive(g.Pid) {
		report("gate run died: cleared")
		if fix {
			r.gateUpdate(func(g *GateState) { g.Pid = 0 })
		}
	}
	if mustGit(r.Main, "symbolic-ref", "--quiet", "--short", "HEAD") == r.Cfg.Base {
		if d := lines(mustGit(r.Main, "status", "--porcelain", "--untracked-files=no")); len(d) > 0 {
			e.say("WARN the main checkout has %d changed file(s) on %s; landings stop if they touch the same files", len(d), r.Cfg.Base)
		}
	}
	if fix {
		git(r.Main, "worktree", "prune")
	}
	if issues == 0 {
		e.say("OK nothing to fix")
	} else if !fix {
		e.say("run swairm doctor --fix to repair these")
	}
	return 0
}

func (r *Repo) landedWithoutTime() []*Ticket {
	var out []*Ticket
	for _, t := range r.all() {
		if t.State == Landed && t.LandedAt.IsZero() && t.Commit != "" {
			out = append(out, t)
		}
	}
	return out
}

// fillLandedAt sets each ticket's landing time from its commit's date.
func (r *Repo) fillLandedAt(ts []*Ticket) {
	when := map[string]time.Time{}
	out, _ := git(r.Main, "log", "--all", "--format=%H %cI")
	for _, l := range strings.Split(out, "\n") {
		if h, d, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			if at, err := time.Parse(time.RFC3339, d); err == nil {
				when[h] = at
			}
		}
	}
	for _, t := range ts {
		at, ok := when[t.Commit]
		if !ok {
			for h, a := range when { // a short sha
				if strings.HasPrefix(h, t.Commit) {
					at, ok = a, true
					break
				}
			}
		}
		if ok {
			r.update(t.ID, func(x *Ticket) error { x.LandedAt = at; return nil })
		}
	}
}
