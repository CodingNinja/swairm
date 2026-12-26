package app

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A merge ticket merges a line, a commit that left the base some time ago and went its own way, into the base
// (decision 0097): Ticket.Merges is the line's tip. It is built like any ticket, except that its worktree starts
// with the merge begun, it owns no file (holding), it is never rebased (ontoBase merges a base that moved in), and it
// lands as one commit with two parents, the base and the line. A merge without conflicts needs no agent: the
// supervisor lands it with a job (landMerge).

// mergeAsk is what a merge ticket is filed from.
type mergeAsk struct {
	Line   string    // the commit to merge: the line's tip
	Fork   string    // the base's commit the line left at; "": worked out
	From   string    // where the line was built
	What   string    // what was built there
	Theirs []*Ticket // the tickets that landed on the line
}

const (
	mergeType   = "merge"
	mergerModel = "fable" // agent_models.merger's default: resolving needs both sides understood
	briefShown  = 40      // tickets of a side, and files, a merge ticket's brief names
	filesShown  = 20      // conflicts its card names
)

// fileMerge files the ticket that merges a line into the base.
func (r *Repo) fileMerge(m mergeAsk) (*Ticket, error) {
	line := rev(r.Main, m.Line+"^{commit}")
	if m.Line == "" || line == "" {
		return nil, fmt.Errorf("no commit %q to merge into %s", m.Line, r.Cfg.Base)
	}
	m.Line = line
	if m.Fork = cmp.Or(m.Fork, r.forkOf(r.Main, line)); m.Fork == "" {
		return nil, fmt.Errorf("%s and %s have no commit in common", short(line), r.Cfg.Base)
	}
	n := fmt.Sprintf("%d tickets", len(m.Theirs))
	if len(m.Theirs) == 1 {
		n = "1 ticket"
	}
	t := &Ticket{Title: fmt.Sprintf("Merge %s built on %s: %s", m.What, m.From, n), Type: mergeType, Priority: 1, Merges: line,
		Model: cmp.Or(r.Cfg.Models["merger"], mergerModel), EffortLevel: "high", Brief: r.mergeBrief(m),
		Accept: Checks{{ID: "a1", Text: "no conflict marker is left", Run: noMarkers(r.Cfg.Base)}}}
	if r.Cfg.MergeCheck != "" {
		t.Accept = append(t.Accept, Check{ID: "a2", Text: "the repository's merge_check passes", Run: r.Cfg.MergeCheck})
	}
	if err := r.addNumbered(t, mergeType, mergeType); err != nil {
		return nil, err
	}
	r.event("NEW %s %s", t.ID, t.Title)
	return t, nil
}

// noMarkers is a command that fails, and shows where, when a file the merge changes has a line that starts as a
// conflict marker does. It tests what grep found, not how grep ended: xargs may run it more than once.
func noMarkers(base string) string {
	return fmt.Sprintf(`m=$(git diff --name-only -z --no-renames --diff-filter=d %s | xargs -0 grep -nE '^(<<<<<<<|>>>>>>>)' /dev/null); printf '%%s\n' "$m"; test -z "$m"`, shq(base+"...HEAD"))
}

// mergeBrief is the context of both sides: what landed on each since the line left the base, the files both changed
// and how to read more.
func (r *Repo) mergeBrief(m mergeAsk) string {
	base, fork, line := r.Cfg.Base, short(m.Fork), short(m.Line)
	var b strings.Builder
	fmt.Fprintf(&b, "%s was built on %s, on a line of commits of its own that left %s at %s. Merge that line (%s) into %s: "+
		"the result does what both sides meant. Where one side renamed, moved or removed something, what the other side wrote follows it, in files without a conflict too.",
		m.What, m.From, base, fork, line, base)
	side := func(where, rng string, ls []string) {
		fmt.Fprintf(&b, "\nLanded on %s since %s (%d):", where, fork, len(ls))
		for i, l := range ls {
			if i == briefShown {
				fmt.Fprintf(&b, "\n+%d more: git log --oneline %s", len(ls)-briefShown, rng)
				break
			}
			b.WriteString("\n- " + l)
		}
	}
	var theirs, ours []string
	for _, t := range m.Theirs {
		theirs = append(theirs, ticketLine(t))
	}
	for _, c := range r.commitsIn(r.Main, m.Fork+".."+base) {
		if t, err := r.load(c.id); c.id != "" && err == nil {
			ours = append(ours, ticketLine(t))
		} else if c.id != "" {
			ours = append(ours, c.id+": "+c.subject)
		}
	}
	side("the line", fork+".."+line, theirs)
	side(base, fork+".."+base, ours)
	changed := r.changedFiles(r.Main, m.Fork, m.Line)
	var both []string
	for _, f := range r.changedFiles(r.Main, m.Fork, base) {
		if slices.Contains(changed, f) {
			both = append(both, f)
		}
	}
	fmt.Fprintf(&b, "\nFiles both sides changed (%d): %s", len(both), strings.Join(both[:min(len(both), briefShown)], ", "))
	if n := len(both) - briefShown; n > 0 {
		names := "git diff --name-only --no-renames " + fork + ".."
		fmt.Fprintf(&b, " +%d more: { %s%s; %s%s; } | sort | uniq -d", n, names, base, names, line)
	}
	fmt.Fprintf(&b, "\nRead more: swairm ticket show <id>; git log -p %s..%s -- <file> (%s's side); git log -p %s..%s -- <file> (the line's)", fork, base, base, fork, line)
	return b.String()
}

// ticketLine is a landed ticket in a merge's brief: its id, title and builder's last note.
func ticketLine(t *Ticket) string {
	s := fmt.Sprintf("%s %q", t.ID, t.Title)
	if n := len(t.Log); n > 0 {
		s += ": " + oneLine(t.Log[n-1].Text, 500)
	}
	return s
}

// changedFiles is the files that differ from commit a to commit b, a renamed one under both names.
func (r *Repo) changedFiles(dir, a, b string) []string {
	return lines(mustGit(dir, "-c", "core.quotepath=off", "diff", "--name-only", "--no-renames", a, b))
}

// forkOf is the base's commit a line left at.
func (r *Repo) forkOf(dir, line string) string { return mustGit(dir, "merge-base", r.Cfg.Base, line) }

// inHistory says whether commit c is in the history of ref.
func inHistory(dir, c, ref string) bool {
	_, err := git(dir, "merge-base", "--is-ancestor", c, ref)
	return err == nil
}

// merging: a merge was begun in the worktree and is not committed.
func merging(wt string) bool { return rev(wt, "MERGE_HEAD") != "" }

func unmerged(wt string) []string {
	return lines(mustGit(wt, "-c", "core.quotepath=off", "diff", "--name-only", "--diff-filter=U"))
}

// mergeCommit merges commit c into the worktree's branch and commits it as msg. With conflicts it returns the files,
// and the merge is left as git left it. The repository's hooks do not run: the ticket's checks test the result.
func mergeCommit(wt, c, msg string) (conflicts []string, err error) {
	if _, err = git(wt, "-c", "rerere.autoUpdate=false", "merge", "--quiet", "--no-ff", "--no-commit", c); err != nil {
		if conflicts = unmerged(wt); len(conflicts) > 0 {
			return conflicts, nil
		}
		return nil, err
	}
	if merging(wt) { // not when c was in it already
		_, err = git(wt, "commit", "--quiet", "--no-verify", "-m", msg)
	}
	return nil, err
}

// ontoBase brings what a ticket's branch has onto base: rebased onto it or, for a merge ticket, base merged in. On
// a conflict it returns the files, and the branch is as it was.
func (r *Repo) ontoBase(t *Ticket, wt, base string) (conflicts []string, err error) {
	if t.Merges == "" {
		return rebase(wt, base)
	}
	if merging(wt) {
		return nil, fmt.Errorf("a merge is begun in %s and not committed: git commit it first", wt)
	}
	if inHistory(wt, base, "HEAD") {
		return nil, nil
	}
	conflicts, err = mergeCommit(wt, base, t.ID+": merge "+r.Cfg.Base)
	if (len(conflicts) > 0 || err != nil) && merging(wt) {
		git(wt, "merge", "--abort")
	}
	return conflicts, err
}

// conflictFix is how a ticket's builder takes in a base that conflicts with it.
func (r *Repo) conflictFix(t *Ticket) string {
	if t.Merges != "" {
		return fmt.Sprintf("git merge %s, resolve, git add, git commit", r.Cfg.Base)
	}
	return fmt.Sprintf("git rebase %s (never git merge), resolve, git add, git rebase --continue", r.Cfg.Base)
}

// lineMissing is "" when the line a merge ticket merges is in what its builder built, else what to do about it.
func lineMissing(t *Ticket, wt string) string {
	if t.Merges == "" || inHistory(wt, t.Merges, "HEAD") {
		return ""
	}
	return fmt.Sprintf("REFUSED the line %s is not in what you built. fix: git merge --no-ff %s, resolve, git add, git commit, then swairm done", short(t.Merges), short(t.Merges))
}

// beginMerge runs a merge ticket's merge in its worktree: committed when it is clean, left for the builder when it
// conflicts. A worktree whose builder left it with the line merged in, a merge begun or changes stays as it is. A
// merge that cannot start puts the ticket on hold: it is the first to start, and would be tried again for ever.
func (r *Repo) beginMerge(t *Ticket) error {
	wt := r.WorktreePath(t.ID)
	if merging(wt) || inHistory(wt, t.Merges, "HEAD") || mustGit(wt, "status", "--porcelain") != "" {
		return nil
	}
	files, err := mergeCommit(wt, t.Merges, t.ID+": merge "+short(t.Merges))
	if err != nil {
		if merging(wt) {
			git(wt, "merge", "--abort")
		}
		why := fmt.Sprintf("the merge of %s could not be started: %v", short(t.Merges), err)
		r.update(t.ID, func(t *Ticket) error { t.State, t.HoldReason = Hold, why; return nil })
		r.send("swairm", "conductor", fmt.Sprintf("HOLD %s: %s", t.ID, why))
		return fmt.Errorf("%s is on hold: %s", t.ID, why)
	}
	if len(files) > 0 {
		r.noteConflict(t.ID, wt, files)
	}
	return nil
}

// cleanMerge: the merge ticket's branch is the merge as swairm committed it (or needed none), without a conflict,
// and nobody has worked on it.
func (r *Repo) cleanMerge(t *Ticket) bool {
	wt := r.WorktreePath(t.ID)
	if t.Merges == "" || t.Conflict != nil || merging(wt) || mustGit(wt, "status", "--porcelain") != "" {
		return false
	}
	head := rev(wt, "HEAD")
	return rev(wt, "HEAD^2") == t.Merges || inHistory(wt, t.Merges, "HEAD") && inHistory(wt, head, r.Cfg.Base)
}

// mergeCard is what a merge ticket's card says of its merge: whether it was clean, the files in conflict with who
// changed them on each side, and for a resumed one what stopped it from landing.
func (r *Repo) mergeCard(t *Ticket) []string {
	wt, base := r.WorktreePath(t.ID), r.Cfg.Base
	out := []string{fmt.Sprintf("merges %s into %s. Change any file the merge needs: none is locked for or against you. swairm never rebases this ticket: when it says %s conflicts, git merge %s", short(t.Merges), base, base, base)}
	left := unmerged(wt)
	switch {
	case len(left) > 0:
		out = append(out, fmt.Sprintf("CONFLICTS in %d file(s), the merge is begun in the worktree. Resolve each, then swairm save (it commits the merge):", len(left)))
		out = append(out, r.conflictLines(t, wt, left)...)
	case merging(wt):
		out = append(out, "the merge is begun in the worktree with nothing left in conflict: swairm save commits it")
	case !inHistory(wt, t.Merges, "HEAD"):
		out = append(out, "the line is not in the worktree's branch: git merge --no-ff "+short(t.Merges))
	case r.cleanMerge(t):
		out = append(out, "the merge was clean and is committed: swairm done checks it and lands it")
	default:
		if t.Conflict != nil {
			out = append(out, fmt.Sprintf("conflicted in %d file(s):", len(t.Conflict.Files)))
			out = append(out, r.conflictLines(t, wt, t.Conflict.Files)...)
		}
		if m := withMarkers(wt, t); len(m) > 0 {
			out = append(out, "conflict markers are still in: "+strings.Join(m, " "))
		}
	}
	if n := len(t.CheckFails); n > 0 && slices.ContainsFunc(t.Results, func(x Result) bool { return !x.Pass }) {
		for _, x := range t.CheckFails[n-1].Failed {
			i := slices.IndexFunc(t.Accept, func(c Check) bool { return c.ID == x.ID })
			if i < 0 {
				continue
			}
			out = append(out, fmt.Sprintf("FAILED %s exit %d %s  $ %s\n%s\n(log %s)", x.ID, x.Exit, t.Accept[i].Text, t.Accept[i].Run, lastLines(x.Tail, 15), x.Log))
		}
	}
	return out
}

// conflictLines names files that conflict, each with who changed it on the base and on the line.
func (r *Repo) conflictLines(t *Ticket, wt string, files []string) []string {
	fork := r.forkOf(wt, t.Merges)
	var out []string
	for i, f := range files {
		if i == filesShown {
			out = append(out, fmt.Sprintf("  +%d more: git diff --name-only --diff-filter=U", len(files)-filesShown))
			break
		}
		l := "  " + f
		for _, s := range []struct{ where, to string }{{r.Cfg.Base, r.Cfg.Base}, {"the line", t.Merges}} {
			if who, _ := r.whoChanged(wt, fork+".."+s.to, []string{f}); len(who) > 0 {
				l += " · on " + s.where + " by " + strings.Join(who, ", ")
			}
		}
		out = append(out, l)
	}
	return out
}

// withMarkers is the files a merge ticket conflicted in that still have a conflict marker.
func withMarkers(wt string, t *Ticket) []string {
	if t.Merges == "" || t.Conflict == nil {
		return nil
	}
	var out []string
	for _, f := range t.Conflict.Files {
		if s := "\n" + readFile(filepath.Join(wt, filepath.FromSlash(f))); strings.Contains(s, "\n<<<<<<<") || strings.Contains(s, "\n>>>>>>>") {
			out = append(out, f)
		}
	}
	return out
}

// mergeLanding builds what a merge ticket lands on old, the base's tip: one commit with what was built and two
// parents, old and the line's tip, whatever merge_strategy says. It returns old when the base has it all already.
func (r *Repo) mergeLanding(t *Ticket, wt, old string) (string, error) {
	if why := lineMissing(t, wt); why != "" {
		return "", fmt.Errorf("%s", why)
	}
	if c, err := r.ontoBase(t, wt, old); len(c) > 0 {
		return "", conflictErr{c}
	} else if err != nil {
		return "", err
	}
	if inHistory(wt, t.Merges, old) && rev(wt, "HEAD^{tree}") == rev(wt, old+"^{tree}") {
		return old, nil
	}
	return git(wt, "commit-tree", "HEAD^{tree}", "-p", old, "-p", t.Merges, "-m", landMessage(t))
}

// merged is called once, when a merge ticket has landed: the part whose line it merged is done with. The owner is
// told here, once for both.
func (r *Repo) merged(t *Ticket) {
	r.event("MERGED %s %s: %s", t.ID, short(t.Commit), t.Title)
	if !r.partMerged(t) {
		r.announceOn(t.ID, "landed", shortCommit(t.Commit), "")
	}
}

// ---- a clean merge lands without an agent ----

// mergeJob is the job that lands a clean merge.
func mergeJob(id string) string { return "land-" + id }

// landMerge runs swairm done, as a job in its worktree, for a claimed merge ticket whose merge was clean, in place
// of a builder. False: the ticket needs a builder. It gets one run: a ticket that comes back has a merge that did
// not land by itself, unless the job runs on (this daemon took over from one that ended).
func (s *supervisor) landMerge(id string) bool {
	t, err := s.r.load(id)
	if err != nil || t.Merges == "" {
		return false
	}
	if j, err := s.r.job(mergeJob(id)); err == nil {
		if !j.running() {
			return false
		}
	} else {
		if bs, _ := filepath.Glob(s.r.p("agents", "builder-"+id+"-*.json")); len(bs) > 0 || !s.r.cleanMerge(t) {
			return false
		}
		if err := s.startMerge(id); err != nil {
			s.e.say("ERROR landing %s: %v", id, err)
			return false
		}
	}
	s.merging[id] = true
	s.r.unmarkStart(id)
	return true
}

func (s *supervisor) startMerge(id string) error {
	// --for: it waits for the checks as long as they take, past any limit of theirs.
	_, err := s.r.startJob(mergeJob(id), []string{selfPath(), "--as", id, "done", "--for", "100000", "merged without a conflict; no agent was needed"},
		s.r.WorktreePath(id), false, "", id, "", "")
	if err == nil {
		s.r.touch(id)
		s.e.say("LANDING %s: its merge is clean, swairm done runs without an agent", id)
	}
	return err
}

// adoptMerges takes up the landings an earlier daemon started.
func (s *supervisor) adoptMerges() {
	for _, t := range s.r.all() {
		if t.Merges != "" && t.State == Building && fileExists(s.r.jobFile(mergeJob(t.ID))) && s.r.liveBuilder(t.ID, "") == "" {
			s.merging[t.ID] = true
		}
	}
}

// mergesEnded looks at the clean merges being landed. One that did not land goes back to ready, first in line, and
// starts with a builder as any ticket does.
func (s *supervisor) mergesEnded() {
	for id := range s.merging {
		j, err := s.r.job(mergeJob(id))
		if err == nil && (j.running() || j.Ended.IsZero() && j.Pid == 0) { // 0: the owner is restarting it
			continue
		}
		t, terr := s.r.load(id)
		if terr != nil || t.State != Building {
			delete(s.merging, id)
			continue
		}
		if err == nil && !j.Ended.IsZero() && j.Exit == 0 { // a message to the ticket ended its wait for the checks: wait on
			if s.startMerge(id) == nil {
				continue
			}
		}
		delete(s.merging, id)
		why := oneLine(cmp.Or(mergeStop(readFile(j.Log)), fmt.Sprintf("exit %d", j.Exit)), 200)
		s.r.update(id, func(t *Ticket) error {
			if t.State == Building {
				t.State, t.NotBefore = Open, time.Time{}
				t.dateWhy = "its merge was clean and did not land by itself; a builder takes it up: " + why
			}
			return nil
		})
		os.Remove(s.r.p("alive", id))
		s.r.event("MERGE %s did not land by itself, a builder takes it up: %s", id, why)
		s.e.say("MERGE %s did not land by itself: %s", id, why)
	}
}

// mergeStop is the line of a swairm done's output that says why it did not land.
func mergeStop(out string) string {
	for _, l := range lines(out) {
		for _, w := range []string{"CONFLICT ", "NOT DONE ", "REFUSED ", "ERROR ", "BUSY "} {
			if strings.HasPrefix(l, w) {
				return l
			}
		}
	}
	return ""
}
