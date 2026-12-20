package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	FixFiled  time.Time `json:"fix_filed,omitzero"` // when the gate filed FixTicket: that ticket's created time
	Pid       int       `json:"pid,omitempty"`
	Picked    *gatePick `json:"picked,omitempty"` // the mode chosen on the board
}

// GateMode is when the gate runs by itself; it never does unless tickets have landed since its last run. On
// request (swairm gate, the board's button) it runs in every mode.
type GateMode struct {
	Mode  string `json:"mode"`  // one of gateModes
	At    string `json:"at"`    // schedule: local "HH:MM", once a day
	Load  int    `json:"load"`  // idle: the 1-minute load is under this percent of the cores
	Every int    `json:"every"` // every: this many landings since the last run
}

// gateModes: schedule is the default. idle is for a suite that should not compete with the builders for the
// machine, every for a suite cheap enough to find a break within a few landings, manual for one the owner starts.
var gateModes = []string{"schedule", "idle", "every", "manual"}

const (
	gateIdleGap = time.Hour      // idle: at most one run in this long, so a quiet machine does not gate every landing
	gateIdleMax = 24 * time.Hour // idle: a machine that is never quiet still runs it this long after the last run
)

// gatePick is a mode chosen on the board, with what swairm.json said then: the pick holds until the file's gate
// keys change, so whichever was changed last is in force.
type gatePick struct {
	Mode GateMode `json:"mode"`
	Was  GateMode `json:"was"`
}

// gateWorktree is the worktree the gate runs in, .worktrees/_gate: swairm's own, no ticket's.
const gateWorktree = "_gate"

// String says when the gate runs by itself, in a few words.
func (m GateMode) String() string {
	switch m.Mode {
	case "idle":
		return fmt.Sprintf("when load is under %d%%", m.Load)
	case "every":
		if m.Every == 1 {
			return "every landing"
		}
		return fmt.Sprintf("every %d landings", m.Every)
	case "manual":
		return "on request only"
	}
	return "daily at " + m.At
}

// again says when the gate next runs, for a line of output: by itself in its mode, or asked for.
func (m GateMode) again() string {
	if m.Mode == "manual" {
		return "on request only: swairm gate"
	}
	return m.String() + ", or swairm gate"
}

// cfgGateMode is the mode swairm.json gives.
func (r *Repo) cfgGateMode() GateMode {
	return GateMode{Mode: r.Cfg.GateMode, At: r.Cfg.GateAt, Load: r.Cfg.GateLoad, Every: r.Cfg.GateEvery}
}

// mode is the mode in force: the one picked on the board while swairm.json says what it said then, else the file's.
func (g GateState) mode(cfg GateMode) GateMode {
	if g.Picked != nil && g.Picked.Was == cfg {
		return g.Picked.Mode
	}
	return cfg
}

func (r *Repo) gateMode() GateMode { return r.gateState().mode(r.cfgGateMode()) }

// pickGateMode is the board's choice: a mode and the value it needs. A value left out (empty, 0) keeps what it was.
func (r *Repo) pickGateMode(mode, at string, load, every int) (GateMode, error) {
	cfg := r.cfgGateMode()
	m := r.gateMode()
	if !slices.Contains(gateModes, mode) {
		return m, errors.New("mode is one of " + strings.Join(gateModes, ", "))
	}
	m.Mode = mode
	if at != "" {
		if _, err := time.Parse("15:04", at); err != nil {
			return m, errors.New(`at is a local time "HH:MM"`)
		}
		m.At = at
	}
	if load != 0 {
		if load < 1 || load > 1000 {
			return m, errors.New("load is a percent of the cores, 1 to 1000")
		}
		m.Load = load
	}
	if every != 0 {
		if every < 1 || every > 1000 {
			return m, errors.New("every is a number of landings, 1 to 1000")
		}
		m.Every = every
	}
	r.gateUpdate(func(g *GateState) {
		if g.Picked = (&gatePick{Mode: m, Was: cfg}); m == cfg {
			g.Picked = nil
		}
	})
	return m, nil
}

func (g GateState) Running() bool { return g.Pid != 0 && alive(g.Pid) }
func (g GateState) Culprits() string {
	if len(g.Suspects) == 0 {
		return "?"
	}
	return fewIDs(g.Suspects)
}

// gateState reads gate.json. Its fix ticket is kept only while it is the ticket the gate filed: a gate once took a
// fix-N from its counter that an imported plan ticket already had, and status read the red base as handled by
// that old landed ticket.
func (r *Repo) gateState() GateState {
	var g GateState
	_ = readJSON(r.p("gate.json"), &g)
	if g.FixTicket != "" && !r.filedByGate(g) {
		g.FixTicket, g.FixFiled = "", time.Time{}
	}
	return g
}

// gateFixTitle starts the title of every fix ticket the gate files.
const gateFixTitle = "Base is red: "

// filedByGate: the gate's fix ticket exists and is the one the gate created. A gate.json written before fix_filed
// was kept goes by the title the gate gives its tickets.
func (r *Repo) filedByGate(g GateState) bool {
	t, err := r.load(g.FixTicket)
	if err != nil {
		return false
	}
	if g.FixFiled.IsZero() {
		return strings.HasPrefix(t.Title, gateFixTitle)
	}
	return t.Created.Equal(g.FixFiled)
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
// ticket: the supervisor starts the gate when its mode says (gateByMode), and swairm gate on request.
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

// gateDue says whether the gate should start by itself: never without landings since its last run, then by mode.
// schedule: the last run was before the most recent gate_at moment (so a machine that was off then runs it at its
// next tick). idle: the machine is quiet and the last run was over an hour ago, or it was over a day ago, quiet
// or not (also where the load cannot be read: ok false). every: that many landings. manual: never.
func gateDue(g GateState, m GateMode, now time.Time, load loadAvg, ok bool) bool {
	if len(g.Since) == 0 {
		return false
	}
	switch m.Mode {
	case "manual":
		return false
	case "every":
		return len(g.Since) >= m.Every
	case "idle":
		since := now.Sub(g.Ran)
		quiet := ok && load.L1*100 < float64(m.Load*load.Cores)
		return quiet && since >= gateIdleGap || since >= gateIdleMax
	}
	last, _ := gateMoment(m.At, now)
	return g.Ran.Before(last)
}

// gateByMode starts the gate in the background when gateDue and none is running. Called by the supervisor's loop.
func (r *Repo) gateByMode() {
	g := r.gateState()
	if r.Cfg.Gate == "" || g.Running() {
		return
	}
	if load, ok := machineLoad(); !gateDue(g, g.mode(r.cfgGateMode()), time.Now(), load, ok) {
		return
	}
	r.startJob("gate", []string{selfPath(), "--as", "gate", "gate"}, r.Main, true, aloneWord(r.Cfg, r.Cfg.Gate), "gate", "", "")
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
// command the gate runs. A check tests only its ticket's changes; what two tickets break together is the gate's
// job.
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
			return fmt.Errorf("REFUSED %s: check %s runs `%s`, which the gate runs (the whole suite). A check tests only this ticket's changes: name the test files, packages or paths it touches. The gate runs the full suite on %s %s", t.ID, c.ID, p, r.Cfg.Base, r.gateMode().again())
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
	dir := r.WorktreePath(gateWorktree)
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
			g.State, g.LastGreen, g.Tested, g.Ran, g.Suspects, g.FixTicket, g.FixFiled, g.Pid = "green", sha, sha, time.Now(), nil, "", time.Time{}, 0
		})
		if prev.State == "red" {
			r.send("gate", "all", "GREEN base "+r.Cfg.Base+" passes the gate again")
		}
		r.event("GATE green %s", short(sha))
		r.activity(span{Start: start, Kind: "gate", Who: "gate", What: short(sha), Result: "green"})
		e.say("GREEN %s gate passed in %.0fs", short(sha), secs)
		return 0
	}
	fix, filed, result, fixLine := prev.FixTicket, prev.FixFiled, "red, fix "+prev.FixTicket, "Fix ticket "+prev.FixTicket+"."
	if prev.State != "red" || fix == "" || r.isLanded(fix) {
		accept, narrowed := r.fixChecks(readFile(log))
		how := "Its checks rerun only the tests that failed; the full gate runs again " + r.gateMode().again() + "."
		if !narrowed {
			how = "The failures could not be read as test names, so its check is the full gate: ask the conductor to narrow it to what failed (swairm ask conductor \"...\")."
		}
		t := &Ticket{Title: gateFixTitle + "the gate fails after " + fewIDs(batch), Priority: 1, Milestone: "fix",
			Brief: fmt.Sprintf("The full gate (%s) fails on %s at %s. Landings in the failing batch: %s. %s Last lines of the log (%s):\n%s",
				r.Cfg.Gate, r.Cfg.Base, short(sha), orQ(batch), how, log, lastLines(readFile(log), 30)),
			Accept: accept}
		// Only a ticket the gate created is its fix: no message names one that filing did not make.
		if err := r.addNumbered(t, "fix", "fix"); err != nil {
			fix, filed, result = "", time.Time{}, "red, no fix ticket"
			fixLine = fmt.Sprintf("NO FIX TICKET: filing it failed (%v); the next gate run tries again.", err)
			r.send("gate", "all", fmt.Sprintf("RED base %s fails the gate since %s. Its fix ticket could not be filed (%v): the next gate run tries again.", r.Cfg.Base, fewIDs(batch), err))
		} else {
			fix, filed, result, fixLine = t.ID, t.Created, "red, fix "+t.ID, "Fix ticket "+t.ID+"."
			r.send("gate", "all", fmt.Sprintf("RED base %s fails the gate since %s. Fix ticket %s is filed: keep building.", r.Cfg.Base, fewIDs(batch), fix))
		}
	}
	r.gateUpdate(func(g *GateState) {
		g.State, g.Tested, g.Ran, g.FixTicket, g.FixFiled, g.Pid = "red", sha, time.Now(), fix, filed, 0
		if fix != prev.FixTicket || prev.State != "red" { // a new fix ticket names this run's batch
			g.Suspects = batch
		}
	})
	r.event("GATE red %s %s", short(sha), fix)
	r.activity(span{Start: start, Kind: "gate", Who: "gate", What: short(sha), Result: result})
	e.say("RED %s gate failed (exit %d, %.0fs). %s Log %s\n%s", short(sha), code, secs, fixLine, log, lastLines(readFile(log), 15))
	return 1
}

// fewIDs names a batch of landings in one short line: up to three, then how many more ("a,b,c and 397 more"), so a
// title or a status line stays readable after a long red spell. A ticket's brief keeps the whole list (orQ).
func fewIDs(ids []string) string {
	const show = 3
	if len(ids) <= show+1 {
		return orQ(ids)
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ids[:show], ","), len(ids)-show)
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
// what crashed or forgotten agents left behind, then runs the health checks (health.go) and prints their findings.
// --fix repairs what it can; --ignore and --ignored keep findings out. r is nil outside a repository.
func cmdDoctor(e *Env, r *Repo, args []string) int {
	const use = "doctor [--fix] | doctor --ignore <finding-id> | doctor --ignored"
	fix := len(args) == 1 && args[0] == "--fix"
	if len(args) > 0 && !fix {
		if r == nil || !(len(args) == 2 && args[0] == "--ignore" || len(args) == 1 && args[0] == "--ignored") {
			return e.usage(use)
		}
		doctorHealth(e, r, args)
		return 0
	}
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
		if t.State == Building && r.heard(t.ID) >= r.stale() && r.liveBuilder(t.ID, "") == "" {
			report("%s building but not heard from in %s: back to ready (its worktree is kept, the next builder resumes it)", t.ID, ago(r.heard(t.ID)))
			if fix {
				r.update(t.ID, func(t *Ticket) error { t.State = Open; return nil })
				r.releaseLocks(t.ID)
			}
		}
		if t.State == Landed {
			if _, err := os.Stat(r.WorktreePath(t.ID)); err == nil {
				if wt := r.WorktreePath(t.ID); !fileExists(filepath.Join(wt, ".git")) {
					// Not a worktree: files a process wrote at the old path after the worktree was retired. They may
					// be someone's data and the writer may still run, so doctor names them and leaves them.
					e.say("WARN %s landed: %s is no worktree, only files written there after it was retired. Once nothing writes there: rm -rf %s", t.ID, wt, shq(wt))
					continue
				}
				if by := r.worktreeUser(t.ID); by != "" {
					e.say("WARN %s landed: worktree kept while %s still runs in it; it is retired once that ends", t.ID, by)
					continue
				}
				if fix {
					spared, err := r.retireWorktree(t.ID)
					if err != nil {
						e.say("WARN %s worktree kept (%v): %s", t.ID, err, r.WorktreePath(t.ID))
						continue
					}
					r.event("WORKTREE %s %s (landed, doctor --fix)", t.ID, map[bool]string{true: "kept as a spare", false: "removed"}[spared])
				}
				report("%s landed: worktree retired (kept as a spare or removed)", t.ID)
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
	if fix {
		git(r.Main, "worktree", "prune")
	}
	if issues == 0 {
		e.say("OK nothing to fix")
	} else if !fix {
		e.say("run swairm doctor --fix to repair these")
	}
	doctorHealth(e, r, nil)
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
