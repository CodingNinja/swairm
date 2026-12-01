package app

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Health checks of the tree (decision 0059): every ticket builds in its own worktree, so what a check writes into a
// tracked or unignored file dirties every worktree, and an environment that lives in an ignored directory of the main
// checkout is missing from each new one. They only read; doctor --fix keeps its existing repairs. They join the
// registry from here, so health.go is not edited for them.

func init() {
	healthChecks = append(healthChecks,
		healthCheck{"ignored-tracked", checkIgnoredTracked},
		healthCheck{"check-leftovers", checkLeftovers},
		healthCheck{"env-missing", checkEnvMissing},
		healthCheck{"worktrees", checkWorktrees},
	)
}

// Limits; tests lower them.
var (
	envMinBytes        int64 = 10 << 20 // an ignored directory this big in the main checkout is an environment
	worktreesMaxBytes  int64 = 5 << 30  // spares and landed worktrees together
	healthWalkEntries        = 300000   // a bounded walk looks at this many entries at most
	leftoverRead             = 2000     // untracked files read from the spare worktrees
	leftoverShownLines       = 8        // .gitignore lines named in one finding
)

// treeSize is the size of the files under dir, counted only up to limit: it stops once the total passes it, or after
// healthWalkEntries entries, so a huge directory costs little. over says it passed the limit.
func treeSize(dir string, limit int64) (size int64, over bool) {
	n := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if n++; n > healthWalkEntries {
			return fs.SkipAll
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		if size > limit {
			over = true
			return fs.SkipAll
		}
		return nil
	})
	return size, over
}

func mib(n int64) string { return fmt.Sprintf("%d MB", n>>20) }

// checkIgnoredTracked: a file git tracks that .gitignore also ignores. A check that rewrites it dirties the tree in
// every worktree, though the ignore line says it should not.
func checkIgnoredTracked(r *Repo) []Finding {
	var out []Finding
	for _, f := range lines(mustGit(r.Main, "-c", "core.quotePath=false", "ls-files", "-ci", "--exclude-standard")) {
		out = append(out, Finding{ID: f,
			Message: fmt.Sprintf("%s is tracked by git though .gitignore ignores it, so a check that rewrites it makes every worktree dirty", f),
			Fix:     fmt.Sprintf("git rm --cached -- %s and commit (or remove the .gitignore line that matches it)", shq(f))})
	}
	return out
}

// checkLeftovers: files untracked and not ignored in the spare worktrees, what a check or build left behind. They
// make a worktree dirty, so it cannot be retired or reused. One finding names the fewest .gitignore lines covering them.
func checkLeftovers(r *Repo) []Finding {
	seen := map[string]bool{}
	var files []string
	for _, s := range r.spares() {
		for _, f := range lines(mustGit(s, "-c", "core.quotePath=false", "ls-files", "-o", "--exclude-standard")) {
			if !seen[f] && len(files) < leftoverRead {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	globs := ignoreGlobs(files)
	shown := globs
	if len(shown) > leftoverShownLines {
		shown = shown[:leftoverShownLines]
	}
	more := ""
	if len(globs) > len(shown) {
		more = fmt.Sprintf(" (and %d more)", len(globs)-len(shown))
	}
	return []Finding{{ID: "",
		Message: fmt.Sprintf("%d untracked file(s) that .gitignore does not cover sit in spare worktrees (left by a check or build), so those worktrees are dirty: %s", len(files), strings.Join(firstN(files, 3), ", ")),
		Fix:     fmt.Sprintf("add to .gitignore: %s%s", strings.Join(shown, "  "), more)}}
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ignoreGlobs is a short list of .gitignore lines that cover every file: a directory line for each top-level
// directory, and for files at the top an extension glob when two or more share one, else the name.
func ignoreGlobs(files []string) []string {
	dirs := map[string]bool{}
	ext := map[string][]string{}
	for _, f := range files {
		if top, _, ok := strings.Cut(f, "/"); ok {
			dirs["/"+top+"/"] = true
			continue
		}
		e := path.Ext(f)
		if e == "" || e == f {
			e = "\x00" + f // no extension: the name is its own group
		}
		ext[e] = append(ext[e], f)
	}
	var out []string
	for d := range dirs {
		out = append(out, d)
	}
	for e, group := range ext {
		if strings.HasPrefix(e, "\x00") || len(group) < 2 {
			out = append(out, "/"+group[0])
		} else {
			out = append(out, "*"+e)
		}
	}
	sort.Strings(out)
	return out
}

// checkEnvMissing: with no worktree_reset, an ignored top-level directory of the main checkout that is big (an
// installed environment) and absent from the newest ticket worktree. Each builder starts without it.
func checkEnvMissing(r *Repo) []Finding {
	if r.Cfg.WorktreeReset != "" {
		return nil
	}
	wt := r.newestTicketWorktree()
	if wt == "" {
		return nil
	}
	var out []Finding
	for _, d := range lines(mustGit(r.Main, "-c", "core.quotePath=false", "ls-files", "-o", "-i", "--exclude-standard", "--directory")) {
		name := strings.TrimSuffix(d, "/")
		if name == d || strings.Contains(name, "/") || name == ".worktrees" || name == ".git" {
			continue
		}
		size, over := treeSize(filepath.Join(r.Main, name), envMinBytes)
		if !over || fileExists(filepath.Join(wt, name)) {
			continue
		}
		out = append(out, Finding{ID: name, Severity: "info",
			Message: fmt.Sprintf("%s/ is ignored and over %s in the main checkout (%s counted) but missing from ticket worktrees: builders start without it, as without an installed environment", name, mib(envMinBytes), mib(size)),
			Fix:     fmt.Sprintf(`set "worktree_reset" in swairm.json to the command that makes %s/ (it runs in each worktree before its builder starts)`, name)})
	}
	return out
}

// newestTicketWorktree is the worktree of the most recently created ticket that has one, "" when none.
func (r *Repo) newestTicketWorktree() string {
	best, at := "", int64(0)
	for _, t := range r.all() {
		if !fileExists(r.WorktreePath(t.ID)) {
			continue
		}
		if u := t.Created.UnixNano(); best == "" || u > at {
			best, at = r.WorktreePath(t.ID), u
		}
	}
	return best
}

// checkWorktrees: worktrees git lists whose directory is gone, ticket worktrees whose ticket does not exist, and
// spares and landed tickets' worktrees that together hold too much disk.
func checkWorktrees(r *Repo) []Finding {
	var out []Finding
	root := filepath.Join(r.Main, ".worktrees")
	for _, l := range lines(mustGit(r.Main, "worktree", "list", "--porcelain")) {
		if p, ok := strings.CutPrefix(l, "worktree "); ok && p != r.Main && !fileExists(p) {
			out = append(out, Finding{ID: "gone:" + filepath.Base(p),
				Message: fmt.Sprintf("git lists the worktree %s but its directory is gone", p),
				Fix:     "swairm doctor --fix (it runs git worktree prune)"})
		}
	}
	ents, _ := os.ReadDir(root)
	var kept []string // spares and landed tickets' worktrees
	landed := 0
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		id := e.Name()
		if strings.HasPrefix(id, sparePrefix) {
			kept = append(kept, filepath.Join(root, id))
			continue
		}
		if id == gateWorktree { // the gate's own worktree
			continue
		}
		t, err := r.load(id)
		switch {
		case err != nil:
			out = append(out, Finding{ID: "orphan:" + id,
				Message: fmt.Sprintf("the worktree .worktrees/%s has no ticket %s", id, id),
				Fix:     fmt.Sprintf("if nothing in it is needed: git -C %s worktree remove --force %s", shq(r.Main), shq(filepath.Join(root, id)))})
		case t.State == Landed && fileExists(filepath.Join(root, id, ".git")): // a folder of late files is no worktree
			kept, landed = append(kept, filepath.Join(root, id)), landed+1
		}
	}
	var total int64
	over := false
	for _, w := range kept {
		n, o := treeSize(w, worktreesMaxBytes-total)
		if total += n; o || total > worktreesMaxBytes {
			over = true
			break
		}
	}
	if over {
		fix := "remove a spare you do not need: git -C " + shq(r.Main) + " worktree remove --force .worktrees/_spare-<id>"
		if landed > 0 { // doctor --fix turns them into spares or removes them; with none left it has nothing to do
			fix = "swairm doctor --fix retires landed worktrees; " + fix
		}
		out = append(out, Finding{ID: "disk",
			Message: fmt.Sprintf("spare and landed worktrees (%d) hold over %d GB together", len(kept), worktreesMaxBytes>>30),
			Fix:     fix})
	}
	return out
}
