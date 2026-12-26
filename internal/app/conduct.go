package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// swairm conduct: a plain loop, no model, so it costs no tokens. It keeps builder lanes full, starts a reviewer
// when tickets wait for review and a coordinator only when something needs judgement. Every agent is a fresh
// headless session; the loop reads each one's context size as it runs and tells it to wrap up at its limit
// (max_context, or its ticket's own: limits.go).

type Agent struct {
	Name     string    `json:"name"`
	Role     string    `json:"role"`
	Model    string    `json:"model,omitempty"`   // the model it runs on: what it was started with, then what its stream says
	Account  string    `json:"account,omitempty"` // the Claude account it was started under; its usage limit is that one's
	Ticket   string    `json:"ticket,omitempty"`
	About    string    `json:"about,omitempty"` // an investigator's: the ticket it looks at (never its own to build)
	Pid      int       `json:"pid"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitzero"`
	Context  int       `json:"context"`
	Tokens   int       `json:"tokens,omitempty"` // its turns' tokens (subagents too) priced as input: output ×5, cache writes ×1.25, cache reads ×0.1
	Priced   bool      `json:"priced,omitempty"` // Tokens are priced; an older record is recounted from its log once
	Turns    int       `json:"turns,omitempty"`  // the model's replies those tokens were counted from
	Cost     float64   `json:"cost_usd"`
	Exit     int       `json:"exit"`
	Log      string    `json:"log"`
	Warned   bool      `json:"warned,omitempty"`
	Reminded int       `json:"reminded,omitempty"`     // the context size it was last told it carries a lot at (TOKENS)
	Max      int       `json:"max_context,omitempty"`  // the context size it is told to wrap up at: its ticket's, its type's or the repository's (limits.go)
	Stop     int       `json:"stop_context,omitempty"` // and the one it is stopped at
	Window   int       `json:"window,omitempty"`       // its model's context window, as the agent command said when the run ended
	Stopped  bool      `json:"stopped,omitempty"`      // swairm stopped it (context, deadline): dated on its ticket once
	Result   string    `json:"result,omitempty"`
	CPU      []int     `json:"cpu,omitempty"`   // recent samples, oldest first: percent of one core; everything it started and its ticket's running jobs
	Mem      []int     `json:"mem,omitempty"`   // the same samples' resident memory, MB
	Net      []int     `json:"net,omitempty"`   // and network in and out so far, KB (macOS; netTotal)
	CtxS     []int     `json:"ctx_s,omitempty"` // its context at each sample
	TokS     []int     `json:"tok_s,omitempty"` // its tokens at each sample
}

// usageEvery and usageKeep: one CPU, memory and network sample every 15 seconds, the last 10 minutes kept for the
// board.
const (
	usageEvery = 15 * time.Second
	usageKeep  = 40
)

type running struct {
	mu      sync.Mutex // guards a.Exit, written by the wait goroutine
	a       *Agent
	off     int64          // how much of the agent's log has been read
	adopted bool           // started by an earlier daemon: no Wait, its end is seen when the pid goes
	msgTok  map[string]int // tokens counted per message id: the stream repeats a message's usage on each block
	priorN  int            // how many other agents worked on its ticket
	prior   int            // tokens its ticket's other agents used; -1 until read
	lim     ctxLimits      // its limits, as last read
	limit   time.Time      // when the usage limit that refused it resets: it ended for the limit, not its ticket
	wins    map[string]int // the context window of each model it used, from its closing usage
	limAt   time.Time
	done    chan struct{}
}

type supervisor struct {
	r          *Repo
	e          *Env
	lanes      int
	agents     map[string]*running
	pauseUntil time.Time
	pauseFor   time.Duration
	netDown    bool      // an agent ended because the API could not be reached
	netTried   time.Time // when online() last tried the network
	limitSaid  time.Time // the usage-limit wait last said (schedule.go's limited)
	lastCoord  time.Time
	lastRing   time.Time
	lastUsage  time.Time
	told       map[string]bool // deadlocks already reported
	kept       map[string]bool // landed tickets whose worktree has changes, already said
	lastReview string
	// Questions answerers gave no answer to, by number, and when a coordinator shift was handed each (answerer.go).
	answerFails map[int]int
	handedOver  map[int]time.Time
	reviewAt    time.Time
	heldSince   map[string]time.Time // "<blocker><<held ticket>": when hurry first saw an unstarted ticket held up
	// Claimed tickets whose worktree_reset runs now, in a goroutine of its own: each one's builder is started when
	// its reset ends (resetsEnded), and counts towards the lanes until then. A reset can take minutes; run inside
	// the pass, it held up the repository's reaping, context limits and lane changes for as long.
	resetting map[string]bool
	resetDone chan resetEnd
	merging   map[string]bool // claimed merge tickets a job lands without an agent (merge.go); each counts as a lane
	spreading chan string     // a feature is on its way to another machine by itself (spread.go); nil: none is
	leaving   map[string]bool // that feature's tickets: no lane here starts one
}

// resetEnd is a worktree_reset that has ended: the ticket, its builder's task with the reset's result first, and
// whether it starts in a lane lent to it.
type resetEnd struct {
	id, task string
	lent     bool
}

// conduct.on in the state dir turns the machine daemon's supervisor on for this repository.
type conductFlag struct {
	Lanes int       `json:"lanes"`
	Since time.Time `json:"since"`
}

func conductIsOn(r *Repo) bool {
	_, on := r.conductFlag()
	return on
}

func (r *Repo) conductFlag() (conductFlag, bool) {
	var f conductFlag
	if r.paused() { // built on another machine, or on its way to one: nothing starts here (away.go)
		return f, false
	}
	if readJSON(r.p("conduct.on"), &f) != nil {
		return f, false
	}
	if f.Lanes <= 0 {
		f.Lanes = r.Cfg.Lanes
	}
	return f, true
}

// conductOn has the daemon keep this many builders running; it picks the change up within a second.
func (r *Repo) conductOn(lanes int) error {
	os.Remove(r.p("conduct.stop"))
	os.Remove(r.p("conduct.off"))
	since := time.Now()
	if f, on := r.conductFlag(); on {
		since = f.Since
	}
	return writeJSON(r.p("conduct.on"), conductFlag{Lanes: lanes, Since: since})
}

// conductOff starts no new agents; running ones finish their work. Remembered: new tickets do not turn it on.
func (r *Repo) conductOff() {
	os.Remove(r.p("conduct.on"))
	os.WriteFile(r.p("conduct.off"), nil, 0o644)
	os.WriteFile(r.p("conduct.stop"), nil, 0o644)
}

// autoConduct turns agents on when a repository gets tickets, unless it said no (conduct off, or "conduct": false).
func (e *Env) autoConduct(r *Repo) {
	if r.paused() {
		return
	}
	if _, on := r.conductFlag(); on || fileExists(r.p("conduct.off")) || r.Cfg.Conduct != nil && !*r.Cfg.Conduct {
		return
	}
	if writeJSON(r.p("conduct.on"), conductFlag{Lanes: r.Cfg.Lanes, Since: time.Now()}) == nil {
		ensureDaemon()
		e.say("AGENTS ON: the swairm daemon builds ready tickets here (%d lanes; swairm conduct off to stop)", r.Cfg.Lanes)
	}
}

func cmdConduct(e *Env, r *Repo, args []string) int {
	lanes := r.Cfg.Lanes
	forMin := 0.0
	untilIdle, on, here := false, false, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "off", "--stop":
			r.conductOff()
			e.say("OFF: no new agents start for %s; running ones finish their work", r.Name())
			return 0
		case "on":
			on = true
		case "--lanes":
			if i+1 < len(args) {
				fmt.Sscan(args[i+1], &lanes)
				i++
			}
		case "--for":
			if i+1 < len(args) {
				fmt.Sscan(args[i+1], &forMin)
				i++
			}
		case "--until-idle":
			untilIdle, here = true, true
		case "--here":
			here = true
		default:
			return e.usage("conduct on [--lanes N] | conduct off   (the machine daemon runs the agents)   ·   conduct --here [--until-idle] [--for MIN] (this terminal)")
		}
	}
	if on {
		if err := r.conductOn(lanes); err != nil {
			return e.fail(err)
		}
		e.say("ON: the swairm daemon runs %s's agents, %d builder lanes. Board: %s", r.Name(), lanes, boardURL(r))
		return 0
	}
	if !here {
		if f, ok := r.conductFlag(); ok {
			e.say("ON %d lanes (since %s), the daemon runs the agents. Stop: swairm conduct off", f.Lanes, f.Since.Format("Jan 2 15:04"))
		} else {
			e.say("OFF no agents start for %s. Start: swairm conduct on --lanes N", r.Name())
		}
		return 0
	}
	lock, ok := tryLock(r.p("conduct.lock"))
	if !ok {
		e.say("RUNNING already: the daemon or another conduct supervises this repository")
		return 0
	}
	defer lock.Close()
	os.Remove(r.p("conduct.stop"))
	s, err := newSupervisor(r, e, lanes)
	if err != nil {
		return e.fail(err)
	}
	defer os.Remove(r.p("conduct.json"))
	var deadline time.Time
	if forMin > 0 {
		deadline = time.Now().Add(time.Duration(forMin * float64(time.Minute)))
	}
	for {
		stopping := fileExists(r.p("conduct.stop")) || r.paused() || !deadline.IsZero() && time.Now().After(deadline)
		launched := s.tick(stopping)
		if (stopping || untilIdle && !launched && !s.pending()) && s.idle() {
			e.say("STOPPED")
			return 0
		}
		time.Sleep(time.Second)
	}
}

func newSupervisor(r *Repo, e *Env, lanes int) (*supervisor, error) {
	os.MkdirAll(r.p("agents"), 0o755)
	if err := r.agentBin(); err != nil {
		return nil, err
	}
	writeJSON(r.p("conduct.json"), map[string]any{"pid": os.Getpid(), "lanes": lanes, "started": time.Now()})
	e.say("CONDUCTING %s with %d lanes (agent %q, wrap-up at %dk context)", r.Name(), lanes, r.Cfg.Agent, r.Cfg.MaxContext/1000)
	s := &supervisor{r: r, e: e, lanes: lanes, agents: map[string]*running{}, pauseFor: time.Duration(r.Cfg.PauseMinutes) * time.Minute,
		answerFails: map[int]int{}, handedOver: map[int]time.Time{}, resetting: map[string]bool{}, resetDone: make(chan resetEnd), merging: map[string]bool{}}
	s.adopt()
	s.adoptMerges()
	s.recount()
	r.seedWindows()
	return s, nil
}

// tick is one pass: collect ended agents, start what is missing (unless stopping), enforce context limits.
func (s *supervisor) tick(stopping bool) bool {
	s.reap()
	launched := s.resetsEnded(false)
	s.mergesEnded()
	s.spreadEnded(false)
	if !stopping {
		s.spread() // before the lanes: a feature that can just start goes whole
	}
	can := !stopping && !s.limited() && time.Now().After(s.pauseUntil) && s.online() && !s.r.initWaits() // nothing is built before a project that arrived is set up (init.go)
	if can && s.fill() {
		launched = true
	}
	s.watch()
	if time.Since(s.lastRing) > 30*time.Second {
		s.lastRing = time.Now()
		s.reportDeadlocks()
		s.hurry(time.Now())
		s.watchStuck(time.Now(), can)
		s.removeLandedWorktrees()
		s.r.gateByMode()
		s.r.runSchedules(time.Now())
	}
	return launched
}

// reportDeadlocks tells the conductor and every ticket in a waiting ring, once per ring.
func (s *supervisor) reportDeadlocks() {
	if s.told == nil {
		s.told = map[string]bool{}
	}
	for _, ring := range deadlocks(s.r.waiting()) {
		var ids []string
		for _, w := range ring {
			ids = append(ids, w.Who)
		}
		sort.Strings(ids)
		key := strings.Join(ids, ",")
		if s.told[key] {
			continue
		}
		s.told[key] = true
		// The ticket that started last gives way: one named loser, so nobody waits for the other to move first.
		loser, at := ring[0].Who, time.Time{}
		for _, w := range ring {
			if t, err := s.r.load(w.Who); err == nil && t.Started.After(at) {
				loser, at = w.Who, t.Started
			}
		}
		how := "put " + loser + " on hold (swairm ticket set " + loser + " state=hold reason=\"deadlock with ...\")"
		for _, w := range ring {
			if p, ok := strings.CutPrefix(w.Cond, "free:"); ok && w.On == loser {
				how = fmt.Sprintf("%s: stop waiting, undo your change to %s (git checkout %s -- %s), swairm save, then swairm wait landed:%s and redo it on top", loser, p, s.r.Cfg.Base, p, w.Who)
			}
		}
		text := "DEADLOCK: " + ringText(ring) + ". " + loser + " started last and gives way. " + how + ". The others keep waiting."
		s.r.send("swairm", "conductor", text)
		for _, id := range ids {
			s.r.tell("swairm", id, text)
		}
		s.r.event("DEADLOCK %s", key)
		s.e.say("DEADLOCK %s", key)
	}
}

// removeLandedWorktrees retires a landed ticket's worktree as soon as nothing runs in it (no agent on the ticket,
// no job that has not ended): kept as a spare for the next ticket while there is room, else removed (spare.go).
// One with changes is kept where it is. Open, hold, building and review tickets keep theirs: the next builder
// resumes it.
func (s *supervisor) removeLandedWorktrees() {
	if s.kept == nil {
		s.kept = map[string]bool{}
	}
	busy := map[string]bool{}
	for _, x := range s.agents {
		if x.a.Ticket != "" {
			busy[x.a.Ticket] = true
		}
	}
	removed := false
	for _, t := range s.r.all() {
		if t.State != Landed || t.ID == gateWorktree || busy[t.ID] {
			continue
		}
		wt := s.r.WorktreePath(t.ID)
		if !fileExists(wt) {
			continue
		}
		spared, err := s.r.retireWorktree(t.ID)
		if errors.As(err, new(worktreeInUse)) { // a job or agent still runs in it: the next pass tries again
			continue
		}
		if err != nil {
			if !s.kept[t.ID] {
				s.kept[t.ID] = true
				s.e.say("KEPT %s worktree %v: %s", t.ID, err, wt)
			}
			continue
		}
		removed = true
		if spared {
			s.r.event("WORKTREE %s kept as a spare (landed)", t.ID)
			s.e.say("SPARE %s worktree kept for the next ticket (landed)", t.ID)
			continue
		}
		s.r.event("WORKTREE %s removed (landed)", t.ID)
		s.e.say("REMOVED %s worktree (landed)", t.ID)
	}
	if removed {
		git(s.r.Main, "worktree", "prune")
	}
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// agentBin puts this binary first on the agents' PATH as "swairm", so they never run another version.
func (r *Repo) agentBin() error {
	dir := r.p("bin")
	os.MkdirAll(dir, 0o755)
	link := filepath.Join(dir, "swairm")
	self := selfPath()
	real := link
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		real = filepath.Join(d, "swairm")
	}
	if self == link || self == real {
		return fmt.Errorf("swairm runs as its own agent link %s: start it from the installed binary", link)
	}
	os.Remove(link)
	return os.Symlink(self, link)
}

func (s *supervisor) count(role string) int {
	n := 0
	if role == "builder" {
		n = len(s.resetting) + len(s.merging) // claimed: its builder starts once its worktree_reset ends, or it needs none
	}
	for _, x := range s.agents {
		if x.a.Role == role {
			n++
		}
	}
	return n
}

// idle: no agent runs, no claimed ticket waits for its worktree_reset to end, no clean merge is landing and nothing is
// on its way to another machine.
func (s *supervisor) idle() bool {
	return len(s.agents) == 0 && len(s.resetting) == 0 && len(s.merging) == 0 && s.spreading == nil
}

// build starts a claimed ticket's builder, or lands it without one when it is a merge that was clean.
func (s *supervisor) build(id, task string, lent bool) {
	if !s.landMerge(id) {
		s.launch("builder", id, s.r.WorktreePath(id), roleText("builder"), task, "")
	}
	if lent {
		s.r.event("LANE %s starts beside the %d full lanes: a builder waiting on it lends its lane", id, s.lanes)
	}
}

// startReset runs the repository's worktree_reset in a claimed ticket's worktree in a goroutine of its own, so the
// pass goes on; the builder starts when it ends (resetsEnded). The goroutine has its own copy of the repository:
// the pass reads swairm.json again meanwhile.
func (s *supervisor) startReset(id, task string, lent bool) {
	s.resetting[id] = true
	s.e.say("RESETTING %s: worktree_reset runs in its worktree; its builder starts when it ends", id)
	r := *s.r
	go func() {
		s.resetDone <- resetEnd{id: id, task: r.resetWorktree(id) + "\n\n" + task, lent: lent}
	}()
}

// resetsEnded starts the builder of each claimed ticket whose worktree_reset has ended. wait: wait for every one
// still running (a restart: no ticket is left half started, and no reset runs on beside the next daemon's).
func (s *supervisor) resetsEnded(wait bool) bool {
	launched := false
	for len(s.resetting) > 0 {
		var x resetEnd
		if wait {
			x = <-s.resetDone
		} else {
			select {
			case x = <-s.resetDone:
			default:
				return launched
			}
		}
		delete(s.resetting, x.id)
		s.build(x.id, x.task, x.lent)
		launched = true
	}
	return launched
}

// pending reports whether anything is left for an agent to do (used by --until-idle).
func (s *supervisor) pending() bool {
	ts := s.r.all()
	idx := byID(ts)
	for _, t := range ts {
		if st := shown(t, idx); st == "ready" && time.Now().After(t.NotBefore) || st == InReview && waitsMerge(t, idx) == "" && s.lastReview != reviewKey(ts) {
			return true
		}
	}
	return s.coordNeeded()
}

// fill starts what is missing: builders up to the lane count, a reviewer, an answerer for each question to the
// conductor, a coordinator.
// Beside full lanes, a builder waiting on a ticket that has not landed lends its lane: the ticket it waits on, or
// a dep of it, starts in its place (decision 0048; wait.go's lentTo).
func (s *supervisor) fill() bool {
	launched := false
fill:
	for {
		lent := false
		if n := s.count("builder"); n >= s.lanes {
			ts := s.r.all()
			_, lenders := s.r.lentTo(ts)
			if n >= s.lanes+lenders {
				break fill
			}
			lent = true
		}
		var b bytes.Buffer
		if quitting.Load() {
			break // a restart is waiting: start nothing more (the next daemon carries on)
		}
		Run(&Env{Out: &b, Cwd: s.r.Main, As: "main", By: "swairm", holdStart: true, lent: lent, leave: s.leaving}, []string{"start", "--next"})
		// The card starts at the result line; a banner line may come before it.
		out, f := b.String(), []string(nil)
		for i, l := range strings.SplitAfter(out, "\n") {
			if w := strings.Fields(l); len(w) >= 2 && (w[0] == "STARTED" || w[0] == "RESUMING" || w[0] == "BOUNCED") {
				out, f = strings.Join(strings.SplitAfter(out, "\n")[i:], ""), w
				break
			}
		}
		if f == nil {
			break
		}
		id := strings.TrimSuffix(f[1], ":")
		task := "Your ticket is claimed and its worktree is ready: work only there. " +
			"Do not run swairm start again. This is its card:\n\n" + out
		launched = true
		if s.r.Cfg.WorktreeReset != "" {
			s.startReset(id, task, lent)
			continue
		}
		s.build(id, task, lent)
	}
	ts := s.r.all()
	if key := reviewKey(ts); key != "" && s.count("reviewer") == 0 && (key != s.lastReview || time.Since(s.reviewAt) > time.Duration(s.r.Cfg.ReviewEvery)*time.Minute) {
		s.lastReview, s.reviewAt = key, time.Now()
		s.launch("reviewer", "", s.r.Main, roleText("reviewer"), fmt.Sprintf("Review the queue now (swairm review), at most %d tickets, then end with one line.", s.r.Cfg.ReviewBatch), "reviewer")
		launched = true
	}
	if s.fillAnswerers() {
		launched = true
	}
	if s.count("conductor") == 0 && s.coordNeeded() {
		s.lastCoord = time.Now()
		s.launch("conductor", "", s.r.Main, coordPrompt, "Start your shift now.", "conductor")
		launched = true
	}
	return launched
}

const coordPrompt = `You are the swarm's coordinator for one short shift. A supervisor (swairm conduct) runs builders and
reviewers, so never start agents and never build tickets yourself. Your swairm commands act as the conductor.
1. swairm inbox: every message and open question for you, including the owner's. A question an answerer
   agent answers is marked so: leave it.
2. Deal with each. Answer what the repo, the tickets and their logs settle (swairm answer <n> "..."), so the asker
   can go on without asking again: the decision, and the file or command it needs. When a ticket's scope or check
   is what is wrong, change the ticket (swairm ticket set <id> scope=... or accept.<line>.run=...) and say so.
   Leave decisions only the owner can make (their defaults stand). Never agree to skip, weaken or narrow an
   acceptance line, and do not let a default that does so stand: make the line possible (widen the scope, add
   a ticket) or pass it on with swairm ask human. Split, rewrite or re-prioritise tickets that
   are on hold or keep failing (swairm ticket set / ticket new); make sure fix tickets are priority 1. Before
   a new ticket, swairm ticket search <words>: the work may have a ticket, landed or not.
3. swairm status once, and fix what is stuck that the supervisor cannot (unknown deps, a ticket that needs
   splitting). Say nothing about what needs no action.
Your last message is one line: what you answered and what you changed. You are restarted fresh whenever something
new comes up.`

// reviewKey names the tickets a reviewer can accept now: one that waits for its part's merge is not among them.
func reviewKey(ts []*Ticket) string {
	var ids []string
	idx := byID(ts)
	for _, t := range ts {
		if t.State == InReview && waitsMerge(t, idx) == "" {
			ids = append(ids, t.ID)
		}
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

// conductorAway: how long after its last swairm command a conductor session still counts as there, unless
// swairm.json's conductor_away says otherwise.
const conductorAway = 10 * time.Minute

// conductorSeen notes that a conductor session of its own (not a shift this daemon started) ran a command.
func (r *Repo) conductorSeen(who string) {
	if who != "conductor" || os.Getenv("SWAIRM_AGENT") != "" {
		return
	}
	f := r.p("conductor.seen")
	now := time.Now()
	if os.Chtimes(f, now, now) != nil {
		os.WriteFile(f, nil, 0o644)
	}
}

// conductorLive: a conductor session is waiting for questions now, or acted in the last ten minutes. Messages and
// questions are then its to handle: a coordinator shift beside it answers the same question a second time, and
// once gave the opposite answer. A session that goes quiet for ten minutes is covered by shifts again.
func (r *Repo) conductorLive() bool {
	var w waitRec
	if readJSON(r.p("waits", "conductor.json"), &w) == nil && !w.over() {
		return true
	}
	st, err := os.Stat(r.p("conductor.seen"))
	return err == nil && time.Since(st.ModTime()) < time.Duration(r.Cfg.ConductorAway)*time.Minute
}

// coordNeeded: unread messages for the conductor, or questions to it (or the owner) since its last shift, but not
// the questions an answerer takes, unless it was handed one since. Never while a conductor session is there.
func (s *supervisor) coordNeeded() bool {
	if s.r.conductorLive() {
		return false
	}
	if ms, _ := s.r.unread("conductor"); len(ms) > 0 {
		return true
	}
	for _, q := range s.r.openQuestions("conductor") {
		if !s.answererTakes(q) && (q.At.After(s.lastCoord) || s.handedOver[q.N].After(s.lastCoord)) {
			return true
		}
	}
	return false
}

func roleText(role string) string {
	b, _ := roleFS.ReadFile("roles/" + role + ".md")
	return strings.TrimSpace(string(b))
}

// launch starts an agent. role is its standing instructions, task what to do now. A Claude agent gets role (with
// agentRule and the hook rule) as an addition to its system prompt: there it outranks loose instructions from the
// machine, and it survives a compaction that summarises the first user message. Another agent command gets both
// as its prompt. An investigator gets one tool and no hook: it reads no messages and edits nothing. An answerer and
// an investigator get one fixed first message and fetch the task (task.go). A builder gets its instruction files
// at the end of its system prompt, and Claude Code is told to leave them out (instructions.go). nil: not started.
func (s *supervisor) launch(role, ticket, dir, system, task, as string) *Agent {
	n, _ := s.r.next("agent")
	name := fmt.Sprintf("%s-%d", role, n)
	if ticket != "" {
		name = fmt.Sprintf("%s-%s-%d", role, ticket, n)
	}
	a := &Agent{Name: name, Role: role, Ticket: ticket, Started: time.Now(), Exit: -1, Log: s.r.p("agents", name+".log"), Account: claudeAccount()}
	model, effort := s.r.Cfg.Models[role], ""
	if t, err := s.r.load(ticket); err == nil {
		model, effort = cmp.Or(t.Model, model), t.EffortLevel
	}
	who := as
	if who == "" {
		who = ticket
	}
	prompt, extra, hook := system+"\n\n"+task, []string(nil), ""
	tools, look := s.r.Cfg.AgentTools, role == "investigator"
	if role == "answerer" {
		tools = []string{"Bash", "Read"} // it looks and answers; it edits nothing
		if model == "" {
			model = "opus" // a question holds a builder up: the best answer the first time
		}
	}
	if isClaude(s.r.Cfg.Agent) {
		sys := agentRule + "\n\n" + system
		if look {
			sys, tools = system, []string{"Bash"}
			if model == "" {
				model = "sonnet" // a short, narrow look: not the model the builders need
			}
		}
		builds := role == "builder" && ticket != ""
		var files string
		var exclude []string
		if builds {
			files, exclude = builderInstructions(dir)
		}
		if who != "" && !look {
			sys += "\n\n" + hookRule
			extra, hook = []string{"--settings", hookSettings(dir, who, name, builds, exclude...)}, "1"
		} else {
			b, _ := json.Marshal(map[string]any{"env": agentShellEnv})
			extra = []string{"--settings", string(b)}
		}
		if files != "" {
			sys += "\n\n" + files // last: the same words for every builder, whatever its worktree
		}
		extra = append(extra, "--tools", strings.Join(tools, ","))
		if !s.r.Cfg.AgentMCP {
			extra = append(extra, "--strict-mcp-config")
		}
		prompt, extra = task, append(extra, "--append-system-prompt", sys)
		if effort != "" {
			extra = append(extra, "--effort", effort) // Claude Code's flag: another agent command is not given it
		}
		if fetchesTask(role) && os.WriteFile(s.r.taskFile(name), []byte(task), 0o644) == nil {
			prompt = taskPrompt // the same for every agent of the role, so its start is read from cache
		}
	}
	a.Model = model
	args := append([]string{"-p", prompt, "--output-format", "stream-json", "--verbose", "--permission-mode", "auto"}, extra...)
	if model != "" {
		args = append(args, "--model", model)
	}
	c := exec.Command(s.r.Cfg.Agent, args...)
	c.Dir = dir
	c.Env = append(append(os.Environ(), agentTimeoutEnv()...), "SWAIRM_AS="+as, "SWAIRM_AGENT="+name,
		"SWAIRM_HOOK="+hook,                                              // with the hook, its messages come through it, not at the top of a command (talk.go's hooked)
		"BASH_DEFAULT_TIMEOUT_MS=3600000",                                // one long wait instead of a turn every 9 minutes (waitMin)
		fmt.Sprintf("CLAUDE_CODE_AUTO_COMPACT_WINDOW=%d", compactWindow), // the agent command never shortens the conversation before swairm's limits act (limits.go)
		"PATH="+s.r.p("bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The agent writes its stream to its log file, never to a pipe: it outlives a daemon restart (a deploy),
	// and the next daemon adopts it.
	logf, err := os.OpenFile(a.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		s.e.say("ERROR %v", err)
		return nil
	}
	c.Stdout, c.Stderr = logf, logf
	if role == "builder" && ticket != "" {
		// From here the builder is its own record. Dropped before it starts, never after: a restart between would
		// leave a running builder whose ticket looks cut off, and a second builder would be put on it.
		s.r.unmarkStart(ticket)
	}
	detach(c)
	if err := c.Start(); err != nil {
		logf.Close()
		s.e.say("ERROR starting %s: %v (is %q installed?)", name, err, s.r.Cfg.Agent)
		s.pause()
		if ticket != "" {
			s.r.unclaim(ticket)
		}
		return nil
	}
	logf.Close() // the agent has its own copy
	a.Pid = c.Process.Pid
	x := &running{a: a, prior: -1, done: make(chan struct{})}
	s.agents[name] = x
	s.save(a)
	s.r.event("AGENT %s started", name)
	go func() {
		c.Wait()
		x.mu.Lock()
		a.Exit = c.ProcessState.ExitCode()
		x.mu.Unlock()
		close(x.done)
	}()
	return a
}

// readLog takes the agent's new stream-json lines: its model from the first, context size, tokens and turns from
// assistant turns, cost and result at the end.
func (x *running) readLog() {
	a := x.a
	f, err := os.Open(a.Log)
	if err != nil {
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.NewSectionReader(f, x.off, 1<<40))
	if err != nil || len(b) == 0 {
		return
	}
	end := bytes.LastIndexByte(b, '\n')
	if end < 0 {
		return
	}
	x.off += int64(end + 1)
	for _, line := range bytes.Split(b[:end], []byte("\n")) {
		var ev struct {
			Type    string              `json:"type"`
			Subtype string              `json:"subtype"`
			Model   string              `json:"model"`
			Cost    float64             `json:"total_cost_usd"`
			Result  string              `json:"result"`
			Usage   map[string]modelUse `json:"modelUsage"`
			Limit   struct {
				Status string `json:"status"`
				Resets int64  `json:"resetsAt"`
				Kind   string `json:"rateLimitType"`
			} `json:"rate_limit_info"`
			Message struct {
				ID    string `json:"id"`
				Usage struct {
					In     int `json:"input_tokens"`
					Out    int `json:"output_tokens"`
					Read   int `json:"cache_read_input_tokens"`
					Create int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "system":
			if ev.Subtype == "init" && ev.Model != "" {
				a.Model = ev.Model
			}
		case "assistant":
			u := ev.Message.Usage
			if ctx := u.In + u.Read + u.Create; ctx > 0 {
				a.Context = ctx
			}
			if x.msgTok == nil {
				x.msgTok = map[string]int{}
			}
			tok := priced(u.In, u.Out, u.Read, u.Create)
			a.Priced = true
			a.Tokens += tok - x.msgTok[ev.Message.ID]
			if ev.Message.ID != "" {
				x.msgTok[ev.Message.ID] = tok
			}
			a.Turns = len(x.msgTok)
		case "rate_limit_event":
			if l := ev.Limit; a.Name != "" && l.Resets > 0 && (l.Status == "rejected" || l.Status == "allowed_warning") { // not an old log read for its tokens
				at := time.Unix(l.Resets, 0)
				if l.Status == "rejected" {
					x.limit = at
				}
				noteLimit(a.Account, a.Started, l.Status == "rejected", at, l.Kind)
			}
		case "result":
			a.Cost, a.Result = ev.Cost, lastLines(ev.Result, 1)
			if at := limitFromResult(ev.Result); !at.IsZero() && a.Name != "" {
				x.limit = at
				noteLimit(a.Account, a.Started, true, at, "")
			}
			if w := windowOf(ev.Usage, a.Model); w > 0 {
				a.Window = w
			}
			for m, u := range ev.Usage {
				if x.wins == nil {
					x.wins = map[string]int{}
				}
				x.wins[m] = u.ContextWindow
			}
		}
	}
}

// priced counts a turn's tokens as what they cost in input tokens, so re-reading a long cached context each turn
// does not swamp the work done: output costs 5 times input, a cache write 1.25 times, a cache read a tenth.
func priced(in, out, read, create int) int { return in + 5*out + read/10 + create*5/4 }

// recount prices the tokens of ended agents recorded before tokens were priced, from their logs, once.
func (s *supervisor) recount() {
	for _, f := range listJSON(s.r.p("agents")) {
		var a Agent
		if readJSON(f, &a) != nil || a.Priced || a.Ended.IsZero() {
			continue
		}
		if _, err := os.Stat(a.Log); err != nil {
			continue
		}
		x := &running{a: &Agent{Log: a.Log}}
		x.readLog()
		a.Tokens, a.Priced = x.a.Tokens, true
		s.save(&a)
	}
}

// adopt takes over agents an earlier daemon started that are still recorded as running.
func (s *supervisor) adopt() {
	for _, f := range listJSON(s.r.p("agents")) {
		var a Agent
		if readJSON(f, &a) != nil || !a.Ended.IsZero() || a.Pid == 0 {
			continue
		}
		a.Tokens = 0 // its log is read again from the start
		s.agents[a.Name] = &running{a: &a, adopted: true, prior: -1, done: make(chan struct{})}
		s.e.say("ADOPTED %s (pid %d)", a.Name, a.Pid)
	}
}

func (s *supervisor) save(a *Agent) { writeJSON(s.r.p("agents", a.Name+".json"), a) }

// An agent that ends because the API cannot be reached failed through no fault of its ticket. On 2026-11-29 a
// seven-minute internet outage ended six agents at once; each ticket used one of its four tries and each death
// doubled the launch pause. Claude Code ends with "API Error: Can't reach the API server — check your internet
// or DNS (ENOTFOUND)"; the other markers are Node's codes for the same failure.
var offlineMarkers = []string{"Can't reach the API server", "ENOTFOUND", "EAI_AGAIN", "ECONNREFUSED", "ENETUNREACH", "EHOSTUNREACH"}

func offlineResult(result string) bool {
	if !strings.Contains(result, "API Error") {
		return false
	}
	for _, m := range offlineMarkers {
		if strings.Contains(result, m) {
			return true
		}
	}
	return false
}

// apiAddr is where online() checks the network: ANTHROPIC_BASE_URL's host if set, else Anthropic's API.
var apiAddr = func() string {
	if u, err := url.Parse(os.Getenv("ANTHROPIC_BASE_URL")); err == nil && u.Host != "" {
		if u.Port() != "" {
			return u.Host
		}
		if u.Scheme == "http" {
			return u.Host + ":80"
		}
		return u.Host + ":443"
	}
	return "api.anthropic.com:443"
}()

var netRetry = 30 * time.Second

// online is false while the network is down: after an agent ended offline, a TCP connection to the API (no
// request) is tried every netRetry until one succeeds.
func (s *supervisor) online() bool {
	if !s.netDown {
		return true
	}
	if time.Since(s.netTried) < netRetry {
		return false
	}
	s.netTried = time.Now()
	c, err := net.DialTimeout("tcp", apiAddr, 3*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	s.netDown = false
	s.e.say("ONLINE again: launching resumes")
	return true
}

func (s *supervisor) pause() {
	s.pauseUntil = time.Now().Add(s.pauseFor)
	s.e.say("PAUSED launching for %s", s.pauseFor)
	s.pauseFor = min(s.pauseFor*2, time.Hour)
}

// watch keeps running builders' heartbeats and enforces the context limit: a message first, then a stop.
func (s *supervisor) watch() {
	var procs *procTable
	var jobs map[string][]int
	if len(s.agents) > 0 && time.Since(s.lastUsage) >= usageEvery {
		s.lastUsage, procs, jobs = time.Now(), machineProcs(time.Time{}), s.r.jobRoots()
	}
	for _, x := range s.agents {
		x.mu.Lock()
		x.readLog()
		who := x.a.Ticket // the jobs it runs belong to its ticket, or to its role
		if who == "" {
			who = x.a.Role
		}
		if procs != nil {
			x.a.CtxS, x.a.TokS = keepLast(x.a.CtxS, x.a.Context), keepLast(x.a.TokS, x.a.Tokens)
		}
		roots := append([]int{x.a.Pid}, jobs[who]...)
		if cpu, mb, _, ok := procs.usage(roots...); ok {
			x.a.CPU, x.a.Mem = keepLast(x.a.CPU, cpu), keepLast(x.a.Mem, mb)
			if kb, on := procs.netTotal("agent:"+s.r.Name()+"/"+x.a.Name, roots...); on {
				x.a.Net = keepLast(x.a.Net, kb)
			}
		}
		s.watchOne(x)
		x.mu.Unlock()
	}
}

// tokensNote tells an agent that its context is large: every step re-reads it. A builder is pointed at follow-up
// tickets for what is left.
func tokensNote(a *Agent, lim ctxLimits) string {
	split := ""
	if a.Role == "builder" {
		split = " If much is left, file it as a follow-up (swairm ticket new --follow-up --title ... --brief ...; --takes a3 moves acceptance line a3 to it) and land the core."
	}
	return fmt.Sprintf("TOKENS: your context is %dk, a lot: every step re-reads all of it. Be token efficient: read only the lines you need and keep command output short.%s WRAP UP comes at %dk.", a.Context/1000, split, lim.Max/1000)
}

// keepLast adds a sample, keeping the last usageKeep.
func keepLast(s []int, v int) []int { return append(s, v)[max(0, len(s)+1-usageKeep):] }

func (s *supervisor) watchOne(x *running) {
	a := x.a
	{
		if a.Ticket != "" {
			s.r.touch(a.Ticket)
		}
		lim := s.limits(x)
		a.Max, a.Stop = lim.Max, lim.Stop
		who := a.Ticket
		if who == "" {
			who = a.Role
		}
		// Below its limit, an agent is told at every max_context that it carries a lot: a limit grown by hand-overs
		// is room to finish, not to read more.
		if every := s.r.Cfg.MaxContext; a.Context < lim.Max && a.Context >= every && a.Context/every > a.Reminded/every {
			a.Reminded = a.Context / every * every
			s.r.tell("swairm", who, tokensNote(a, lim))
			s.e.say("TOKENS %s at %dk", a.Name, a.Context/1000)
		}
		if a.Context >= lim.Max && !a.Warned {
			a.Warned = true
			s.r.tell("swairm", who, fmt.Sprintf("WRAP UP: your context is %dk. Finish this step, swairm save with a precise next step, and end now. A fresh agent carries on.", a.Context/1000))
			s.e.say("WRAP UP %s at %dk", a.Name, a.Context/1000)
			if why := lim.cutWhy(a.Model); why != "" {
				s.r.event("LIMIT %s was told to wrap up at %dk: %s", a.Name, a.Context/1000, why)
			}
		}
		if a.Context >= lim.Stop {
			s.e.say("STOPPING %s at %dk context", a.Name, a.Context/1000)
			stopPid(a.Pid)
			told := s.r.alertOnce("ctx-"+a.Name, a.Ticket, "Swarm stopped an agent", fmt.Sprintf("%s ignored WRAP UP and was stopped at %dk context%s", a.Name, a.Context/1000, onTicket(a)))
			if a.Ticket != "" && !a.Stopped {
				s.r.noteTold(a.Ticket, "stopped", fmt.Sprintf("%s went on past WRAP UP and was stopped at %dk context; a fresh builder carries on", a.Name, a.Context/1000), s.r.by(), told)
			}
			a.Stopped = true
		}
		if a.Role == "investigator" && time.Since(a.Started) > s.r.investigatorMax() {
			s.e.say("STOPPING %s: no answer in %s", a.Name, ago(s.r.investigatorMax()))
			stopPid(a.Pid)
			if a.About != "" && !a.Stopped {
				s.r.note(a.About, "stopped", fmt.Sprintf("%s, looking into it, gave no answer in %s and was stopped", a.Name, ago(s.r.investigatorMax())))
			}
			a.Stopped = true
		}
		if a.Role == "answerer" && time.Since(a.Started) > answererMax && !a.Stopped {
			s.e.say("STOPPING %s: still on %s after %s", a.Name, a.About, ago(answererMax))
			s.r.event("ANSWERER %s stopped after %s on %s", a.Name, ago(answererMax), a.About)
			stopPid(a.Pid)
			a.Stopped = true
		}
		if a.Ticket != "" {
			if x.prior < 0 { // the tokens its ticket's earlier agents used, read once
				x.prior = 0
				for _, o := range s.r.allAgents() {
					if o.Ticket == a.Ticket && o.Name != a.Name {
						x.prior += o.Tokens
						x.priorN++
					}
				}
			}
			if tw := lim.Tokens; x.prior+a.Tokens >= 2*tw {
				by := ""
				if x.priorN > 0 {
					by = fmt.Sprintf(" across %d agents (this one %.1fM)", x.priorN+1, float64(a.Tokens)/1e6)
				}
				s.r.alertOnce("tokens-"+a.Ticket, a.Ticket, "Swarm ticket needs a look", fmt.Sprintf("%s has used %.1fM tokens%s, over twice the %.1fM budget: is it going round in circles?", a.Ticket, float64(x.prior+a.Tokens)/1e6, by, float64(tw)/1e6))
			}
		}
		s.save(a)
	}
}

// reap records agents that ended and puts unfinished tickets back with a back-off.
func (s *supervisor) reap() {
	for name, x := range s.agents {
		ended := false
		select {
		case <-x.done:
			ended = true
		default:
		}
		x.mu.Lock()
		if !ended && x.adopted && !alive(x.a.Pid) {
			ended, x.a.Exit = true, -1
			x.readLog()
			if x.a.Result != "" { // it reported a result, so it finished normally
				x.a.Exit = 0
			}
		}
		if ended {
			x.readLog()
		}
		x.mu.Unlock()
		if !ended {
			continue
		}
		a := x.a
		a.Ended = time.Now()
		s.save(a)
		s.r.learnWindows(x.wins)
		s.r.learnWindows(map[string]int{a.Model: a.Window}) // under the name its stream gave, should the usage name it otherwise
		delete(s.agents, name)
		s.r.event("AGENT %s ended exit %d, %dk context, $%.2f", name, a.Exit, a.Context/1000, a.Cost)
		res := fmt.Sprintf("exit %d", a.Exit)
		if a.Stopped {
			res += ", stopped by swairm"
		}
		s.r.activity(span{Start: a.Started, End: a.Ended, Kind: "agent", Ticket: cmp.Or(a.Ticket, a.About), Who: name, What: a.Role,
			Result: res, Tokens: a.Tokens, Cost: a.Cost, Note: fmt.Sprintf("%dk context; %s", a.Context/1000, a.Result)})
		s.r.tokenEnded(a)
		s.e.say("ENDED %s exit %d %dk $%.2f %s", name, a.Exit, a.Context/1000, a.Cost, a.Result)
		offline := offlineResult(a.Result)
		limited := !x.limit.IsZero() && a.Exit != 0
		quick := a.Ended.Sub(a.Started) < time.Minute && a.Exit != 0
		if limited {
			// launching already waits for the reset (limited); the ticket loses no try
		} else if offline {
			if !s.netDown {
				s.e.say("OFFLINE the API cannot be reached: tickets go back without counting a try; launching waits for the network")
			}
			s.netDown, s.netTried = true, time.Now()
		} else if quick {
			s.pause() // most likely a usage limit or a broken agent command
		} else if a.Exit == 0 {
			s.pauseFor = time.Duration(s.r.Cfg.PauseMinutes) * time.Minute
		}
		if a.Role == "investigator" {
			s.investigated(a, offline || quick || limited)
		}
		if a.Role == "answerer" {
			s.answered(a, offline || quick || limited)
		}
		if a.Ticket == "" {
			continue
		}
		other := ""
		var aw []string
		if a.Role == "builder" {
			other = s.r.liveBuilder(a.Ticket, a.Name)
			aw = s.r.awaitsAtEnd(a.Ticket, a.Started, a.Ended)
		}
		s.r.update(a.Ticket, func(t *Ticket) error {
			t.Cost += a.Cost
			if t.State == Building && other != "" {
				// another builder still works on it: it stays building under that one, and no try is counted
			} else if t.State == Building && limited {
				t.State = Open // the plan's usage limit stopped it, not the ticket: it starts again at the reset
				t.dateWhy = fmt.Sprintf("%s hit the usage limit; no try is counted; it starts again after %s", a.Name, x.limit.Local().Format("Mon 15:04"))
			} else if t.State == Building && offline {
				t.State = Open // the network failed, not the ticket
				t.dateWhy = a.Name + " lost the network; no try is counted"
			} else if t.State == Building && len(aw) > 0 {
				// It ended waiting on other work (BLOCKED on a file or a ticket): a new builder would only wait again in
				// a lane, so the ticket starts once what it waited on holds (awaitsOn). Not the ticket's failure: no try.
				t.State, t.Awaits = Open, &Awaiting{Conds: aw, Since: time.Now()}
				t.dateWhy = fmt.Sprintf("%s ended waiting on %s; no try is counted; it starts again once that holds", a.Name, strings.Join(aw, " or "))
			} else if t.State == Building {
				t.State = Open
				t.dateWhy = fmt.Sprintf("%s ended without finishing (%dk context): %s", a.Name, a.Context/1000, cmp.Or(a.Result, fmt.Sprintf("exit %d", a.Exit)))
				t.Attempts++
				t.NotBefore = time.Now().Add(min(time.Duration(1<<min(t.Attempts, 6))*time.Minute, time.Hour))
				if t.Attempts >= s.r.Cfg.MaxTries {
					t.State = Hold
					t.HoldReason = fmt.Sprintf("%d agents stopped without finishing it: split or rewrite it. Last: %s", t.Attempts, oneLine(a.Result, 200))
				}
				if a.Role == "builder" && a.Warned && t.State == Open {
					// A hand-over at the context limit is the same work going on, not a failed try: no back-off, and until
					// the next builder starts the ticket keeps its files and starts first (work.go's handedOver).
					t.NotBefore, t.HandedOver = time.Time{}, time.Now()
					t.HandOvers++ // the next builder gets handover_grow times the room (limits.go)
					t.dateWhy = fmt.Sprintf("%s ended without finishing (%dk context) and handed over: the ticket keeps its files and starts first. %s", a.Name, a.Context/1000, cmp.Or(a.Result, fmt.Sprintf("exit %d", a.Exit)))
				}
			} else {
				t.Attempts = 0
			}
			return nil
		})
		if t, _ := s.r.load(a.Ticket); t != nil && t.State == Hold && t.Attempts >= s.r.Cfg.MaxTries {
			s.r.send("swairm", "conductor", fmt.Sprintf("HOLD %s: %d agents stopped without finishing it. Split or rewrite it. Last: %s", t.ID, t.Attempts, a.Result))
		}
		if other != "" {
			s.r.event("AGENT %s ended; %s still builds %s, which stays building", a.Name, other, a.Ticket)
		}
		if t, _ := s.r.load(a.Ticket); t != nil && t.State == Open && !handedOver(t) {
			s.r.releaseLocks(a.Ticket)
		}
	}
}

// runningAgents lists live agents for status and the board.
func (r *Repo) runningAgents() []Agent {
	var out []Agent
	for _, a := range r.allAgents() {
		if a.live() {
			out = append(out, a)
		}
	}
	return out
}

// conductHere: a foreground supervisor (conduct --here) is alive; a killed one's leftover file is removed.
func (r *Repo) conductHere() bool {
	var c struct {
		Pid int `json:"pid"`
	}
	if readJSON(r.p("conduct.json"), &c) != nil {
		return false
	}
	if c.Pid > 0 && alive(c.Pid) {
		return true
	}
	os.Remove(r.p("conduct.json"))
	return false
}

func onTicket(a *Agent) string {
	if a.Ticket == "" {
		return ""
	}
	return " on " + a.Ticket
}

// alertOnce tells the human once per key (a file under alerts/ marks it sent), in the thread of id, a ticket or ""
// for none, and adds it to the events log. It is whether Herald told them (notify).
func (r *Repo) alertOnce(key, id, title, message string) bool {
	os.MkdirAll(r.p("alerts"), 0o755)
	f, err := os.OpenFile(r.p("alerts", key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return false
	}
	f.Close()
	r.event("ALERT %s", message)
	return r.notify("alert", id, title, message)
}
