package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Spare worktrees (decision 0052). A landed ticket's clean worktree is kept, detached, as .worktrees/_spare-<id>,
// and the next ticket that needs a worktree takes it: git checks out only the files that differ, and the ignored
// files the old ticket made (installed packages, build caches) stay, so they are not made and deleted once per
// ticket. A repository keeps at most as many spares as it has lanes; the rest are removed as before. What a moved
// worktree's own tools need redoing is the repository's worktree_reset, run before each builder starts.

const sparePrefix = "_spare-"

func (r *Repo) spares() []string {
	ms, _ := filepath.Glob(filepath.Join(r.Main, ".worktrees", sparePrefix+"*"))
	sort.Strings(ms)
	return ms
}

func (r *Repo) spareCap() int {
	n := r.Cfg.Lanes
	if f, on := r.conductFlag(); on && f.Lanes > n {
		n = f.Lanes
	}
	return n
}

var errChanged = errors.New("has changes")

// errNotWorktree: the ticket's path is a plain folder, files written there after its worktree was retired. Git is
// never run in it: doctor names it for the owner to remove.
var errNotWorktree = errors.New("is a plain folder, no worktree")

// worktreeInUse is retireWorktree's refusal while something still works in the worktree.
type worktreeInUse struct{ by string }

func (e worktreeInUse) Error() string { return e.by + " still runs in it" }

// worktreeUser is what still works in a ticket's worktree: a job that has not ended whose folder is in it, or a
// live agent on the ticket; "" when nothing does. A worktree moved from under a running job makes the job write its
// files back at the old path, outside any worktree.
func (r *Repo) worktreeUser(id string) string {
	wt := realPath(r.WorktreePath(id))
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) != nil || j.Dir == "" || !j.Ended.IsZero() || (j.Pid != 0 && !alive(j.Pid)) {
			continue
		}
		if d := realPath(j.Dir); d == wt || strings.HasPrefix(d, wt+string(filepath.Separator)) {
			return "job " + j.Name
		}
	}
	for _, a := range r.allAgents() {
		if a.Ticket == id && a.live() {
			return "agent " + a.Name
		}
	}
	return ""
}

// retireWorktree gives up a landed ticket's worktree: kept as a spare when it is clean and there is room, else
// removed. A worktree with changes is neither (errChanged), as git refuses to remove one, nor is a plain folder at
// its path (errNotWorktree), and nor is one a job or an agent still works in (worktreeInUse): every caller, the supervisor's sweep and doctor --fix alike, waits for it.
func (r *Repo) retireWorktree(id string) (spared bool, err error) {
	if by := r.worktreeUser(id); by != "" {
		return false, worktreeInUse{by}
	}
	wt := r.WorktreePath(id)
	if !fileExists(filepath.Join(wt, ".git")) {
		return false, errNotWorktree
	}
	if st, err := git(wt, "status", "--porcelain"); err == nil && st != "" {
		return false, errChanged
	}
	dst := r.WorktreePath(sparePrefix + id)
	err = withLock(r.p("spare.lock"), func() error {
		if len(r.spares()) >= r.spareCap() || fileExists(dst) {
			return errors.New("no room")
		}
		if _, err := git(wt, "checkout", "--quiet", "--detach"); err != nil {
			return err
		}
		_, err := git(r.Main, "worktree", "move", wt, dst)
		return err
	})
	if err == nil {
		return true, nil
	}
	if _, err := git(r.Main, "worktree", "remove", wt); err != nil {
		return false, errChanged
	}
	return false, nil
}

// addWorktree makes a ticket's worktree on its branch (made from the base when new): out of a spare when there is
// one, else a new one.
func (r *Repo) addWorktree(id string) error {
	if r.fromSpare(id) {
		return nil
	}
	wt, br := r.WorktreePath(id), r.Branch(id)
	var err error
	if rev(r.Main, "refs/heads/"+br) != "" {
		_, err = git(r.Main, "worktree", "add", "--quiet", wt, br)
	} else {
		_, err = git(r.Main, "worktree", "add", "--quiet", "-b", br, wt, r.Cfg.Base)
	}
	return err
}

// fromSpare moves a spare into the ticket's place and checks out the ticket's branch. A spare that fails is
// removed and false says to make a new worktree.
func (r *Repo) fromSpare(id string) bool {
	wt := r.WorktreePath(id)
	var from string
	withLock(r.p("spare.lock"), func() error {
		for _, s := range r.spares() {
			if _, err := git(r.Main, "worktree", "move", s, wt); err == nil {
				from = s
				return nil
			}
		}
		return nil
	})
	if from == "" {
		return false
	}
	br := r.Branch(id)
	var err error
	if rev(r.Main, "refs/heads/"+br) != "" {
		_, err = git(wt, "checkout", "--quiet", br)
	} else {
		_, err = git(wt, "checkout", "--quiet", "-b", br, r.Cfg.Base)
	}
	if err != nil {
		git(r.Main, "worktree", "remove", "--force", wt)
		return false
	}
	r.event("WORKTREE %s from spare %s", id, filepath.Base(from))
	return true
}

// resetTimeout stops a worktree_reset that hangs; the builder starts anyway and is told.
var resetTimeout = 10 * time.Minute

// resetWorktree runs the repository's worktree_reset in a ticket's worktree just before the daemon starts its
// builder, and returns what the builder is told first: the result and the end of the log. "" when none is set.
func (r *Repo) resetWorktree(id string) string {
	c := r.Cfg.WorktreeReset
	if c == "" {
		return ""
	}
	log := r.p("runs", id, "reset.log")
	os.MkdirAll(filepath.Dir(log), 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), resetTimeout)
	defer cancel()
	start := time.Now()
	code := runShellCtx(ctx, c, r.WorktreePath(id), log, append(r.cfgEnv(), "SWAIRM_TICKET="+id))
	took := time.Since(start).Round(time.Second)
	b, _ := os.ReadFile(log)
	ls := lines(strings.TrimRight(string(b), "\n"))
	if len(ls) > 30 {
		ls = ls[len(ls)-30:]
	}
	for i, l := range ls {
		ls[i] = clip(l, 300)
	}
	head := fmt.Sprintf("RESET ok: worktree_reset ran in %s (log %s)", took, log)
	switch {
	case ctx.Err() != nil:
		head = fmt.Sprintf("RESET FAILED: worktree_reset stopped after %s (log %s). Its setup may be incomplete: rerun it (%s) or ask the conductor", took, log, c)
	case code != 0:
		head = fmt.Sprintf("RESET FAILED exit %d: worktree_reset (log %s). Its setup may be incomplete: rerun it (%s) or ask the conductor", code, log, c)
	}
	r.event("RESET %s exit %d in %s", id, code, took)
	r.activity(span{Start: start, Kind: "reset", Ticket: id, Who: id, What: "worktree_reset", Result: fmt.Sprintf("exit %d", code), Note: c})
	if len(ls) == 0 {
		return head
	}
	return head + "\n" + strings.Join(ls, "\n")
}
