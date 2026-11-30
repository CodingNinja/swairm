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
// fills a lane only when none of them is ready, so no lane sits idle. A red base's fix and a ticket someone waits on
// (wait.go's awaitedSet) still go first, and urgent tickets still go before everything. Terms of one kind widen for epic, type and
// milestone (either one) and narrow for areas and labels (all of them); kinds narrow each other, as on the board.
// A focus is a list of groups, each a set of terms like one filter selection; a ticket is in it when any group picks
// it. Setting a focus adds a group (the board's Focus buttons add to what is focused), and each group ends by
// itself once every ticket it matches has landed or been cancelled. It is the owner's. Urgent (urgent.go) is a focus
// on single tickets that also pauses all other work until they land.

type focusRec struct {
	Groups [][]string `json:"groups"`
	Terms  []string   `json:"terms,omitempty"` // a focus written before groups: one group
	Since  time.Time  `json:"since"`
}

var focusKinds = []string{"epic", "type", "milestone", "area", "label", "id"}

// focusAny: kinds a ticket holds one of, so two terms of the kind mean either.
var focusAny = map[string]bool{"epic": true, "type": true, "milestone": true, "id": true}

func (r *Repo) focusFile() string { return r.p("focus.json") }

func (r *Repo) focusGroups() [][]string {
	var f focusRec
	if readJSON(r.focusFile(), &f) != nil {
		return nil
	}
	if len(f.Groups) == 0 && len(f.Terms) > 0 {
		return [][]string{f.Terms}
	}
	return f.Groups
}

// writeFocus keeps the groups; none removes the focus.
func (r *Repo) writeFocus(gs [][]string) error {
	if len(gs) == 0 {
		err := os.Remove(r.focusFile())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return writeJSON(r.focusFile(), focusRec{Groups: gs, Since: time.Now()})
}

// sameTerms: two groups with the same terms, in any order.
func sameTerms(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x string) bool { return !slices.Contains(b, x) })
}

// focusWords is the groups as the agent reads them: "epic:web-app, label:backend area:ui".
func focusWords(gs [][]string) string {
	var out []string
	for _, g := range gs {
		out = append(out, strings.Join(g, " "))
	}
	return strings.Join(out, ", ")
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

// focusGroup is one group of a focus and the tickets it puts first: the unfinished tickets it matches and the
// unlanded tickets they wait for. Finished: it matches tickets and every one has landed or been cancelled.
type focusGroup struct {
	Terms    []string
	First    map[string]bool
	Finished bool
}

func (r *Repo) focusAll(ts []*Ticket) []focusGroup {
	gs := r.focusGroups()
	if len(gs) == 0 {
		return nil
	}
	areas := loadConfig(r.Main).Areas // read each time: the daemon keeps a repository open for days
	var out []focusGroup
	for _, terms := range gs {
		matched, left := 0, 0
		first := closure(ts, func(t *Ticket) bool {
			if !focusMatch(t, terms, areas) {
				return false
			}
			matched++
			if t.State != Landed && t.State != Cancelled {
				left++
			}
			return true
		})
		out = append(out, focusGroup{terms, first, matched > 0 && left == 0})
	}
	return out
}

// focus is the groups still going and every ticket they put first.
func (r *Repo) focus(ts []*Ticket) (gs []focusGroup, first map[string]bool) {
	first = map[string]bool{}
	for _, g := range r.focusAll(ts) {
		if g.Finished {
			continue
		}
		gs = append(gs, g)
		for id := range g.First {
			first[id] = true
		}
	}
	return gs, first
}

func groupTerms(gs []focusGroup) [][]string {
	var out [][]string
	for _, g := range gs {
		out = append(out, g.Terms)
	}
	return out
}

// endFocusIfDone drops the finished groups; claimNext calls it under the claim lock.
func (r *Repo) endFocusIfDone(ts []*Ticket) map[string]bool {
	all := r.focusAll(ts)
	gs, first := r.focus(ts)
	if len(gs) < len(all) {
		for _, g := range all {
			if g.Finished {
				r.event("FOCUS %s ended: every ticket it matches has landed", strings.Join(g.Terms, " "))
			}
		}
		r.writeFocus(groupTerms(gs))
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

// cmdFocus: focus shows it, focus <term>... adds a group, focus off <term>... removes that group, focus off ends it.
func cmdFocus(e *Env, r *Repo, who string, args []string) int {
	ts := r.all()
	if len(args) == 0 {
		gs, first := r.focus(ts)
		if len(gs) == 0 {
			e.say("NONE no focus. Add one: swairm focus epic:<e> label:<l> type:<t> area:<a> milestone:<m> id:<ticket>")
			return 0
		}
		e.say("FOCUS %s: %s first, before other ready work (swairm focus off [terms])", focusWords(groupTerms(gs)), focusCount(ts, first))
		return 0
	}
	if !ownerSession(who) {
		return e.fail(errors.New("REFUSED focus is the owner's to set, from the board or their own session"))
	}
	_, wasFirst := r.focus(ts)
	off := args[0] == "off" || args[0] == "none"
	var terms []string
	if !off || len(args) > 1 {
		var err error
		if terms, err = r.parseFocus(ts, args[map[bool]int{true: 1}[off]:]); err != nil {
			return e.fail(err)
		}
	}
	var was, now [][]string
	err := withLock(r.p("claim.lock"), func() error {
		was = groupTerms(func() []focusGroup { gs, _ := r.focus(ts); return gs }())
		switch {
		case off && terms == nil:
			now = nil
		case off:
			now = slices.DeleteFunc(slices.Clone(was), func(g []string) bool { return sameTerms(g, terms) })
		case slices.ContainsFunc(was, func(g []string) bool { return sameTerms(g, terms) }):
			now = was
		default:
			now = append(slices.Clone(was), terms)
		}
		return r.writeFocus(now)
	})
	if err != nil {
		return e.fail(err)
	}
	gs, first := r.focus(ts)
	switch {
	case off && len(was) == 0:
		e.say("NONE no focus was set")
		return 0
	case off && len(now) == len(was):
		return e.fail(fmt.Errorf("NONE no focus on %s (focused: %s)", strings.Join(terms, " "), focusWords(was)))
	case off:
		r.event("FOCUS %s off (%s)", map[bool]string{true: focusWords(was), false: strings.Join(terms, " ")}[terms == nil], who)
	case len(now) == len(was) && slices.ContainsFunc(was, func(g []string) bool { return sameTerms(g, terms) }):
		// already focused: say so below
	case !slices.ContainsFunc(groupTerms(gs), func(g []string) bool { return sameTerms(g, terms) }):
		r.writeFocus(groupTerms(gs))
		e.say("FINISHED every ticket with %s has landed: not added", strings.Join(terms, " "))
		return 0
	default:
		r.event("FOCUS + %s (%s)", strings.Join(terms, " "), who)
	}
	t, ended := focusWords(groupTerms(gs)), focusWords(was)
	if off && terms != nil {
		ended = strings.Join(terms, " ")
	}
	for _, id := range sortedKeys(wasFirst) {
		if !first[id] {
			r.note(id, "focus", map[bool]string{true: "focus " + ended + " ended", false: "no longer in the focus: it is now " + t}[len(gs) == 0])
		}
	}
	for _, id := range sortedKeys(first) {
		if !wasFirst[id] {
			r.note(id, "focus", "in the focus "+t+": it starts before other ready work")
		}
	}
	if len(gs) == 0 {
		e.say("UNFOCUSED %s: tickets start in the usual order", ended)
		return 0
	}
	e.say("FOCUS %s: %s first, before other ready work (swairm focus off [terms])", t, focusCount(ts, first))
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
