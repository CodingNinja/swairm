package app

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A builder resolves a conflict by hand, in its own git rebase, and can drop lines the base added or bring back
// lines it removed; the resolved commits then carry that as if it were the ticket's own work. Swairm reports every
// conflict it meets (save, done, landing), so it records the ticket's head there: the builder's own patch, before
// any resolution. The next swairm done compares the patch after the resolution with it, in the files that
// conflicted, as git range-diff compares a series before and after a rebase (decision 0079).

// Conflicted is a conflict swairm reported whose resolution has not been checked yet.
type Conflicted struct {
	Head  string    `json:"head"`  // the ticket's head before the builder resolved anything: its own patch
	Files List      `json:"files"` // the files that conflicted, in every report since
	At    time.Time `json:"at"`
}

// noteConflict records a conflict reported in files. Its head follows the builder's own commits until a rebase
// replaces them; after that the head before the resolution is kept, and a later report only adds its files.
func (r *Repo) noteConflict(id, wt string, files []string) {
	head := rev(wt, "HEAD")
	r.update(id, func(t *Ticket) error {
		c := t.Conflict
		if c == nil {
			c = &Conflicted{At: time.Now()}
			t.Conflict = c
		}
		if _, err := git(wt, "merge-base", "--is-ancestor", c.Head, head); c.Head == "" || err == nil {
			c.Head = head
		}
		for _, f := range files {
			if !slices.Contains(c.Files, f) {
				c.Files = append(c.Files, f)
			}
		}
		return nil
	})
}

// resolvedLoss is what a resolution lost in one file: lines the base added that it took out, and lines the base
// removed that it brought back.
type resolvedLoss struct {
	path          string
	dropped, back []string
}

// checkResolution is "" when the resolution of the recorded conflict kept what the base changed in the files that
// conflicted, and then clears the record; otherwise it is what the builder is told. It runs once the ticket sits
// on the base (swairm done, after its rebase), so the resolution is in. Files the ticket's undoes names are meant
// to lose the base's change. A merge ticket resolves two lines, not its own patch: it is not checked.
func (r *Repo) checkResolution(t *Ticket, wt string) string {
	c := t.Conflict
	if c == nil || t.Merges != "" {
		return ""
	}
	head := rev(wt, "HEAD")
	base := mustGit(wt, "merge-base", "HEAD", r.Cfg.Base)
	fork := mustGit(wt, "merge-base", c.Head, base) // where the builder's own patch left the base
	var lost []resolvedLoss
	switch {
	case fork == "":
		r.event("UNCHECKED resolution of %s: its head before the conflict (%s) is gone", t.ID, short(c.Head))
	case head != c.Head:
		for _, p := range c.Files {
			if slices.ContainsFunc(t.Undoes, func(s string) bool { return match(s, p) }) {
				continue
			}
			own, now, theirs := zeroDiff(wt, fork, c.Head, p), zeroDiff(wt, base, head, p), zeroDiff(wt, fork, base, p)
			l := resolvedLoss{path: p,
				dropped: excess(side(now, false), side(own, false), side(theirs, true)),
				back:    excess(side(now, true), side(own, true), side(theirs, false))}
			if len(l.dropped)+len(l.back) > 0 {
				lost = append(lost, l)
			}
		}
	}
	if len(lost) == 0 {
		r.update(t.ID, func(t *Ticket) error { t.Conflict = nil; return nil })
		return ""
	}
	var paths []string
	var b strings.Builder
	fmt.Fprintf(&b, "NOT DONE %s: resolving the conflict lost what %s changed:", t.ID, r.Cfg.Base)
	for _, l := range lost {
		paths = append(paths, l.path)
		fmt.Fprintf(&b, "\n%s:", l.path)
		if len(l.dropped) > 0 {
			fmt.Fprintf(&b, " took out %s's %s", r.Cfg.Base, fewLines(l.dropped))
		}
		if len(l.back) > 0 {
			fmt.Fprintf(&b, " brought back what %s removed: %s", r.Cfg.Base, fewLines(l.back))
		}
		b.WriteString(r.changedIn(wt, fork+".."+base, []string{l.path}))
	}
	fmt.Fprintf(&b, "\nfix: put %s's change back (git diff %s %s -- <file> shows it), commit, then swairm done. If losing it is meant: swairm done --undoes %s", r.Cfg.Base, short(fork), short(base), strings.Join(paths, ","))
	r.event("REFUSED %s: its conflict resolution lost %s's change in %s", t.ID, r.Cfg.Base, strings.Join(paths, " "))
	r.note(t.ID, "refused", "its conflict resolution lost "+r.Cfg.Base+"'s change in "+strings.Join(paths, " "))
	return b.String()
}

// hunk is one change of a zero-context diff: the lines it removes and the lines it adds.
type hunk struct {
	minus, plus []string
}

// zeroDiff is the hunks of one file's diff from a to b, without context lines.
func zeroDiff(dir, a, b, path string) []hunk {
	var hs []hunk
	for _, l := range strings.Split(mustGit(dir, "diff", "-U0", "--no-color", "--no-ext-diff", "--no-renames", a, b, "--", path), "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			hs = append(hs, hunk{})
		case len(hs) == 0: // the file's header
		case strings.HasPrefix(l, "+"):
			hs[len(hs)-1].plus = append(hs[len(hs)-1].plus, l[1:])
		case strings.HasPrefix(l, "-"):
			hs[len(hs)-1].minus = append(hs[len(hs)-1].minus, l[1:])
		}
	}
	return hs
}

// side is the lines a diff adds (plus) or removes, in order, without blank ones.
func side(hs []hunk, plus bool) []string {
	var out []string
	for _, h := range hs {
		ls := h.minus
		if plus {
			ls = h.plus
		}
		for _, l := range ls {
			if strings.TrimSpace(l) != "" {
				out = append(out, l)
			}
		}
	}
	return out
}

// excess lists the lines of theirs, in its order, that now has more of than own: what the resolution took from
// theirs into the patch, beyond the builder's own patch.
func excess(now, own, theirs []string) []string {
	n, o := map[string]int{}, map[string]int{}
	for _, l := range now {
		n[l]++
	}
	for _, l := range own {
		o[l]++
	}
	var out []string
	for _, l := range theirs {
		if n[l] > o[l] {
			out = append(out, l)
			n[l]--
		}
	}
	return out
}

// fewLines shows a few lines, trimmed and clipped, and how many more there are.
func fewLines(ls []string) string {
	var show []string
	for i, l := range ls {
		if i == 4 {
			return strings.Join(show, " | ") + fmt.Sprintf(" (%d more)", len(ls)-4)
		}
		show = append(show, clip(strings.TrimSpace(l), 70))
	}
	return strings.Join(show, " | ")
}
