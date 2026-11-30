package app

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// Focus: the owner picks the work to finish first, the way the board's filters pick tickets: by epic, type,
// milestone, area, label or ticket id ("epic:web-app label:backend", "id:m1-03"). While a focus is set, swairm
// start --next starts the unfinished tickets it matches, and the unlanded tickets they wait for, before any other
// ready ticket. Other work
// fills a lane only when none of them is ready, so no lane sits idle. A red base's fix and a ticket a live builder
// waits on still go first, and urgent tickets still go before everything. Terms of one kind widen for epic, type and
// milestone (either one) and narrow for areas and labels (all of them); kinds narrow each other, as on the board.
// One focus per repository: a new one replaces it, and it ends by itself once every ticket it matches has landed or
// been cancelled. It is the owner's. Urgent (urgent.go) is a focus on single tickets that also pauses all other
// work until they land.

type focusRec struct {
	Terms []string  `json:"terms"`
	Since time.Time `json:"since"`
}

var focusKinds = []string{"epic", "type", "milestone", "area", "label", "id"}

// focusAny: kinds a ticket holds one of, so two terms of the kind mean either.
var focusAny = map[string]bool{"epic": true, "type": true, "milestone": true, "id": true}

func (r *Repo) focusFile() string { return r.p("focus.json") }

func (r *Repo) focusTerms() []string {
	var f focusRec
	if readJSON(r.focusFile(), &f) != nil {
		return nil
	}
	return f.Terms
}

func focusVals(t *Ticket, kind string, areas map[string][]string) []string {
	switch kind {
	case "epic":
		return nonEmpty(t.Epic)
	case "type":
		return nonEmpty(t.Type)
	case "milestone":
		return nonEmpty(t.Milestone)
	case "area":
		return areasOf(t, areas)
	case "label":
		return t.Labels
	case "id":
		return []string{t.ID}
	}
	return nil
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// focusMatch says whether the terms pick a ticket.
func focusMatch(t *Ticket, terms []string, areas map[string][]string) bool {
	want := map[string][]string{}
	for _, x := range terms {
		k, v, _ := strings.Cut(x, ":")
		want[k] = append(want[k], v)
	}
	for k, ws := range want {
		vs := focusVals(t, k, areas)
		has := func(w string) bool {
			return slices.ContainsFunc(vs, func(v string) bool { return strings.EqualFold(v, w) })
		}
		if focusAny[k] && !slices.ContainsFunc(ws, has) || !focusAny[k] && !allOf(ws, has) {
			return false
		}
	}
	return true
}

func allOf(ws []string, f func(string) bool) bool {
	for _, w := range ws {
		if !f(w) {
			return false
		}
	}
	return true
}

// focus is the focus's terms and the tickets it puts first: the unfinished tickets it matches and the unlanded
// tickets they wait for. finished: it matches tickets and every one has landed or been cancelled.
func (r *Repo) focus(ts []*Ticket) (terms []string, first map[string]bool, finished bool) {
	terms = r.focusTerms()
	if len(terms) == 0 {
		return nil, nil, false
	}
	areas := loadConfig(r.Main).Areas // read each time: the daemon keeps a repository open for days
	matched, left := 0, 0
	first = closure(ts, func(t *Ticket) bool {
		if !focusMatch(t, terms, areas) {
			return false
		}
		matched++
		if t.State != Landed && t.State != Cancelled {
			left++
		}
		return true
	})
	return terms, first, matched > 0 && left == 0
}

// endFocusIfDone drops a finished focus; claimNext calls it under the claim lock.
func (r *Repo) endFocusIfDone(ts []*Ticket) map[string]bool {
	terms, first, finished := r.focus(ts)
	if finished {
		os.Remove(r.focusFile())
		r.event("FOCUS %s ended: every ticket it matches has landed", strings.Join(terms, " "))
		return nil
	}
	return first
}

// parseFocus turns what was typed into terms: kind:value, or a bare word that names an epic or else a ticket. Values are written the
// way tickets hold them, and a term no ticket matches is refused with the values in use.
func (r *Repo) parseFocus(ts []*Ticket, args []string) ([]string, error) {
	v := r.vocab(ts)
	areas := loadConfig(r.Main).Areas
	var out []string
	for _, a := range args {
		k, val, ok := strings.Cut(a, ":")
		if !ok {
			k, val = "epic", a
			if v.epics[strings.ToLower(a)] == "" && v.epics[slug(a)] == "" && slices.ContainsFunc(ts, func(t *Ticket) bool { return strings.EqualFold(t.ID, a) }) {
				k = "id"
			}
		}
		k = strings.TrimSuffix(strings.ToLower(k), "s")
		if k == "tag" {
			k = "label"
		}
		if !slices.Contains(focusKinds, k) {
			return nil, fmt.Errorf("REFUSED %q: a term is kind:value, kind one of %s", a, strings.Join(focusKinds, ", "))
		}
		val = strings.TrimSpace(val)
		switch k {
		case "epic":
			if id := v.epics[strings.ToLower(val)]; id != "" {
				val = id
			} else if id := v.epics[slug(val)]; id != "" {
				val = id
			}
		case "type", "label":
			val = slug(val)
		case "id":
			if i := slices.IndexFunc(ts, func(t *Ticket) bool { return strings.EqualFold(t.ID, val) }); i >= 0 {
				val = ts[i].ID
			}
		}
		if val == "" {
			return nil, fmt.Errorf("REFUSED %q has no value", a)
		}
		term := k + ":" + val
		if !slices.ContainsFunc(ts, func(t *Ticket) bool { return focusMatch(t, []string{term}, areas) }) {
			if k == "id" {
				return nil, fmt.Errorf("REFUSED no ticket %s", val)
			}
			return nil, fmt.Errorf("REFUSED no ticket has %s%s", term, inUse(focusInUse(ts, k, v, areas)))
		}
		if !slices.Contains(out, term) {
			out = append(out, term)
		}
	}
	return out, nil
}

func focusInUse(ts []*Ticket, kind string, v vocab, areas map[string][]string) []string {
	switch kind {
	case "epic":
		return keys(v.epics)
	case "label":
		return byCount(v.labels)
	case "type":
		return byCount(v.types)
	}
	seen := map[string]bool{}
	for _, t := range ts {
		for _, x := range focusVals(t, kind, areas) {
			seen[x] = true
		}
	}
	return sortedKeys(seen)
}

// cmdFocus: focus shows it, focus <term>... sets it, focus off ends it.
func cmdFocus(e *Env, r *Repo, who string, args []string) int {
	ts := r.all()
	if len(args) == 0 {
		terms, first, finished := r.focus(ts)
		if len(terms) == 0 || finished {
			e.say("NONE no focus. Set one: swairm focus epic:<e> label:<l> type:<t> area:<a> milestone:<m> id:<ticket>")
			return 0
		}
		e.say("FOCUS %s: %s first, before other ready work (swairm focus off)", strings.Join(terms, " "), focusCount(ts, first))
		return 0
	}
	if !ownerSession(who) {
		return e.fail(errors.New("REFUSED focus is the owner's to set, from the board or their own session"))
	}
	_, wasFirst, _ := r.focus(ts)
	if len(args) == 1 && (args[0] == "off" || args[0] == "none") {
		var was []string
		err := withLock(r.p("claim.lock"), func() error {
			was = r.focusTerms()
			return os.Remove(r.focusFile())
		})
		if len(was) == 0 || errors.Is(err, os.ErrNotExist) {
			e.say("NONE no focus was set")
			return 0
		}
		if err != nil {
			return e.fail(err)
		}
		r.event("FOCUS %s off (%s)", strings.Join(was, " "), who)
		for _, id := range sortedKeys(wasFirst) {
			r.note(id, "focus", "focus "+strings.Join(was, " ")+" ended")
		}
		e.say("UNFOCUSED %s: tickets start in the usual order", strings.Join(was, " "))
		return 0
	}
	terms, err := r.parseFocus(ts, args)
	if err != nil {
		return e.fail(err)
	}
	err = withLock(r.p("claim.lock"), func() error { return writeJSON(r.focusFile(), focusRec{Terms: terms, Since: time.Now()}) })
	if err != nil {
		return e.fail(err)
	}
	_, first, finished := r.focus(ts)
	if finished {
		os.Remove(r.focusFile())
		e.say("FINISHED every ticket with %s has landed: no focus set", strings.Join(terms, " "))
		return 0
	}
	r.event("FOCUS %s (%s)", strings.Join(terms, " "), who)
	t := strings.Join(terms, " ")
	for _, id := range sortedKeys(wasFirst) {
		if !first[id] {
			r.note(id, "focus", "no longer in the focus: it is now "+t)
		}
	}
	for _, id := range sortedKeys(first) {
		if !wasFirst[id] {
			r.note(id, "focus", "in the focus "+t+": it starts before other ready work")
		}
	}
	e.say("FOCUS %s: %s first, before other ready work (swairm focus off)", strings.Join(terms, " "), focusCount(ts, first))
	return 0
}

// focusCount says what a focus puts first, with what they wait for: "6 tickets (2 ready) start".
func focusCount(ts []*Ticket, first map[string]bool) string {
	idx := byID(ts)
	ready := 0
	for id := range first {
		if shown(idx[id], idx) == "ready" {
			ready++
		}
	}
	if len(first) == 1 {
		return fmt.Sprintf("1 ticket (%d ready) starts", ready)
	}
	return fmt.Sprintf("%d tickets (%d ready) start", len(first), ready)
}
