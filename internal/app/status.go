package app

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// cmdStatus is the conductor's one screen: counts, who is building, review queue, questions, the base.
func cmdStatus(e *Env, r *Repo, args []string) int {
	ts := r.all()
	idx := byID(ts)
	sortTickets(ts)
	count := map[string]int{}
	var building, stale, review, unknown []string
	for _, t := range ts {
		s := shown(t, idx)
		for _, d := range t.Deps {
			if idx[d] == nil && t.State == Open {
				unknown = append(unknown, t.ID+"->"+d)
			}
		}
		count[s]++
		switch s {
		case Building:
			h := r.heard(t.ID)
			line := fmt.Sprintf("%s (%s) %s", t.ID, ago(h), trim(t.Title, 50))
			if h >= r.stale() {
				stale = append(stale, line)
			} else {
				building = append(building, line)
			}
		case InReview:
			review = append(review, t.ID)
		}
	}
	g := r.gateState()
	base := "base " + r.Cfg.Base
	switch {
	case g.Running():
		base += " gate RUNNING"
	case g.State == "red" && g.FixTicket != "" && r.isLanded(g.FixTicket) && r.Cfg.Gate != "":
		base += fmt.Sprintf(" red, %s landed, not re-tested yet: the gate runs %s", g.FixTicket, r.gateMode().again())
	case g.State == "red" && g.FixTicket == "":
		base += " RED since " + g.Culprits() + " (no fix ticket: the next gate run files one)"
	case g.State == "red":
		base += " RED since " + g.Culprits() + " (fix ticket " + g.FixTicket + ")"
	case g.State == "green":
		base += fmt.Sprintf(" green at %s", short(g.LastGreen))
	}
	if r.Cfg.Gate != "" {
		base += fmt.Sprintf(", %d landed since last gate", len(g.Since))
		if len(g.Since) > 0 && !g.Running() {
			base += fmt.Sprintf(" (gate %s)", r.gateMode().again())
		}
	}
	e.say("%s · %s", r.Name(), base)
	if g := r.guestOf(); g != "" && os.Getenv("SWAIRM_FORWARDED") == "" {
		e.say("GUEST built here for %s: its board and its owner's notifications are there", g)
	}
	switch in := r.initShown(); in {
	case "":
	case "running":
		e.say("INIT runs on %s: nothing is built there until it has passed", machineName())
	default:
		e.say("INIT FAILED on %s, so nothing is built there: %s. When that is done: swairm init", machineName(), in)
	}
	if aw := r.awaitedSet(ts); len(aw) > 0 {
		e.say("AWAITED %s: someone waits on them, they start first", strings.Join(sortedKeys(aw), " "))
	}
	if gs, first := r.focus(ts); len(gs) > 0 {
		e.say("FOCUS %s: %s first, before other ready work (swairm focus off [terms])", focusWords(groupTerms(gs)), focusCount(ts, first))
	}
	if l := readLimit(claudeAccount()); time.Now().Before(l.Until) {
		e.say("LIMITED usage limit (%s): launching waits until %s", l.Kind, l.Until.Local().Format("Mon 15:04"))
	}
	if es := r.schedules(); len(es) > 0 {
		e.say("SCHEDULED %d schedule(s) hold tickets: swairm schedule", len(es))
	}
	for _, n := range r.unusableRules() {
		e.say("gate_rerun.%s needs \"match\": a pattern with one group for a failed test in the gate log, e.g. "+
			`"%s": {"run": "<command with {tests}>", "match": "^FAILED (\\S+)"}`, n, n)
	}
	var parts []string
	for _, s := range []string{"ready", "waiting", Building, InReview, Away, Landed, Hold, Cancelled} {
		if count[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count[s], s))
		}
	}
	if len(parts) == 0 {
		parts = []string{"no tickets"}
	}
	e.say("tickets: %s", strings.Join(parts, " · "))
	for _, p := range r.parts() {
		e.say("%s", r.partLine(p, ts))
	}
	for _, l := range r.spreadLines() {
		e.say("%s", l)
	}
	if f, on := r.conductFlag(); on || r.conductHere() {
		var as []string
		cost := 0.0
		for _, a := range r.runningAgents() {
			as = append(as, fmt.Sprintf("%s %dk", a.Name, a.Context/1000))
		}
		for _, t := range ts {
			cost += t.Cost
		}
		live := ""
		if r.conductorLive() {
			live = " · conductor session is there: no new coordinator shifts"
		}
		e.say("conduct: on (%d lanes), agents: %s · tickets cost $%.2f so far%s", f.Lanes, orNone(as), cost, live)
	}
	if ids := r.narrowTickets(ts); len(ids) > 0 {
		first := ids
		if len(first) > 5 {
			first = first[:5]
		}
		e.say("NARROW %d tickets check with a command the gate runs (%s): swairm ticket set <id> accept.<line>.run=\"...\"", len(ids), strings.Join(first, ", "))
	}
	if len(building) > 0 {
		e.say("building: %s", strings.Join(building, " | "))
	}
	// A ready ticket that does not start says why: the ticket that holds one of its files, and the file.
	var onFiles []string
	hs := r.holdersOf(ts)
	locks := r.locks(hs.live)
	for _, t := range ts {
		if shown(t, idx) != "ready" {
			continue
		}
		if o, entry := r.filesBusyOn(t, hs, locks); o != "" {
			onFiles = append(onFiles, fmt.Sprintf("%s for %s (%s)", t.ID, o, entry))
		}
	}
	if n := len(onFiles); n > 5 {
		onFiles = append(onFiles[:5], fmt.Sprintf("and %d more", n-5))
	}
	if len(onFiles) > 0 {
		e.say("ready, waiting for files: %s", strings.Join(onFiles, " | "))
	}
	var stuck []string
	for _, t := range ts {
		if live(t) && t.Refused >= 2 {
			stuck = append(stuck, fmt.Sprintf("%s (done refused %d times on %s)", t.ID, t.Refused, t.RefusedOn))
		}
	}
	if len(stuck) > 0 {
		e.say("STUCK %s", strings.Join(stuck, " | "))
	}
	if l := r.suspectLine(time.Now()); l != "" {
		e.say("SUSPECT %s", l)
	}
	if p := r.Cfg.Stuck.Servers; p != "" {
		if _, err := regexp.Compile(p); err != nil {
			e.say("stuck.servers is not a usable pattern (%v): no job counts as a server", err)
		}
	}
	var ws []string
	for _, w := range r.waiting() {
		on := ""
		if w.On != "" && !strings.HasSuffix(w.Cond, ":"+w.On) {
			on = " (" + w.On + ")"
		}
		if name, ok := strings.CutPrefix(w.Cond, "job:"); ok {
			if j, err := r.job(name); err == nil && j.Queued != "" && j.running() {
				on = " (heavy slot: " + j.Queued + ")"
			}
		}
		ws = append(ws, fmt.Sprintf("%s on %s%s %s", w.Who, w.Cond, on, ago(time.Since(w.Since))))
	}
	if len(ws) > 0 {
		e.say("waiting: %s", strings.Join(ws, " | "))
	}
	for _, ring := range deadlocks(r.waiting()) {
		e.say("DEADLOCK %s", ringText(ring))
	}
	if len(stale) > 0 {
		e.say("STALE (not heard from in %dm; swairm doctor --fix returns them to ready): %s", r.Cfg.StaleMinutes, strings.Join(stale, " | "))
	}
	if len(unknown) > 0 {
		e.say("UNKNOWN DEPS (these wait forever until the ticket exists or the dep is removed): %s", strings.Join(unknown, " "))
	}
	if len(review) > 0 {
		e.say("review: %s", strings.Join(review, " "))
	}
	var open []Question
	for _, q := range r.questions() {
		if q.Answer == "" {
			open = append(open, q)
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i].N < open[j].N })
	for _, q := range open {
		e.say("%s (%s ago)", fmtQ(q), ago(time.Since(q.At)))
	}
	return 0
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}
