package app

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Health checks of swairm.json (decision 0059): a file that reads fine can still do nothing. They use only what
// swairm already records (gate state and log, the activity log, job records, kept failed check runs); none adds
// recording. Durations here are evidence for a suggestion, never a failure.

func init() {
	healthChecks = append(healthChecks,
		healthCheck{"commands", checkCommands},
		healthCheck{"gate", checkGateStale},
		healthCheck{"rerun", checkRerun},
		healthCheck{"heavy", checkHeavy},
		healthCheck{"areas", checkAreas},
		healthCheck{"env", checkEnvPath},
		healthCheck{"flaky", checkFlaky},
	)
}

const (
	healthWindow   = 30 * 24 * time.Hour // how far back a check looks at what ran
	healthStale    = 48 * time.Hour      // a gate not run this long while tickets landed is not being run
	healthSlow     = 5 * time.Minute     // a check or job this long is a candidate for a heavy slot
	healthReadMax  = 8 << 20             // a check reads at most this much of the end of a log
	healthResetRun = 3                   // worktree_reset failing this many runs in a row
)

// healthTail is the end of a file, at most max bytes ("" when it cannot be read).
func healthTail(path string, max int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > max {
		f.Seek(st.Size()-max, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	return string(b)
}

// actRow is a row of the activity log.
type actRow struct {
	Start, End                     time.Time
	Secs                           float64
	Kind, Ticket, Who, What, Class string // Class is the result column
	Note                           string
}

// healthActivity is the activity log's rows that ended since the given time, oldest first.
func healthActivity(r *Repo, since time.Time) []actRow {
	s := healthTail(r.p("activity.csv"), healthReadMax)
	cr := csv.NewReader(strings.NewReader(s))
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	var out []actRow
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) < 8 || rec[0] == "start" {
			continue
		}
		start, e1 := time.Parse(time.RFC3339, rec[0])
		end, e2 := time.Parse(time.RFC3339, rec[1])
		if e1 != nil || e2 != nil || end.Before(since) {
			continue
		}
		row := actRow{Start: start, End: end, Kind: rec[3], Ticket: rec[4], Who: rec[5], What: rec[6], Class: rec[7]}
		fmt.Sscan(rec[2], &row.Secs)
		if len(rec) > 10 {
			row.Note = rec[10]
		}
		out = append(out, row)
	}
	return out
}

// shellBuiltins are words a shell runs itself, so they are on no PATH.
var shellBuiltins = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`. : [ [[ alias bg bind break builtin caller cd command compgen complete continue declare
		dirs disown echo enable eval exec exit export false fc fg getopts hash help history if for while until case select
		function then else elif fi do done in jobs kill let local logout mapfile popd printf pushd pwd read readarray
		readonly return set shift shopt source suspend test time times trap true type typeset ulimit umask unalias unset
		wait { } ! ((`) {
		shellBuiltins[w] = true
	}
}

// firstWord is the first word of a shell command's first command, past any cd, VAR=value and exec.
func firstWord(cmd string) string {
	parts := gateParts(cmd)
	if len(parts) == 0 {
		return ""
	}
	for _, w := range strings.Fields(parts[0]) {
		if i := strings.Index(w, "="); i > 0 && !strings.ContainsAny(w[:i], "/$\"'") {
			continue
		}
		if w == "exec" || w == "!" || w == "time" {
			continue
		}
		return w
	}
	return ""
}

// checkPath is the PATH a check gets: env's, else the caller's (checks pass PATH through).
func (r *Repo) checkPath() string {
	if p, ok := r.Cfg.Env["PATH"]; ok {
		return p
	}
	return os.Getenv("PATH")
}

// commandFound is what a shell does with a command word: a word with a slash is a path (relative to the repository),
// any other is looked up in PATH. A word the shell would expand first ($x, ~, quotes) cannot be judged: found.
func (r *Repo) commandFound(w string) bool {
	if w == "" || shellBuiltins[w] || strings.ContainsAny(w, "$`~\"'\\()") || strings.HasPrefix(w, "{") {
		return true
	}
	if strings.Contains(w, "/") {
		p := w
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.Main, p)
		}
		_, err := os.Stat(p)
		return err == nil
	}
	for _, d := range filepath.SplitList(r.checkPath()) {
		if d == "" {
			d = "."
		}
		if !filepath.IsAbs(d) {
			d = filepath.Join(r.Main, d)
		}
		if st, err := os.Stat(filepath.Join(d, w)); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// checkCommands: no gate, or a command swairm runs that is not there, so it fails every time it runs.
func checkCommands(r *Repo) []Finding {
	var out []Finding
	if r.Cfg.Gate == "" {
		out = append(out, Finding{ID: "no-gate",
			Message: "swairm.json has no gate, so nothing runs the full tests on " + r.Cfg.Base,
			Fix:     `swairm config gate="<the command that runs all of this repository's tests>"`})
	}
	for _, c := range []struct{ key, word string }{
		{"gate", firstWord(r.Cfg.Gate)}, {"worktree_reset", firstWord(r.Cfg.WorktreeReset)},
		{"know_cmd", firstWord(r.Cfg.Know)}, {"agent", strings.TrimSpace(r.Cfg.Agent)},
	} {
		if c.word == "" || r.commandFound(c.word) {
			continue
		}
		out = append(out, Finding{ID: c.key,
			Message: fmt.Sprintf("%s starts with %q, which is not on the PATH checks get (%s) nor a file in the repository, so it fails every time", c.key, c.word, orDash(r.checkPath())),
			Fix:     fmt.Sprintf("install %s, or add its directory: swairm config env.PATH=<its directory>:/usr/bin:/bin, or correct the command: swairm config %s=<command>", c.word, c.key)})
	}
	return out
}

// checkGateStale: the base branch is not there, or the gate has not run for days though tickets landed.
func checkGateStale(r *Repo) []Finding {
	var out []Finding
	if rev(r.Main, "refs/heads/"+r.Cfg.Base) == "" {
		out = append(out, Finding{ID: "base",
			Message: fmt.Sprintf("the base branch %q does not exist, so tickets cannot land", r.Cfg.Base),
			Fix:     "swairm config base=<the branch tickets land on>, or git -C " + shq(r.Main) + " branch " + shq(r.Cfg.Base)})
	}
	g := r.gateState()
	m := r.gateMode()
	if r.Cfg.Gate == "" || len(g.Since) == 0 || m.Mode == "manual" || g.Running() || m.Mode == "every" && len(g.Since) < m.Every {
		return out
	}
	from := g.Ran
	if from.IsZero() { // never run: from the oldest landing since
		for _, id := range g.Since {
			if t, err := r.load(id); err == nil && !t.LandedAt.IsZero() && (from.IsZero() || t.LandedAt.Before(from)) {
				from = t.LandedAt
			}
		}
	}
	if from.IsZero() || time.Since(from) < healthStale {
		return out
	}
	out = append(out, Finding{ID: "stale",
		Message: fmt.Sprintf("the gate has not run for %s though %d ticket(s) landed since (gate_mode %s), so the daemon is not running it", ago(time.Since(from)), len(g.Since), m.Mode),
		Fix:     "swairm gate runs it now; then check the daemon is running (swairm doctor --fix starts it)"})
	return out
}

// checkRerun: a gate_rerun rule that cannot work, or none that fits the last red gate's log.
func checkRerun(r *Repo) []Finding {
	var out []Finding
	names := make([]string, 0, len(r.Cfg.GateRerun))
	for n := range r.Cfg.GateRerun {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rule := r.Cfg.GateRerun[n]
		why := ""
		switch re, err := regexp.Compile(rule.Match); {
		case rule.plain:
			why = "is a plain command: it needs a match and a run"
		case rule.Match == "":
			why = "has no match"
		case err != nil:
			why = "has a match that does not compile (" + oneLine(err.Error(), 100) + ")"
		case re.NumSubexp() != 1:
			why = fmt.Sprintf("has a match with %d groups, it needs exactly one (the test's name)", re.NumSubexp())
		case !strings.Contains(rule.Run, "{tests}"):
			why = "has a run without {tests}"
		}
		if why != "" {
			out = append(out, Finding{ID: "rule-" + n,
				Message: fmt.Sprintf("gate_rerun rule %q %s, so it is never used and a red gate's fix ticket reruns the full gate", n, why),
				Fix:     fmt.Sprintf(`swairm config 'gate_rerun.%s={"run":"<runner> {tests}","match":"<pattern with one group>"}'`, n)})
		}
	}
	if g := r.gateState(); g.State == "red" {
		log := healthTail(r.p("gate.log"), healthReadMax)
		if log != "" && len(failedTestsByRule(r.Cfg.GateRerun, log)) == 0 {
			eg := ""
			for _, l := range lines(ansiRe.ReplaceAllString(log, "")) {
				if strings.Contains(strings.ToLower(l), "fail") {
					eg = fmt.Sprintf(" (a line like %q)", clip(strings.TrimSpace(l), 80))
					break
				}
			}
			out = append(out, Finding{ID: "unmatched",
				Message: fmt.Sprintf("no gate_rerun rule matches a line of the last red gate's log%s, so its fix tickets rerun the full gate", eg),
				Fix:     `swairm config 'gate_rerun.<name>={"run":"<runner> {tests}","match":"<pattern with one group>"}'`})
		}
	}
	return out
}

// jobCommand is the shell command of a job started by swairm run: "" for the swarm's own jobs.
func jobCommand(j Job) string {
	if len(j.Argv) == 3 && j.Argv[0] == "bash" && j.Argv[1] == "-c" {
		return j.Argv[2]
	}
	return ""
}

// healthJobs are the `swairm run` jobs that ended in the window (a daemon job is not a candidate to be heavy).
func healthJobs(r *Repo, since time.Time) []Job {
	var out []Job
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && jobCommand(j) != "" && (j.Started.After(since) || j.Ended.After(since)) {
			out = append(out, j)
		}
	}
	return out
}

// isHeavyRun says whether a command is heavy by the repository's words.
func isHeavyRun(cfg Config, cmd string) bool {
	return checksHeavy(cfg, Checks{{Run: cmd}})
}

// checkHeavy: a heavy_checks word that matches nothing that ran, and a long check or job that no word makes heavy.
func checkHeavy(r *Repo) []Finding {
	since := time.Now().Add(-healthWindow)
	rows := healthActivity(r, since)
	jobs := healthJobs(r, since)
	var cmds []string
	if r.Cfg.Gate != "" {
		cmds = append(cmds, r.Cfg.Gate)
	}
	ran := 0
	for _, a := range rows {
		if a.Kind == "check" && a.Note != "" {
			cmds, ran = append(cmds, a.Note), ran+1
		}
	}
	for _, j := range jobs {
		cmds, ran = append(cmds, jobCommand(j)), ran+1
	}
	var out []Finding
	if ran > 0 {
		for _, w := range r.Cfg.HeavyChecks {
			if w == "" || w == heavyMarker {
				continue
			}
			used := false
			for _, c := range cmds {
				if strings.Contains(c, w) {
					used = true
					break
				}
			}
			if !used {
				out = append(out, Finding{ID: "unused-" + w, Severity: "info",
					Message: fmt.Sprintf("heavy_checks has %q, which is in no check, gate or job command of the last 30 days, so it makes nothing wait for a heavy slot", w),
					Fix:     "remove it: swairm config heavy_checks=<the other words>"})
			}
		}
	}
	type slow struct {
		secs float64
		what string
	}
	long := map[string]slow{}
	note := func(cmd string, secs float64, what string) {
		if secs < healthSlow.Seconds() || isHeavyRun(r.Cfg, cmd) {
			return
		}
		w := firstWord(cmd)
		if w == "" || shellBuiltins[w] {
			return
		}
		if s, ok := long[w]; !ok || secs > s.secs {
			long[w] = slow{secs, what}
		}
	}
	for _, a := range rows {
		if a.Kind == "check" && a.Note != "" {
			note(a.Note, a.Secs, fmt.Sprintf("check %s of %s", a.What, a.Ticket))
		}
	}
	for _, j := range jobs {
		if j.Type == jobDaemon || j.Ended.IsZero() || j.Heavy || j.Name == "gate" {
			continue
		}
		from := j.Ran
		if from.IsZero() {
			from = j.Started
		}
		note(jobCommand(j), j.Ended.Sub(from).Seconds(), "job "+j.Name)
	}
	words := make([]string, 0, len(long))
	for w := range long {
		words = append(words, w)
	}
	sort.Strings(words)
	for _, w := range words {
		s := long[w]
		out = append(out, Finding{ID: "slow-" + w, Severity: "info",
			Message: fmt.Sprintf("%s ran %s and matched no heavy_checks word, so it ran beside other heavy work", s.what, ago(time.Duration(s.secs)*time.Second)),
			Fix:     fmt.Sprintf("swairm config heavy_checks=%s", strings.Join(append(append([]string{}, r.Cfg.HeavyChecks...), w), ","))})
	}
	return out
}

// checkAreas: an area glob that matches no tracked file tags nothing.
func checkAreas(r *Repo) []Finding {
	if len(r.Cfg.Areas) == 0 {
		return nil
	}
	files := lines(mustGit(r.Main, "ls-files"))
	names := make([]string, 0, len(r.Cfg.Areas))
	for n := range r.Cfg.Areas {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Finding
	for _, n := range names {
		for _, g := range r.Cfg.Areas[n] {
			hit := false
			for _, f := range files {
				if match(g, f) {
					hit = true
					break
				}
			}
			if !hit {
				out = append(out, Finding{ID: n + ":" + g,
					Message: fmt.Sprintf("the glob %q of area %q matches no tracked file, so it tags no ticket", g, n),
					Fix:     fmt.Sprintf("correct or remove it: swairm config 'areas.%s=<globs>'", n)})
			}
		}
	}
	return out
}

var notFoundRe = regexp.MustCompile(`(\S+): command not found|'?(\S+?)'? is not recognized as an internal or external command`)

// notFound is the command a log says the shell could not find, "" when it says none.
func notFound(s string) string {
	if m := notFoundRe.FindStringSubmatch(s); m != nil {
		return m[1] + m[2]
	}
	return ""
}

// checkEnvPath: worktree_reset that keeps failing, and "command not found" in a gate log or failed check while
// env sets no PATH (the daemon's own PATH is short).
func checkEnvPath(r *Repo) []Finding {
	var out []Finding
	if r.Cfg.WorktreeReset != "" {
		var last []actRow
		for _, a := range healthActivity(r, time.Time{}) {
			if a.Kind == "reset" {
				last = append(last, a)
			}
		}
		if n := len(last); n >= healthResetRun {
			bad := true
			for _, a := range last[n-healthResetRun:] {
				bad = bad && a.Class != "exit 0"
			}
			if bad {
				a := last[n-1]
				out = append(out, Finding{ID: "reset-failed",
					Message: fmt.Sprintf("worktree_reset failed on its last %d runs (the last for %s, log %s), so builders start in worktrees its setup did not finish", healthResetRun, a.Ticket, r.p("runs", a.Ticket, "reset.log")),
					Fix:     "read that log and correct the command: swairm config worktree_reset=<command> (worktree_reset= stops it)"})
			}
		}
	}
	if _, ok := r.Cfg.Env["PATH"]; ok {
		return out
	}
	where, cmd := "", notFound(healthTail(r.p("gate.log"), healthReadMax))
	if cmd != "" {
		where = "the gate log"
	}
	if cmd == "" {
		for _, t := range r.all() {
			for _, run := range t.CheckFails {
				for _, f := range run.Failed {
					if cmd = notFound(f.Tail); cmd != "" {
						where = "a failed check of " + t.ID
						break
					}
				}
				if cmd != "" {
					break
				}
			}
			if cmd != "" {
				break
			}
		}
	}
	if cmd != "" {
		out = append(out, Finding{ID: "path",
			Message: fmt.Sprintf("%s says %q was not found, and swairm.json env sets no PATH (checks get the daemon's short one: %s)", where, cmd, orDash(os.Getenv("PATH"))),
			Fix:     "swairm config env.PATH=<the directory holding " + cmd + ">:/usr/bin:/bin"})
	}
	return out
}

var fixRe = regexp.MustCompile(`fix (\S+)`)

// checkFlaky: the gate went red then green with no landing between, so a test is flaky. The red log is gone by
// then; the fix ticket the red run filed holds the failed tests.
func checkFlaky(r *Repo) []Finding {
	rows := healthActivity(r, time.Now().Add(-healthWindow))
	var gates []actRow
	for _, a := range rows {
		if a.Kind == "gate" {
			gates = append(gates, a)
		}
	}
	var landed []time.Time
	for _, t := range r.all() {
		if t.State == Landed && !t.LandedAt.IsZero() {
			landed = append(landed, t.LandedAt)
		}
	}
	var out []Finding
	for i := 1; i < len(gates); i++ {
		red, green := gates[i-1], gates[i]
		if !strings.HasPrefix(red.Class, "red") || green.Class != "green" {
			continue
		}
		between := false
		for _, at := range landed {
			if at.After(red.End) && at.Before(green.Start) {
				between = true
			}
		}
		if between {
			continue
		}
		names := "its failed tests were not recorded"
		if m := fixRe.FindStringSubmatch(red.Class); m != nil {
			if ts := r.fixTests(m[1]); len(ts) > 0 {
				names = "failed: " + strings.Join(ts, ", ")
			}
		}
		out = append(out, Finding{ID: red.What, Severity: "info",
			Message: fmt.Sprintf("the gate went red then green at %s with no ticket landed between (%s), so a test is flaky", red.What, clip(names, 300)),
			Fix:     "find and fix the flaky test, or make the gate retry it; the fix ticket of that red run holds the log"})
	}
	return out
}

// fixTests are the tests a red gate's fix ticket names: found by the gate_rerun rules in the log end its brief
// holds, else in its checks' commands.
func (r *Repo) fixTests(id string) []string {
	t, err := r.load(id)
	if err != nil {
		return nil
	}
	var tests []string
	for _, f := range failedTestsByRule(r.Cfg.GateRerun, t.Brief) {
		tests = append(tests, f.Tests...)
	}
	if len(tests) == 0 {
		quoted := regexp.MustCompile(`'((?:[^']|'\\'')*)'`)
		for _, c := range t.Accept {
			for _, rule := range r.Cfg.GateRerun {
				pre, post, ok := strings.Cut(rule.Run, "{tests}")
				if !ok || !strings.HasPrefix(c.Run, pre) || !strings.HasSuffix(c.Run, post) {
					continue
				}
				mid := strings.TrimSuffix(strings.TrimPrefix(c.Run, pre), post)
				for _, m := range quoted.FindAllStringSubmatch(mid, -1) {
					tests = append(tests, strings.ReplaceAll(m[1], `'\''`, "'"))
				}
			}
		}
	}
	return tests
}
