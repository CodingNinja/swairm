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

// Hurry: a ticket being built holds up another ticket when that ticket's builder waits on it (decision 0043), or
// when a ticket that has not started is kept back by it: it needs it landed, through its deps, or it wants files it
// holds (decision 0050). Once that has lasted hurry_after minutes, and the blocking ticket has been building for
// minBuild (decision 0061), the supervisor tells its builder, in the tone of the most pressing ticket it holds up:
//
//   - focused (a focused ticket, or any other waiting builder, which holds a lane idle): finish the core change,
//     stop writing and running extra tests and heavy builds, file the rest as follow-ups.
//   - normal (only plain tickets wait): BLOCKING, how many wait; work fast and file non-critical parts as
//     follow-ups. Once per start, and only when it was told nothing yet.
//
// Focused work is told once per held ticket and start, so a ticket that becomes focused is told again.
// A builder already told to wrap up for its context is told neither: it ends now, and the builder that takes
// over hears it.
// The done summary says what was left out, and the held ticket's builder is shown it (handOff). Follow-ups of a
// ticket holding up focused work go into the focus. The owner's session waiting on a ticket is watching
// it, and such a ticket already starts first (awaitedSet). A follow-up holds nothing up: it waits for its parent
// by design. Acceptance lines still hold in full: swairm done enforces them.

// defaultHurryAfter: minutes a ticket is held up before the ticket holding it is told, long enough for a landing
// that is already under way.
const defaultHurryAfter = 2

// minBuild: how long a builder works on its ticket before it is told to hurry, whatever the tone (decision 0061).
// Sooner, it has nothing to land yet, so wrapping up would only file the whole ticket as follow-ups.
const minBuild = 10 * time.Minute

// Tones, most pressing first.
const (
	toneFocused = "focused"
	toneNormal  = "normal"
)

func toneRank(t string) int { return slices.Index([]string{toneFocused, toneNormal}, t) }

// holdup is one building ticket that holds up another. Wait: the waiter's builder waits on it (Cond), or on a
// ticket (On) that needs it landed first. Otherwise the waiter has not started and is kept back through its deps
// (On is the dep it needs) or by the files the blocker holds (Files). Tone is how pressing it is.
type holdup struct {
	Blocker, Waiter, On, Cond, Tone string
	Wait, Files                     bool
	Since                           time.Time // zero unless Wait: the supervisor keeps a held ticket's clock (heldSince)
}

func (r *Repo) holdups(ts []*Ticket) []holdup {
	idx := byID(ts)
	var out []holdup
	for _, w := range r.countingWaits() {
		if idx[w.Who] == nil {
			continue // not a ticket's builder
		}
		tone := toneFocused
		for _, c := range w.Conds {
			on := r.waitTarget(w.Who, c)
			if on == "" {
				continue
			}
			for id := range closure(ts, func(t *Ticket) bool { return t.ID == on }) {
				if id != w.Who && idx[id].State == Building {
					out = append(out, holdup{Blocker: id, Waiter: w.Who, On: on, Cond: c, Tone: tone, Wait: true, Since: w.Since})
				}
			}
		}
	}
	out = append(out, r.heldUp(ts)...)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Blocker+out[i].Waiter < out[j].Blocker+out[j].Waiter
	})
	return out
}

// heldUp: the tickets that have not started, and the building tickets that keep each back.
func (r *Repo) heldUp(ts []*Ticket) []holdup {
	idx := byID(ts)
	_, foc := r.focus(ts)
	h := r.holdersOf(ts)
	locks := r.locks(h.live)
	var out []holdup
	for _, t := range ts {
		if t.State != Open || t.FollowUpOf != "" {
			continue
		}
		tone := toneNormal
		if foc[t.ID] {
			tone = toneFocused
		}
		seen := map[string]bool{}
		for _, d := range t.Deps {
			for id := range closure(ts, func(x *Ticket) bool { return x.ID == d }) {
				if !seen[id] && id != t.ID && idx[id].State == Building {
					seen[id] = true
					out = append(out, holdup{Blocker: id, Waiter: t.ID, On: d, Tone: tone})
				}
			}
		}
		if shown(t, idx) != "ready" {
			continue
		}
		if o := r.filesBusy(t, h, locks); o != "" && !seen[o] && idx[o] != nil && idx[o].State == Building {
			out = append(out, holdup{Blocker: o, Waiter: t.ID, On: o, Tone: tone, Files: true})
		}
	}
	return out
}

// holdsUp names the tickets the ticket holds up now that are focused or a waiting builder, whatever the
// wait's length: "" when none. Its follow-ups go into the focus only then.
func (r *Repo) holdsUp(ts []*Ticket, id string) string {
	var who []string
	for _, h := range r.holdups(ts) {
		if h.Blocker == id && h.Tone != toneNormal && !slices.Contains(who, h.Waiter) {
			who = append(who, h.Waiter)
		}
	}
	return strings.Join(who, ", ")
}

// hurried.json: what was told, by blocker, its start, tone and waiter, so a builder hears it once, a daemon restart
// included. A fresh builder on the same ticket (a new start) is told again.
func (r *Repo) hurriedFile() string { return r.p("hurried.json") }

func hurryKey(h holdup, t *Ticket) string {
	return fmt.Sprintf("%s@%d!%s<%s", h.Blocker, t.Started.Unix(), h.Tone, h.Waiter)
}

// says is one clause naming who is held up, how long, and by what.
func (h holdup) says(d time.Duration) string {
	label := h.Waiter
	if !h.Wait && h.Tone != toneNormal {
		label += " (" + h.Tone + ")"
	}
	switch {
	case h.Wait && h.On != h.Blocker:
		return fmt.Sprintf("%s has waited %s on %s, which needs you landed", label, ago(d), h.On)
	case h.Wait:
		return fmt.Sprintf("%s has waited %s for you (%s)", label, ago(d), h.Cond)
	case h.Files:
		return fmt.Sprintf("%s has waited %s to start: you hold files it changes", label, ago(d))
	case h.On == h.Blocker:
		return fmt.Sprintf("%s has waited %s to start: it needs you landed", label, ago(d))
	}
	return fmt.Sprintf("%s has waited %s to start: it needs %s, which needs you landed", label, ago(d), h.On)
}

const (
	followUpCmd = `swairm ticket new --follow-up --title "..." --brief "what is left, where, and what you found" [--takes <acceptance id>]`
	passedOn    = "Say in swairm done's summary what you left out or did not verify: it is passed to whoever waits on you."
)

// hurryText is the message for the most pressing tone among the blocker's new holdups.
func hurryText(tone string, who []string) string {
	head := strings.Join(who, "; ")
	switch tone {
	case toneFocused:
		return "HURRY focused: " + head + ". Wrap up soon: write the core change your acceptance lines need, then stop writing more tests and running " +
			"long or heavy builds unless your acceptance needs them (swairm done runs every acceptance check itself). Do not stop short of your " +
			"acceptance lines. File what is left (" + followUpCmd + "): it is focused and starts once you land. " + passedOn +
			" If swairm done is already running, carry on."
	}
	return ""
}

// hurry tells each building ticket that has held up another ticket for hurry_after minutes to land what it has.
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
	// A builder told to wrap up saves and ends now: a word to hurry as well only costs it a turn. Its ticket is not
	// marked as told, so the builder that takes over hears it.
	wrapping := map[string]bool{}
	for _, x := range s.agents {
		if x.a.Warned && x.a.Ticket != "" {
			wrapping[x.a.Ticket] = true
		}
	}
	toldBefore := func(b *Ticket) bool { // told anything this start, before this pass
		p := fmt.Sprintf("%s@%d!", b.ID, b.Started.Unix())
		for k, at := range told {
			if strings.HasPrefix(k, p) && at.Before(now) {
				return true
			}
		}
		return false
	}
	// A held ticket's clock starts when the supervisor first sees it held, and stops once it is not.
	since := map[string]time.Time{}
	news := map[string][]holdup{}
	waiting := map[string][]string{} // every plain ticket a blocker holds up now
	for _, h := range r.holdups(ts) {
		if !h.Wait {
			k := h.Blocker + "<" + h.Waiter
			h.Since = cmp.Or(s.heldSince[k], now)
			since[k] = h.Since
			if h.Tone == toneNormal && !slices.Contains(waiting[h.Blocker], h.Waiter) {
				waiting[h.Blocker] = append(waiting[h.Blocker], h.Waiter)
			}
		}
		if now.Sub(h.Since) < time.Duration(r.Cfg.HurryAfter)*time.Minute || now.Sub(idx[h.Blocker].Started) < minBuild || wrapping[h.Blocker] {
			continue
		}
		k := hurryKey(h, idx[h.Blocker])
		if _, ok := told[k]; ok {
			continue
		}
		news[h.Blocker] = append(news[h.Blocker], h)
	}
	s.heldSince = since
	var ids []string
	for id := range news {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		b := idx[id]
		tone := toneNormal
		for _, h := range news[id] {
			if toneRank(h.Tone) < toneRank(tone) {
				tone = h.Tone
			}
		}
		if tone == toneNormal && toldBefore(b) {
			for _, h := range news[id] { // already told this start: plain tickets are only noted
				told[hurryKey(h, b)] = now
			}
			changed = true
			continue
		}
		var who []string
		for _, h := range news[id] {
			told[hurryKey(h, b)] = now
			if h.Tone == toneNormal {
				continue
			}
			if w := h.says(now.Sub(h.Since)); !slices.Contains(who, w) {
				who = append(who, w)
			}
		}
		changed = true
		if tone == toneNormal {
			ws := waiting[id]
			sort.Strings(ws)
			n := fmt.Sprintf("%d tickets cannot", len(ws))
			if len(ws) == 1 {
				n = "1 ticket cannot"
			}
			r.tell("swairm", id, fmt.Sprintf("BLOCKING %s start until you land: %s. Work fast. If many wait, file the parts "+
				"that are not critical (extra tests, polish) with %s so they can start sooner.", n, strings.Join(ws, ", "), followUpCmd))
			r.event("BLOCKING %s: %s wait", id, strings.Join(ws, ", "))
			s.e.say("BLOCKING %s", id)
			continue
		}
		r.tell("swairm", id, hurryText(tone, who))
		r.event("HURRY %s %s: %s", tone, id, strings.Join(who, "; "))
		s.e.say("HURRY %s %s", tone, id)
	}
	if changed {
		writeJSON(r.hurriedFile(), told)
	}
}

// handOff is what a ticket told to hurry for `who` left out: its last note (its done summary once landed) and its
// follow-ups still to land. Nothing when it was not hurried for `who`.
func (r *Repo) handOff(blocker, who string, idx map[string]*Ticket) []string {
	if !slices.Contains(r.hurriedFor(who), blocker) {
		return nil
	}
	b := idx[blocker]
	if b == nil {
		return nil
	}
	var out []string
	if n := len(b.Log); n > 0 {
		out = append(out, fmt.Sprintf("HANDOFF %s was told to hurry for you; its summary: %s", blocker, b.Log[n-1].Text))
	} else {
		out = append(out, fmt.Sprintf("HANDOFF %s was told to hurry for you", blocker))
	}
	var fus []string
	for _, t := range idx {
		if t.FollowUpOf == blocker && t.State != Landed && t.State != Cancelled {
			fus = append(fus, fmt.Sprintf("%s (%s)", t.ID, t.Title))
		}
	}
	if len(fus) > 0 {
		sort.Strings(fus)
		out = append(out, "  left for follow-ups: "+strings.Join(fus, ", "))
	}
	return out
}

// hurriedFor names the tickets told to hurry (focused) for `who`, in id order.
func (r *Repo) hurriedFor(who string) []string {
	told := map[string]time.Time{}
	readJSON(r.hurriedFile(), &told)
	var out []string
	for k := range told {
		b, rest, _ := strings.Cut(k, "@")
		_, tw, _ := strings.Cut(rest, "!")
		if tw == toneFocused+"<"+who && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	sort.Strings(out)
	return out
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
	t.FollowUpOf = p.ID
	return p, nil
}

// takeChecks copies the acceptance lines ids of the builder's ticket p onto its follow-up t, which must then pass
// them. p keeps at least one line of its own: a builder hands off what is left, never the whole ticket.
func takeChecks(p, t *Ticket, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	var moved Checks
	for _, id := range ids {
		i := slices.IndexFunc(p.Accept, func(c Check) bool { return c.ID == id })
		if i < 0 {
			return fmt.Errorf("REFUSED --takes %s: %s has no acceptance line %s (swairm ticket show %s)", id, p.ID, id, p.ID)
		}
		moved = append(moved, p.Accept[i])
	}
	if len(moved) >= len(p.Accept) {
		return fmt.Errorf("REFUSED --takes would leave %s no acceptance line: keep the core one, land it, and move the rest", p.ID)
	}
	for _, c := range moved {
		t.Accept = append(t.Accept, Check{ID: nextCheckID(t), Text: c.Text, Run: c.Run})
	}
	return nil
}

// moveChecks takes the lines ids, now on follow-up t, off the builder's ticket, with their results, and records
// the move on both tickets.
func (r *Repo) moveChecks(parent string, t *Ticket, ids []string) {
	var texts []string
	r.update(parent, func(p *Ticket) error {
		for _, id := range ids {
			if i := slices.IndexFunc(p.Accept, func(c Check) bool { return c.ID == id }); i >= 0 {
				p.Moved = append(p.Moved, MovedCheck{ID: id, Text: p.Accept[i].Text, To: t.ID})
				texts = append(texts, id+" "+oneLine(p.Accept[i].Text, 80))
				p.Accept = slices.Delete(p.Accept, i, i+1)
			}
		}
		p.Results = slices.DeleteFunc(p.Results, func(x Result) bool { return slices.Contains(ids, x.ID) })
		return nil
	})
	r.event("MOVED %s %s to %s", parent, strings.Join(ids, ","), t.ID)
	r.note(parent, "moved", "its builder moved acceptance "+strings.Join(texts, "; ")+" to follow-up "+t.ID)
	r.note(t.ID, "took", "took acceptance "+strings.Join(texts, "; ")+" from "+parent)
}

// focusFollowUp adds the follow-up to the focus as id:<new> while its parent holds up focused work or a
// waiting builder, so it starts first once the parent lands; the group ends by itself when it lands. It returns who
// waits, "" when it was not added.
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
