package app

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Health checks of the tickets (decision 0059): tickets that cannot start, or that hold each other up, waste a lane
// quietly. They reuse what the rest of swairm decides: dependencies (shown), scope matching (match, scopesOverlap)
// and the gate check refusal (refuseGateChecks). Landed and cancelled tickets are left out.

func init() {
	healthChecks = append(healthChecks,
		healthCheck{"ticket-deps", checkTicketDeps},
		healthCheck{"ticket-scope", checkTicketScope},
		healthCheck{"ticket-stale", checkTicketStale},
		healthCheck{"ticket-overlap", checkTicketOverlap},
		healthCheck{"ticket-gate-check", checkTicketGateCheck},
	)
}

// ticketsIn are the tickets in the given states, in id order.
func (r *Repo) ticketsIn(states ...string) []*Ticket {
	var out []*Ticket
	for _, t := range r.all() {
		if slices.Contains(states, t.State) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// checkTicketDeps: an open or held ticket whose dep does not exist or is cancelled never starts (it waits for a
// landing that cannot happen), and neither do tickets that wait on each other.
func checkTicketDeps(r *Repo) []Finding {
	idx := byID(r.all())
	var out []Finding
	for _, t := range r.ticketsIn(Open, Hold) {
		var bad []string
		for _, d := range t.Deps {
			switch dt := idx[d]; {
			case dt == nil:
				bad = append(bad, d+" does not exist")
			case dt.State == Cancelled:
				bad = append(bad, d+" is cancelled")
			}
		}
		if len(bad) > 0 {
			out = append(out, Finding{ID: t.ID,
				Message: fmt.Sprintf("ticket %s never starts: its deps name a ticket that cannot land (%s)", t.ID, strings.Join(bad, ", ")),
				Fix:     fmt.Sprintf("swairm ticket set %s deps=<the deps that can land, comma separated>", t.ID)})
			continue
		}
		if path := depCycle(t, idx); path != nil {
			out = append(out, Finding{ID: t.ID,
				Message: fmt.Sprintf("ticket %s never starts: its deps form a cycle (%s)", t.ID, strings.Join(path, " -> ")),
				Fix:     fmt.Sprintf("swairm ticket set %s deps=<without %s>", t.ID, path[1])})
		}
	}
	return out
}

// depCycle is the path of deps that leads from t back to t, or nil.
func depCycle(t *Ticket, idx map[string]*Ticket) []string {
	seen := map[string]bool{}
	var walk func(cur *Ticket, path []string) []string
	walk = func(cur *Ticket, path []string) []string {
		for _, d := range cur.Deps {
			if d == t.ID {
				return append(path, d)
			}
			if dt := idx[d]; dt != nil && !seen[d] {
				seen[d] = true
				if p := walk(dt, append(slices.Clone(path), d)); p != nil {
					return p
				}
			}
		}
		return nil
	}
	return walk(t, []string{t.ID})
}

// checkTicketScope: a scope glob that matches no file, in a folder (scopeFolder) that has none either, is most likely
// a typo in the folder's path. A glob for new files or a new folder in a folder that exists (decisions/aq-01-*,
// screens/dataset/**) names what the ticket creates, a plain path may be a new file, and a glob git ignores names
// the build's output: none of those is.
func checkTicketScope(r *Repo) []Finding {
	var open []*Ticket
	for _, t := range r.ticketsIn(Open) {
		if slices.ContainsFunc(t.Scope, hasWild) {
			open = append(open, t)
		}
	}
	if len(open) == 0 {
		return nil
	}
	files := lines(strings.ReplaceAll(mustGit(r.Main, "ls-tree", "-r", "-z", "--name-only", r.Cfg.Base), "\x00", "\n"))
	var out []Finding
	for _, t := range open {
		for _, s := range t.Scope {
			in := scopeFolder(s)
			if hasWild(s) && in != "" && !slices.ContainsFunc(files, func(f string) bool { return match(s, f) || strings.HasPrefix(f, in+"/") }) && !r.neverLocked(s) {
				out = append(out, Finding{ID: t.ID + ":" + s,
					Message: fmt.Sprintf("ticket %s: scope %q is in %s/, which has no file on %s: a typo in the path?", t.ID, s, in, r.Cfg.Base),
					Fix:     fmt.Sprintf("swairm ticket set %s scope=<the paths it changes>", t.ID)})
			}
		}
	}
	return out
}

func hasWild(s string) bool { return strings.ContainsAny(s, "*?[") }

// scopeFolder is the folder that must already exist for a scope glob: the one above the folder its files are in,
// which may itself be new (src for src/new/** and src/new/*.go). "" when that is the repository's root, which always
// exists: a new top-level folder cannot be told from a typo.
func scopeFolder(s string) string {
	pre, _ := cutWild(s)
	i := strings.LastIndex(pre, "/")
	if i < 0 {
		return ""
	}
	if d := path.Dir(pre[:i]); d != "." && d != "/" {
		return d
	}
	return ""
}

const (
	holdStaleAfter   = 7 * 24 * time.Hour
	reviewStaleAfter = 24 * time.Hour
)

var plainDate = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

// holdUntil is the last plain date (YYYY-MM-DD) in a hold reason; free text is not read.
func holdUntil(reason string) (time.Time, bool) {
	ds := plainDate.FindAllString(reason, -1)
	for i := len(ds) - 1; i >= 0; i-- {
		if d, err := time.ParseInLocation("2006-01-02", ds[i], time.Local); err == nil {
			return d, true
		}
	}
	return time.Time{}, false
}

// since is when the ticket entered its state: its last date of that kind, else its last update.
func since(t *Ticket, what string) time.Time {
	for i := len(t.Dates) - 1; i >= 0; i-- {
		if t.Dates[i].What == what {
			return t.Dates[i].At
		}
	}
	return t.Updated
}

// checkTicketStale: tickets on hold for 7 days or in review for a day are waiting on someone. A hold whose reason
// names a later date (YYYY-MM-DD) is the owner's plan and is not flagged before then.
func checkTicketStale(r *Repo) []Finding {
	return staleTickets(r.all(), time.Now())
}

func staleTickets(ts []*Ticket, now time.Time) []Finding {
	sort.Slice(ts, func(i, j int) bool { return ts[i].ID < ts[j].ID })
	var held, review []string
	for _, t := range ts {
		switch t.State {
		case Hold:
			if d, ok := holdUntil(t.HoldReason); ok && d.After(now) {
				continue
			}
			if at := since(t, "hold"); !at.IsZero() && now.Sub(at) >= holdStaleAfter {
				held = append(held, fmt.Sprintf("%s (%d days: %s)", t.ID, int(now.Sub(at).Hours()/24), oneLine(t.HoldReason, 100)))
			}
		case InReview:
			if at := since(t, "review"); !at.IsZero() && now.Sub(at) >= reviewStaleAfter {
				review = append(review, fmt.Sprintf("%s (%d hours)", t.ID, int(now.Sub(at).Hours())))
			}
		}
	}
	var out []Finding
	if len(held) > 0 {
		out = append(out, Finding{ID: "hold", Severity: "info",
			Message: fmt.Sprintf("%d ticket(s) on hold for 7 days or more: %s", len(held), strings.Join(held, "; ")),
			Fix:     "release one (swairm ticket set <id> state=open), cancel it (state=cancelled), or put a date (YYYY-MM-DD) in its hold reason for when it is due"})
	}
	if len(review) > 0 {
		out = append(out, Finding{ID: "review", Severity: "info",
			Message: fmt.Sprintf("%d ticket(s) in review for a day or more: %s", len(review), strings.Join(review, "; ")),
			Fix:     "swairm board: open the card, and land, bounce or message it"})
	}
	return out
}

// checkTicketOverlap: two open tickets whose scopes overlap wait on each other's locks unless a dep orders them.
func checkTicketOverlap(r *Repo) []Finding {
	ts := r.ticketsIn(Open)
	idx := byID(r.all())
	var out []Finding
	for i, a := range ts {
		for _, b := range ts[i+1:] {
			if dependsOn(a, b.ID, idx) || dependsOn(b, a.ID, idx) {
				continue
			}
			if x, y, ok := scopeOverlap(r, a, b); ok {
				out = append(out, Finding{ID: a.ID + "+" + b.ID, Severity: "info",
					Message: fmt.Sprintf("tickets %s and %s may build at once but their scopes overlap (%s, %s): one waits on the other's locks", a.ID, b.ID, x, y),
					Fix:     fmt.Sprintf("order them: swairm ticket set %s deps=%s (or narrow a scope)", b.ID, a.ID)})
			}
		}
	}
	return out
}

// scopeOverlap is the first pair of scope entries of a and b that overlap. A plain path the repository shares
// locks nothing (filesBusy).
func scopeOverlap(r *Repo, a, b *Ticket) (string, string, bool) {
	for _, x := range a.Scope {
		for _, y := range b.Scope {
			if r.neverLocked(x) || r.neverLocked(y) {
				continue
			}
			if scopesOverlap(x, y) {
				return x, y, true
			}
		}
	}
	return "", "", false
}

// dependsOn says whether t waits, directly or through other tickets, for the ticket id.
func dependsOn(t *Ticket, id string, idx map[string]*Ticket) bool {
	seen := map[string]bool{}
	var walk func(cur *Ticket) bool
	walk = func(cur *Ticket) bool {
		for _, d := range cur.Deps {
			if d == id {
				return true
			}
			if dt := idx[d]; dt != nil && !seen[d] {
				seen[d] = true
				if walk(dt) {
					return true
				}
			}
		}
		return false
	}
	return walk(t)
}

// checkTicketGateCheck: a ticket filed before gate checks were refused may still check with a command the gate
// runs, which makes every run of it the whole suite.
func checkTicketGateCheck(r *Repo) []Finding {
	var out []Finding
	for _, t := range r.ticketsIn(Open, Building, InReview, Hold) {
		for _, c := range t.Accept {
			if r.refuseGateChecks(&Ticket{ID: t.ID, Merges: t.Merges, Accept: Checks{c}}) == nil {
				continue
			}
			out = append(out, Finding{ID: t.ID + ":" + c.ID,
				Message: fmt.Sprintf("ticket %s: check %s runs `%s`, which the gate runs (the whole suite)", t.ID, c.ID, r.wholeSuite(c.Run)),
				Fix:     fmt.Sprintf("swairm ticket set %s accept.%s.run=\"<only this ticket's tests>\"", t.ID, c.ID)})
		}
	}
	return out
}
