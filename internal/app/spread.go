package app

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Spreading by itself (decision 0097): for a repository whose swairm.json names machines in spread, the supervisor
// sends each one a feature when it builds no part of the project. The choice is a plain rule, the feature with the
// most tickets that can go: it does not judge which feature gains most. The owner sends any other part by hand.

// spreadRetry: a machine that refused a part, or could not take it, is asked again after this long.
const spreadRetry = 10 * time.Minute

// spreadWait is a send by itself that was refused. spread.json holds the last one of each machine, by its name.
type spreadWait struct {
	Why string    `json:"why"`
	At  time.Time `json:"at"`
}

func (r *Repo) spreadWaits() map[string]spreadWait {
	ws := map[string]spreadWait{}
	_ = readJSON(r.p("spread.json"), &ws)
	return ws
}

// spreadNow is what would be sent by itself now: the machine and the tickets, or why there is nothing. It changes
// nothing. Only the daemon knows which machines answer (peerAt).
func (r *Repo) spreadNow(ts []*Ticket) (machine string, ids []string, why string) {
	if len(r.Cfg.Spread) == 0 {
		return "", nil, "spread names no machine"
	}
	if r.paused() {
		return "", nil, "the project is built on another machine, or on its way to one"
	}
	if g := r.guestOf(); g != "" {
		return "", nil, "the project is built here for " + g
	}
	if machine, why = r.spreadMachine(); machine == "" {
		return "", nil, why
	}
	// The owner's focus lands first, and a part lands only with its merge: what is in it stays, as what someone waits for.
	_, stay := r.focus(ts)
	for id := range r.awaitedSet(ts) {
		stay[id] = true
	}
	if ids, why = spreadSet(ts, stay, r.Cfg.SpreadMin); ids == nil {
		return "", nil, why
	}
	return machine, ids, ""
}

// spreadMachine is the first machine of spread, by name, that can be sent a part now, or why none can. The supervisor
// asks on every pass: it reads a few small files and asks no machine anything.
func (r *Repo) spreadMachine() (name, why string) {
	paired := peers()
	var names, whys []string
	for n := range r.Cfg.Spread {
		names = append(names, n)
	}
	slices.Sort(names)
	waits := r.spreadWaits()
	for _, n := range names {
		_, known := paired[n]
		_, busy := r.part(n)
		switch {
		case !known:
			whys = append(whys, n+" is not paired")
		case busy:
			whys = append(whys, n+" has a part already")
		case !peerUp(n):
			whys = append(whys, n+" does not answer")
		case time.Since(waits[n].At) < spreadRetry:
			whys = append(whys, n+" was asked less than "+ago(spreadRetry)+" ago")
		default:
			return n, ""
		}
	}
	return "", strings.Join(whys, ", ")
}

// spreadSet is the largest set of one feature's tickets that can leave: ready or waiting, less those that
// stay (awaited, or in the focus) and those that wait for an unfinished ticket outside the set. Sets of one size: the
// first feature by id. Fewer than least tickets are none.
func spreadSet(ts []*Ticket, stay map[string]bool, least int) (ids []string, why string) {
	idx, sets := byID(ts), map[string]map[string]bool{}
	for _, t := range ts {
		if f := strings.ToLower(t.Epic); f != "" && t.State == Open && !stay[t.ID] {
			if sets[f] == nil {
				sets[f] = map[string]bool{}
			}
			sets[f][t.ID] = true
		}
	}
	features := make([]string, 0, len(sets))
	for f := range sets {
		features = append(features, f)
	}
	slices.Sort(features)
	feature := ""
	for _, f := range features {
		set := sets[f]
		stays := func(d string) bool { return !set[d] && (idx[d] == nil || idx[d].State != Landed) }
		for dropped := true; dropped; {
			dropped = false
			for id := range set {
				if slices.ContainsFunc(idx[id].Deps, stays) {
					delete(set, id)
					dropped = true
				}
			}
		}
		if len(set) > len(sets[feature]) {
			feature = f
		}
	}
	if n := len(sets[feature]); n < least {
		return nil, fmt.Sprintf("no feature has %d tickets that can go (the most: %d)", least, n)
	}
	return sortedKeys(sets[feature]), ""
}

// spread sends a feature to a machine when there is one to send. It is sent in a goroutine of its own, with its own
// copy of the repository, as a worktree_reset runs: a send can take minutes, and the passes go on. Until it has ended
// the lanes here start none of its tickets.
func (s *supervisor) spread() {
	if len(s.r.Cfg.Spread) == 0 || s.spreading != nil {
		return
	}
	machine, ids, _ := s.r.spreadNow(s.r.all())
	if machine == "" {
		return
	}
	r, said := *s.r, make(chan string, 1)
	s.spreading, s.leaving = said, map[string]bool{}
	for _, id := range ids {
		s.leaving[id] = true
	}
	go func() { said <- r.spreadTo(machine, ids) }()
}

// spreadEnded says how a send by itself ended, once it has. wait: wait for it (a restart: a send cut off would hold
// its tickets until it is given up).
func (s *supervisor) spreadEnded(wait bool) {
	if s.spreading == nil {
		return
	}
	var said string
	if wait {
		said = <-s.spreading
	} else {
		select {
		case said = <-s.spreading:
		default:
			return
		}
	}
	s.spreading, s.leaving = nil, nil
	s.e.say("%s", said)
}

// spreadTo sends one feature's tickets to the machine, as swairm send does, and gives what the daemon's log says of
// it. The owner is told of a part that went; a refusal is kept for status, and until it is tried again.
func (r *Repo) spreadTo(machine string, ids []string) string {
	id := ""
	if t, err := r.load(ids[0]); err == nil {
		id = t.Epic
	}
	name := id
	for _, ep := range r.epicRecords() {
		if strings.EqualFold(ep.ID, id) {
			id, name = ep.ID, cmp.Or(ep.Title, ep.ID)
		}
	}
	ask := partPick{terms: make([]string, len(ids)), what: "feature " + id, on: true} // only a project whose agents are on spreads
	for i, x := range ids {
		ask.terms[i] = "id:" + x
	}
	var out bytes.Buffer
	_, err := r.sendPart(&Env{Out: &out, Cwd: r.Main, As: "swairm"}, machine, ask)
	waits := r.spreadWaits()
	if err != nil {
		w := spreadWait{Why: oneLine(err.Error(), 300), At: time.Now()}
		waits[machine] = w
		writeJSON(r.p("spread.json"), waits)
		return out.String() + "SPREAD to " + machine + " waits: " + w.Why
	}
	if _, ok := waits[machine]; ok {
		delete(waits, machine)
		writeJSON(r.p("spread.json"), waits)
	}
	r.event("SPREAD %s to %s: %d tickets", ask.what, machine, len(ids))
	r.notify("message", "", "Swarm: "+name+" goes to "+machine,
		fmt.Sprintf("%d tickets of %s are built on %s now, and merged back when they are done", len(ids), name, machine))
	return strings.TrimSpace(out.String())
}

// spreadLines are status's lines about sends by itself that were refused and are tried again.
func (r *Repo) spreadLines() []string {
	var out []string
	for n, w := range r.spreadWaits() {
		_, named := r.Cfg.Spread[n]
		_, busy := r.part(n)
		// A little past the retry: until the pass that asks again has an answer. Older, there was nothing to send.
		if named && !busy && time.Since(w.At) < spreadRetry+2*time.Minute {
			out = append(out, fmt.Sprintf("SPREAD to %s waits: %s (asked again after %s)", n, w.Why, w.At.Add(spreadRetry).Local().Format("15:04")))
		}
	}
	slices.Sort(out)
	return out
}
