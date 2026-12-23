package app

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// The health check (decision 0059): plain Go checks of how a repository is set up for swairm, no agent and no
// tokens. They only report: none edits the repository's own files. Each finding says the exact command or edit
// that fixes it. swairm doctor runs them and prints them; the daemon runs them for every repository when the last
// run is a day old and after each gate run, keeps the findings in health.json and tells the owner of new ones.
// A check lives in its own file and joins the registry from an init() there; health.go is not edited for it.

// Finding is one thing a check found. Its ID is the check's name and a subject ("unknown-key:shraed"), so an
// ignore and "new" hold from one run to the next.
type Finding struct {
	ID       string    `json:"id"`
	Severity string    `json:"severity"` // warn or info
	Message  string    `json:"message"`
	Fix      string    `json:"fix"`            // the exact command or edit that fixes it
	First    time.Time `json:"first"`          // when it was first seen, in an unbroken run of runs
	Repo     string    `json:"repo,omitempty"` // whose it is: set only on the board's All projects
}

// healthCheck is one check: name prefixes its findings' ids; run returns findings whose ID is only the subject.
type healthCheck struct {
	name string
	run  func(r *Repo) []Finding
}

// healthChecks are every check, in the order doctor prints them. A check in another file appends itself in init().
var healthChecks = []healthCheck{
	{"unknown-key", checkUnknownKeys},
	{"main-changed", checkMainChanged},
}

const (
	healthEvery   = 24 * time.Hour
	healthMax     = 20      // findings one check reports, then one "and N more"
	healthHead    = 2 << 10 // a check reads at most this much of a file
	healthMaxFile = 1 << 20 // and skips a file larger than this
)

// HealthState is health.json: the last run, what it found, and what the owner ignores.
type HealthState struct {
	Ran      time.Time `json:"ran,omitzero"`
	Findings []Finding `json:"findings,omitempty"`
	Ignored  []string  `json:"ignored,omitempty"`
}

func (r *Repo) healthState() HealthState {
	var h HealthState
	_ = readJSON(r.p("health.json"), &h)
	return h
}

func (r *Repo) healthUpdate(fn func(h *HealthState)) HealthState {
	var h HealthState
	withLock(r.p("health.lock"), func() error {
		h = r.healthState()
		fn(&h)
		return writeJSON(r.p("health.json"), h)
	})
	return h
}

// healthFileHead is the start of a file for a check: at most healthHead bytes, and false for a file that is missing,
// unreadable or larger than healthMaxFile.
func healthFileHead(path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > healthMaxFile {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, healthHead))
	return string(b), true
}

// runChecks runs every check: ids prefixed with the check's name, at most healthMax findings each, and a check that
// fails (panics) is one info finding, never a failed run.
func runChecks(r *Repo, checks []healthCheck) []Finding {
	var out []Finding
	for _, c := range checks {
		fs, err := func() (fs []Finding, err error) {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("%v", p)
				}
			}()
			return c.run(r), nil
		}()
		if err != nil {
			out = append(out, Finding{ID: c.name + ":error", Severity: "info",
				Message: "the " + c.name + " check could not run: " + oneLine(err.Error(), 200),
				Fix:     "nothing in the repository: report it with this line"})
			continue
		}
		for i, f := range fs {
			if i == healthMax {
				out = append(out, Finding{ID: c.name + ":more", Severity: "info",
					Message: fmt.Sprintf("and %d more %s findings", len(fs)-healthMax, c.name),
					Fix:     "fix the ones above, and the next run shows the rest"})
				break
			}
			if f.ID = c.name + ":" + f.ID; strings.HasSuffix(f.ID, ":") {
				f.ID = c.name
			}
			f.Severity = cmp.Or(f.Severity, "warn")
			out = append(out, f)
		}
	}
	return out
}

// runHealth runs the checks and keeps what they found; told: the owner is notified of new findings. It returns the
// findings the owner does not ignore, and those of them the previous run did not have.
func (r *Repo) runHealth(told bool) (shown, fresh []Finding) {
	now := time.Now()
	found := runChecks(r, healthChecks)
	h := r.healthUpdate(func(h *HealthState) {
		before := map[string]Finding{}
		for _, f := range h.Findings {
			before[f.ID] = f
		}
		for i, f := range found {
			if b, ok := before[f.ID]; ok {
				found[i].First = b.First
			} else {
				found[i].First = now
				if !slices.Contains(h.Ignored, f.ID) {
					fresh = append(fresh, found[i])
				}
			}
		}
		h.Ran, h.Findings = now, found
	})
	for _, f := range h.Findings {
		if !slices.Contains(h.Ignored, f.ID) {
			shown = append(shown, f)
		}
	}
	if told && len(fresh) > 0 {
		r.notify("health", "", fmt.Sprintf("Swarm: %d new health finding(s)", len(fresh)), fresh[0].line())
	}
	return shown, fresh
}

// line is a finding as doctor prints it, without the HEALTH and id.
func (f Finding) line() string { return f.Message + ". fix: " + f.Fix }

// healthDue says whether the daemon runs the checks: a day after the last run, or after a gate run since.
func healthDue(h HealthState, gateRan, now time.Time) bool {
	return now.Sub(h.Ran) >= healthEvery || gateRan.After(h.Ran)
}

// healthPass is the daemon's: for each registered repository whose run is due, a run that tells the owner of new
// findings.
func healthPass(now time.Time) {
	for dir := range registeredRepos() {
		if awayDir(dir) { // built on another machine, which checks it
			continue
		}
		if r, err := openRepoQuiet(dir); err == nil && healthDue(r.healthState(), r.gateState().Ran, now) {
			r.runHealth(true)
		}
	}
}

// healthLoop runs healthPass once a minute until stop is closed.
func healthLoop(stop chan struct{}) {
	for {
		healthPass(time.Now())
		select {
		case <-stop:
			return
		case <-time.After(time.Minute):
		}
		if quitting.Load() {
			return
		}
	}
}

// doctorHealth is doctor's part: --ignore <id> and --ignored, or else a run whose findings it prints. The owner's own
// run tells nobody (they are reading it); an agent's (SWAIRM_AGENT is set) tells the owner, who is not.
func doctorHealth(e *Env, r *Repo, args []string) {
	switch {
	case len(args) == 2 && args[0] == "--ignore":
		r.healthUpdate(func(h *HealthState) {
			if !slices.Contains(h.Ignored, args[1]) {
				h.Ignored = append(h.Ignored, args[1])
			}
		})
		e.say("IGNORED %s: doctor and notifications leave it out (swairm doctor --ignored lists them)", args[1])
	case len(args) == 1 && args[0] == "--ignored":
		ig := r.healthState().Ignored
		sort.Strings(ig)
		for _, id := range ig {
			e.say("IGNORED %s", id)
		}
		if len(ig) == 0 {
			e.say("NONE ignored")
		}
	default:
		shown, _ := r.runHealth(os.Getenv("SWAIRM_AGENT") != "")
		for _, f := range shown {
			e.say("HEALTH %s %s", f.ID, f.line())
		}
	}
}

// checkUnknownKeys: a key in swairm.json that swairm does not know does nothing, so a typo goes unseen. A machine
// setting written there is ignored too.
func checkUnknownKeys(r *Repo) []Finding {
	raw, err := rawConfig(repoConfigFile(r))
	if err != nil {
		return nil
	}
	known := map[string]setting{}
	var names []string
	for _, s := range settings() {
		known[s.key] = s
		if !s.machine {
			names = append(names, s.key)
		}
	}
	var keys []string
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Finding
	for _, k := range keys {
		s, ok := known[k]
		switch {
		case !ok:
			near := nearest(k, names)
			out = append(out, Finding{ID: k,
				Message: fmt.Sprintf("swairm.json has %q, which swairm does not know, so it does nothing (nearest known: %s)", k, near),
				Fix:     fmt.Sprintf("in swairm.json rename %q to %q, or remove it", k, near)})
		case s.machine:
			out = append(out, Finding{ID: k,
				Message: fmt.Sprintf("swairm.json has %q, a machine setting, so it does nothing there", k),
				Fix:     fmt.Sprintf("remove %q from swairm.json, then swairm config %s=<value>", k, k)})
		}
	}
	return out
}

// nearest is the name closest to k by edit distance (the first of equals).
func nearest(k string, names []string) string {
	best, bd := "", -1
	for _, n := range names {
		if d := editDistance(k, n); bd < 0 || d < bd {
			best, bd = n, d
		}
	}
	return best
}

// editDistance counts the inserts, deletes, changes and swaps of two neighbours that turn a into b.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			c := 1
			if x[i-1] == y[j-1] {
				c = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+c)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}

// checkMainChanged: changed files in the main checkout on the base stop a landing that touches them.
func checkMainChanged(r *Repo) []Finding {
	if mustGit(r.Main, "symbolic-ref", "--quiet", "--short", "HEAD") != r.Cfg.Base {
		return nil
	}
	d := lines(mustGit(r.Main, "status", "--porcelain", "--untracked-files=no"))
	if len(d) == 0 {
		return nil
	}
	return []Finding{{ID: r.Cfg.Base,
		Message: fmt.Sprintf("the main checkout has %d changed file(s) on %s; landings stop if they touch the same files", len(d), r.Cfg.Base),
		Fix:     fmt.Sprintf("commit them, or move them aside: git -C %s stash", shq(r.Main))}}
}
