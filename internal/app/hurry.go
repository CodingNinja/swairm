package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Hurry: a ticket being built that another ticket's builder waits on holds up that builder. Once the wait has
// lasted hurry_after minutes, the supervisor tells the blocking ticket's builder, once: land what the acceptance
// lines need now, and file the rest as follow-ups (ticket new --follow-up), which go into the focus so they start
// first once it lands. Only a ticket's builder counts as held up: the owner's session waiting on a ticket is
// watching it, and such a ticket already starts first (awaitedSet). Acceptance lines still hold in full.

// defaultHurryAfter: minutes a builder waits before the ticket it waits on is told, long enough for a landing that
// is already under way.
const defaultHurryAfter = 2

// holdup is one building ticket that holds up a waiting builder: the waiter waits on it, or on a ticket (On) that
// needs it landed first.
type holdup struct {
	Blocker, Waiter, On, Cond string
	Since                     time.Time
}

func (r *Repo) holdups(ts []*Ticket) []holdup {
	idx := byID(ts)
	var out []holdup
	for _, w := range r.countingWaits() {
		if idx[w.Who] == nil {
			continue // not a ticket's builder
		}
		for _, c := range w.Conds {
			on := r.waitTarget(w.Who, c)
			if on == "" {
				continue
			}
			for id := range closure(ts, func(t *Ticket) bool { return t.ID == on }) {
				if id != w.Who && idx[id].State == Building {
					out = append(out, holdup{Blocker: id, Waiter: w.Who, On: on, Cond: c, Since: w.Since})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Blocker+out[i].Waiter < out[j].Blocker+out[j].Waiter
	})
	return out
}

// holdsUp names the builders the ticket holds up now, whatever the wait's length: "" when none.
func (r *Repo) holdsUp(ts []*Ticket, id string) string {
	var who []string
	for _, h := range r.holdups(ts) {
		if h.Blocker == id && !slices.Contains(who, h.Waiter) {
			who = append(who, h.Waiter)
		}
	}
	return strings.Join(who, ", ")
}

// hurried.json: what was told, by blocker, its start and waiter, so a builder hears it once, a daemon restart
// included. A fresh builder on the same ticket (a new start) is told again.
func (r *Repo) hurriedFile() string { return r.p("hurried.json") }

func hurryKey(h holdup, t *Ticket) string {
	return fmt.Sprintf("%s@%d<%s", h.Blocker, t.Started.Unix(), h.Waiter)
}

// hurry tells each building ticket that has held up a builder for hurry_after minutes to land what it has.
func (s *supervisor) hurry(now time.Time) {
	r := s.r
	if r.Cfg.HurryAfter < 0 {
		return
	}
	ts := r.all()
	idx := byID(ts)
	told := map[string]time.Time{}
	readJSON(r.hurriedFile(), &told)
	changed := false
	for k, at := range told {
		if now.Sub(at) > 7*24*time.Hour {
			delete(told, k)
			changed = true
		}
	}
	news := map[string][]holdup{}
	for _, h := range r.holdups(ts) {
		if now.Sub(h.Since) < time.Duration(r.Cfg.HurryAfter)*time.Minute {
			continue
		}
		k := hurryKey(h, idx[h.Blocker])
		if _, ok := told[k]; ok {
			continue
		}
		told[k] = now
		changed = true
		news[h.Blocker] = append(news[h.Blocker], h)
	}
	var ids []string
	for id := range news {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var who []string
		for _, h := range news[id] {
			w := fmt.Sprintf("%s has waited %s for you (%s)", h.Waiter, ago(now.Sub(h.Since)), h.Cond)
			if h.On != id {
				w = fmt.Sprintf("%s has waited %s on %s, which needs you landed", h.Waiter, ago(now.Sub(h.Since)), h.On)
			}
			if !slices.Contains(who, w) {
				who = append(who, w)
			}
		}
		r.tell("swairm", id, "HURRY "+strings.Join(who, "; ")+". Land what your acceptance lines need now: swairm save, then swairm done. "+
			"Leave out the rest and file each part: swairm ticket new --follow-up --title \"...\" --brief \"what is left, where, and what you found\" (it is focused and starts once you land). "+
			"Every acceptance line still must hold; if swairm done is already running, carry on.")
		r.event("HURRY %s: %s", id, strings.Join(who, "; "))
		s.e.say("HURRY %s", id)
	}
	if changed {
		writeJSON(r.hurriedFile(), told)
	}
}

// followUp makes a new ticket the builder's follow-up: it waits for the builder's ticket and joins its feature and
// milestone. It returns the builder's ticket.
func (r *Repo) followUp(who string, t *Ticket) (*Ticket, error) {
	p, err := r.load(who)
	if err != nil || p.State != Building {
		return nil, errors.New("REFUSED --follow-up is for a builder: run it in your ticket's worktree, and it follows that ticket")
	}
	if !slices.Contains(t.Deps, p.ID) {
		t.Deps = append(t.Deps, p.ID)
	}
	t.Epic = cmp.Or(t.Epic, p.Epic)
	t.Milestone = cmp.Or(t.Milestone, p.Milestone)
	return p, nil
}

// focusFollowUp adds the follow-up to the focus as id:<new> while its parent holds a builder up, so it starts first
// once the parent lands; the group ends by itself when it lands. It returns who waits, "" when it was not added.
func (r *Repo) focusFollowUp(p, t *Ticket) string {
	waiters := r.holdsUp(r.all(), p.ID)
	if waiters == "" {
		return ""
	}
	terms := []string{"id:" + t.ID}
	withLock(r.p("claim.lock"), func() error {
		ts := r.all()
		gs, _ := r.focus(ts)
		now := groupTerms(gs)
		if !slices.ContainsFunc(now, func(g []string) bool { return sameTerms(g, terms) }) {
			now = append(now, terms)
		}
		return r.writeFocus(now)
	})
	r.event("FOCUS + id:%s (follow-up of %s, which %s waits on)", t.ID, p.ID, waiters)
	r.note(t.ID, "focus", fmt.Sprintf("in the focus: a follow-up of %s, which %s waits on; it starts before other ready work once %s lands", p.ID, waiters, p.ID))
	return waiters
}
