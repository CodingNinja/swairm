package app

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"
)

// Health checks of swairm.json's `shared` globs (decision 0059's frame): globs that match nothing, files builders
// keep waiting or conflicting on, and files landings change that no scope names. Generated and git-ignored files
// need no glob: they are never locked (neverlocked.go, decision 0062). No tool or file names are listed here.

func init() {
	healthChecks = append(healthChecks,
		healthCheck{"shared-unmatched", checkSharedUnmatched},
		healthCheck{"shared-hotspot", checkSharedHotspots},
		healthCheck{"shared-unplanned", checkSharedUnplanned},
	)
}

const (
	hotspotTimes  = 3                  // waits plus conflicts on one file, in hotspotWindow, that make a finding
	hotspotWindow = 7 * 24 * time.Hour // how far back the events count
	unplannedOf   = 20                 // the landed tickets looked at
	unplannedMin  = 4                  // fewer landed tickets than this say nothing
)

// trackedFiles lists the files git tracks in the main checkout, as slash paths.
func (r *Repo) trackedFiles() []string {
	c := exec.Command("git", "ls-files", "-z")
	c.Dir = r.Main
	b, err := c.Output()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range strings.Split(string(b), "\x00") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// checkSharedUnmatched: a shared glob that matches no tracked file protects nothing (a typo, or the file moved). One
// that points at git-ignored files is not needed at all: swairm never locks them.
func checkSharedUnmatched(r *Repo) []Finding {
	if len(r.Cfg.Shared) == 0 {
		return nil
	}
	files := r.trackedFiles()
	var none []string
	for _, g := range r.Cfg.Shared {
		if !slices.ContainsFunc(files, func(f string) bool { return match(g, f) }) {
			none = append(none, g)
		}
	}
	var out []Finding
	for _, g := range none {
		if r.ignored(g) {
			out = append(out, Finding{ID: g, Severity: "info",
				Message: fmt.Sprintf("the shared glob %q points at git-ignored files, which swairm never locks (a save stages only what git tracks), so it is not needed", g),
				Fix:     fmt.Sprintf("remove %q from \"shared\" in swairm.json", g)})
			continue
		}
		fix := fmt.Sprintf("in swairm.json correct %q in \"shared\" to match a file, or remove it", g)
		if !strings.ContainsAny(g, "*?[") {
			if n := nearest(g, files); n != "" && editDistance(g, n) <= max(2, len(g)/4) {
				fix = fmt.Sprintf("in swairm.json change %q in \"shared\" to %q (a tracked file), or remove it", g, n)
			}
		}
		out = append(out, Finding{ID: g,
			Message: fmt.Sprintf("the shared glob %q matches no tracked file, so it protects nothing (a typo, or the file moved)", g),
			Fix:     fix})
	}
	return out
}

// hotspots counts, per file, the "WAITED <ticket> <file>" and "CONFLICTED <ticket> <files...>" lines of the events log
// in the window, and the tickets named on them.
func (r *Repo) hotspots(now time.Time) (times map[string]int, who map[string][]string) {
	times, who = map[string]int{}, map[string][]string{}
	b, err := os.ReadFile(r.p("events.log"))
	if err != nil {
		return
	}
	for _, l := range lines(string(b)) {
		at, rest, _ := strings.Cut(l, " ")
		t, err := time.Parse(time.RFC3339, at)
		if err != nil || now.Sub(t) > hotspotWindow {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 3 || (f[0] != "WAITED" && f[0] != "CONFLICTED") {
			continue
		}
		for _, p := range f[2:] {
			times[p]++
			if !hasString(who[p], f[1]) {
				who[p] = append(who[p], f[1])
			}
		}
	}
	return
}

func hasString(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// checkSharedHotspots: a file builders waited on or landings conflicted on hotspotTimes or more in the last week.
func checkSharedHotspots(r *Repo) []Finding {
	times, who := r.hotspots(time.Now())
	var hot []string
	for p, n := range times {
		if n >= hotspotTimes {
			hot = append(hot, p)
		}
	}
	sort.Strings(hot)
	var out []Finding
	for _, p := range hot {
		ts := who[p]
		sort.Strings(ts)
		switch {
		case r.shared(p):
			out = append(out, Finding{ID: p,
				Message: fmt.Sprintf("%s is in shared, so it is never locked: two builders edit it at once and it conflicts (%d waits or conflicts in a week, tickets %s)", p, times[p], strings.Join(ts, " ")),
				Fix:     fmt.Sprintf("put the changes to %s in one ticket or order the tickets with deps, or take it out of \"shared\" in swairm.json so one builder at a time has it", p)})
		case r.neverLocked(p):
			out = append(out, Finding{ID: p,
				Message: fmt.Sprintf("%s is generated or git-ignored, so it is never locked: landings conflicted on it %d times in a week (tickets %s)", p, times[p], strings.Join(ts, " ")),
				Fix:     fmt.Sprintf("order the tickets that regenerate %s with deps (swairm ticket set <id> deps=<other>)", p)})
		default:
			out = append(out, Finding{ID: p,
				Message: fmt.Sprintf("tickets %s keep colliding on %s: %d waits or conflicts in a week", strings.Join(ts, " "), p, times[p]),
				Fix:     fmt.Sprintf("give %s to one ticket, or order the tickets that change it with deps (swairm ticket set <id> deps=<other>)", p)})
		}
	}
	return out
}

// landedChanges is the files a landed ticket's commit changed, nil for a commit that is not the ticket's.
func (r *Repo) landedChanges(t *Ticket) []string {
	if t.Commit == "" {
		return nil
	}
	msg, err := git(r.Main, "show", "-s", "--format=%B", t.Commit)
	if err != nil || !(strings.Contains(msg, "Agent-Task: "+t.ID) || strings.HasPrefix(msg, t.ID+":")) {
		return nil
	}
	out, err := git(r.Main, "diff", "--name-only", t.Commit+"^1", t.Commit)
	if err != nil {
		return nil
	}
	return lines(out)
}

// checkSharedUnplanned: a file at least half of the last landed tickets changed, in none of their scopes, is a file the
// plans miss (generated, or a hub): info.
func checkSharedUnplanned(r *Repo) []Finding {
	var landed []*Ticket
	for _, t := range r.all() {
		if t.State == Landed && t.Commit != "" {
			landed = append(landed, t)
		}
	}
	sort.Slice(landed, func(i, j int) bool { return landed[i].LandedAt.After(landed[j].LandedAt) })
	if len(landed) > unplannedOf {
		landed = landed[:unplannedOf]
	}
	if len(landed) < unplannedMin {
		return nil
	}
	count := map[string]int{}
	for _, t := range landed {
		for _, p := range r.landedChanges(t) {
			count[p]++
		}
	}
	tracked := map[string]bool{}
	for _, f := range r.trackedFiles() {
		tracked[f] = true
	}
	var hot []string
	for p, n := range count {
		if 2*n >= len(landed) && tracked[p] && !r.neverLocked(p) && !inAnyScope(landed, p) {
			hot = append(hot, p)
		}
	}
	sort.Strings(hot)
	var out []Finding
	for _, p := range hot {
		out = append(out, Finding{ID: p, Severity: "info",
			Message: fmt.Sprintf("%s changed in %d of the last %d landed tickets and is in none of their scopes: a generated or hub file the plans miss", p, count[p], len(landed)),
			Fix:     fmt.Sprintf("if it is a lockfile, add %q to \"shared\" in swairm.json; else name it in the scope of tickets that change it", p)})
	}
	return out
}

func inAnyScope(ts []*Ticket, p string) bool {
	for _, t := range ts {
		for _, s := range t.Scope {
			if match(s, p) {
				return true
			}
		}
	}
	return false
}
