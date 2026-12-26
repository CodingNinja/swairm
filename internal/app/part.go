package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A part is some of the project's tickets, built on a paired machine on a line of their own and merged back by a
// merge ticket (decision 0097). This file is what the machine that keeps the project records of its parts, and
// which tickets make one.

// A part's states. Home: its tickets are back and its merge has not landed.
const (
	partSending = "sending"
	partOut     = "out"
	partHome    = "home"
)

// partMark is a part of the project that the machine On builds.
type partMark struct {
	On      string            `json:"on"`
	Since   time.Time         `json:"since,omitzero"`
	Move    string            `json:"move,omitempty"` // the move that took it there
	Terms   []string          `json:"terms,omitempty"`
	What    string            `json:"what,omitempty"` // its name when the supervisor spread it, "feature <id>"; one sent by hand goes by its terms
	Tickets []string          `json:"tickets,omitempty"`
	Was     map[string]string `json:"was,omitempty"`   // each ticket's state before it went away, to give a send up
	Fork    string            `json:"fork,omitempty"`  // the base's commit its line left at
	Block   int               `json:"block,omitempty"` // the numbers its machine names new things with (newBlock)
	Lanes   int               `json:"lanes,omitempty"`
	State   string            `json:"state,omitempty"` // partSending, partOut or partHome
	Merge   string            `json:"merge,omitempty"` // its merge ticket, once it is home
	Tip     string            `json:"tip,omitempty"`   // its line's tip as last fetched
	After   int               `json:"after,omitempty"` // the last notification fetched
	Seen    time.Time         `json:"seen,omitzero"`   // when its machine last answered
	At      time.Time         `json:"at,omitzero"`     // that answer's time by its machine's clock: the next one brings what changed since
	Err     string            `json:"err,omitempty"`   // why it did not answer the last time it was asked
	Idle    time.Time         `json:"idle,omitzero"`   // since when nothing is left to do there
}

// partName is what a part is called wherever it is named: what it was given, or its terms.
func partName(what string, terms []string) string { return cmp.Or(what, strings.Join(terms, " ")) }

// parts are the project's parts that other machines build or that wait for their merge, sorted by machine.
func (r *Repo) parts() []partMark {
	var ps []partMark
	_ = readJSON(r.p("parts.json"), &ps)
	return ps
}

// part is the part the machine builds: a machine builds one part of a project at a time.
func (r *Repo) part(machine string) (partMark, bool) {
	for _, p := range r.parts() {
		if p.On == machine {
			return p, true
		}
	}
	return partMark{}, false
}

// setPart changes the machine's part under the parts lock. fn gets a mark with only On set when there is none;
// nothing is written when it returns an error.
func (r *Repo) setPart(machine string, fn func(*partMark) error) error {
	return r.editParts(func(ps []partMark) ([]partMark, error) {
		i := slices.IndexFunc(ps, func(p partMark) bool { return p.On == machine })
		if i < 0 {
			ps, i = append(ps, partMark{On: machine}), len(ps)
		}
		if err := fn(&ps[i]); err != nil {
			return nil, err
		}
		ps[i].On = machine
		return ps, nil
	})
}

// dropPart forgets the machine's part.
func (r *Repo) dropPart(machine string) {
	_ = r.editParts(func(ps []partMark) ([]partMark, error) {
		return slices.DeleteFunc(ps, func(p partMark) bool { return p.On == machine }), nil
	})
}

func (r *Repo) editParts(fn func([]partMark) ([]partMark, error)) error {
	return withLock(r.p("parts.lock"), func() error {
		var ps []partMark
		// A record that cannot be read is not written over: it is all that says which tickets are where.
		if f := r.p("parts.json"); fileExists(f) {
			if err := readJSON(f, &ps); err != nil {
				return fmt.Errorf("parts.json: %w", err)
			}
		}
		ps, err := fn(ps)
		if err != nil {
			return err
		}
		slices.SortFunc(ps, func(a, b partMark) int { return strings.Compare(a.On, b.On) })
		return writeJSON(r.p("parts.json"), ps)
	})
}

// partRef is where the commits of the line the machine builds its part on are kept here.
func partRef(machine string) string { return "refs/swairm/part/" + machine }

// partGuest says whether this machine builds a part of the project for another one (For), not all of it.
func (r *Repo) partGuest() (guestMark, bool) {
	var g guestMark
	if readJSON(r.p("guest.json"), &g) != nil || g.For == "" || !g.Part {
		return guestMark{}, false
	}
	return g, true
}

// partSet is the tickets the terms send as a part, sorted: the ones they match that are ready, waiting, on hold or
// being built, and the unfinished tickets those wait for, the ones on hold too. A match in review stays home. It is
// refused when a ticket of the part waits for one in review, as nothing that lands on the base after the part left
// reaches its line, and when one is away already.
func partSet(ts []*Ticket, terms []string, areas map[string][]string) ([]string, error) {
	idx := byID(ts)
	set := closureOf(ts, func(t *Ticket) bool {
		return (t.State == Open || t.State == Hold || t.State == Building || t.State == Away) && focusMatch(t, terms, areas)
	}, true)
	ids := sortedKeys(set)
	var review, away []string
	for _, id := range ids {
		t := idx[id]
		if t.State == Away {
			away = append(away, id+" (on "+t.On+")")
			continue
		}
		for _, d := range t.Deps {
			if dt := idx[d]; dt != nil && dt.State == InReview {
				review = append(review, id+" waits for "+d)
			}
		}
	}
	if len(away) > 0 {
		return nil, fmt.Errorf("REFUSED away already: %s", strings.Join(away, ", "))
	}
	if len(review) > 0 {
		return nil, fmt.Errorf("REFUSED in review here, and what lands here after the part left does not reach it: %s", strings.Join(review, ", "))
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("NONE no ticket that is ready, waiting, on hold or being built matches %s", strings.Join(terms, " "))
	}
	return ids, nil
}
