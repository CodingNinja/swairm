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

var errChanged = errors.New("it has changes")

// retireWorktree gives up a landed ticket's worktree: kept as a spare when it is clean and there is room, else
// removed. A worktree with changes is neither (errChanged), as git refuses to remove one.
func (r *Repo) retireWorktree(id string) (spared bool, err error) {
	wt := r.WorktreePath(id)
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
