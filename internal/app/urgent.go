package app

import "sort"

// Urgent: the owner marks a ticket urgent to push it through. Urgent tickets get first pick of every lane (work.go's
// startOrder) and while any is unfinished no other work starts (conduct's lanes and every swairm start --next);
// builders already running finish their tickets. Five lanes and five ready urgent tickets build all five at once;
// when every lane is busy and none of them is building, one starts at once beside them. Their checks go first in
// the heavy-slot line. The work an urgent ticket still waits for (its deps) is urgent too, the head of the longest
// chain first: otherwise it would wait on tickets nothing may start. A ticket on hold holds nothing up. Urgency
// ends by itself when the ticket lands or is cancelled.

// urgentSet is the urgent tickets still to finish and the unlanded deps they wait for.
func urgentSet(ts []*Ticket) map[string]bool {
	return closure(ts, func(t *Ticket) bool { return bool(t.Urgent) })
}

// closure is the unfinished tickets seed picks and the unlanded deps they wait for, deps' deps too. A ticket on
// hold, and what only it waits for, is left out: nothing holds up for it.
func closure(ts []*Ticket, seed func(*Ticket) bool) map[string]bool {
	idx := byID(ts)
	out := map[string]bool{}
	var add func(id string)
	add = func(id string) {
		t := idx[id]
		if t == nil || out[id] || t.State == Landed || t.State == Cancelled || t.State == Hold {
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

// buildingUrgent names an urgent ticket being built now: while there is one, urgent work waits for a free lane.
// One whose builder went quiet (stale) does not count, so it can be resumed.
func (r *Repo) buildingUrgent(ts []*Ticket, urg map[string]bool) string {
	for _, t := range ts {
		if urg[t.ID] && t.State == Building && r.heard(t.ID) < r.stale() {
			return t.ID
		}
	}
	return ""
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
