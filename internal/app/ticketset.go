package app

import "sort"

// closure is the unfinished tickets seed picks and the unlanded deps they wait for, deps' deps too. A ticket on
// hold, and what only it waits for, is left out: nothing holds up for it.
func closure(ts []*Ticket, seed func(*Ticket) bool) map[string]bool {
	return closureOf(ts, seed, false)
}

// closureOf is closure, with the tickets on hold too when held is set.
func closureOf(ts []*Ticket, seed func(*Ticket) bool, held bool) map[string]bool {
	idx := byID(ts)
	out := map[string]bool{}
	var add func(id string)
	add = func(id string) {
		t := idx[id]
		if t == nil || out[id] || t.State == Landed || t.State == Cancelled || t.State == Hold && !held {
			return
		}
		out[id] = true
		for _, d := range t.Deps {
			add(d)
		}
	}
	for _, t := range ts {
		if seed(t) {
			add(t.ID)
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
