package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// A part of the project that another machine builds (decision 0097) is followed while it is out: every awayEvery
// this machine asks that one how its tickets are, takes the commits of its line and tells the owner what its agents
// need of them. A command here that names one of its tickets or questions runs there. partPull is the other
// machine's answer.

// partOverlap is how far back a pull asks again: a ticket's time of change is taken a moment before its file is
// written, so one could be missed by asking only for what is newer.
const partOverlap = time.Minute

// ---- on the machine that builds the part ----

// partPull adds to a pull's reply how the part built here for g.For is: its tickets, only the ones changed since
// when that is set, the agents running here, and whether anything of it can still go on.
func (r *Repo) partPull(out *pullReply, g guestMark, since time.Time) {
	out.At = time.Now()
	if since.After(out.At) {
		since = time.Time{} // the clock here was put back
	}
	ts := r.all()
	idx := byID(ts)
	out.Agents = r.runningAgents()
	out.Idle = !r.initWaits() && len(out.Agents) == 0
	changed := func(t *Ticket) bool { return t != nil && !t.Updated.Before(since) }
	for _, t := range ts {
		s := shown(t, idx)
		busy := s == Building || s == InReview
		if busy || s == "ready" {
			out.Idle = false
		}
		if t.State == Landed && t.LandedAt.Before(g.Since) {
			continue // it came with the part, landed, to be read
		}
		// A builder is heard from, and a ticket gets ready, without a change to the ticket's record.
		if !busy && !changed(t) && !slices.ContainsFunc(t.Deps, func(d string) bool { return changed(idx[d]) }) {
			continue
		}
		x := *t
		x.There = &There{State: t.State, Shown: s}
		if h := r.heard(t.ID); t.State == Building && h < 999*time.Hour {
			x.There.Heard = out.At.Add(-h)
		}
		if busy {
			for _, a := range out.Agents {
				if a.Ticket == t.ID {
					x.There.Agent = a.Name
				}
			}
		}
		out.Tickets = append(out.Tickets, x)
	}
}

// ---- at home ----

// errPartGone: the part came home, or was given up, while its machine was being asked.
var errPartGone = errors.New("the part is not out any more")

// followParts follows each part of r that is out once, and brings one home (parthome.go) when nothing was left to do
// there on two passes in a row. A machine that does not answer changes nothing but the mark's
// Err: status and the board say it.
func followParts(e *Env, r *Repo) {
	for _, m := range r.parts() {
		if m.State == partHome { // its merge landed, and what follows that was cut off
			if t, err := r.load(m.Merge); err == nil && t.State == Landed {
				r.partMerged(t)
			}
		}
		if m.State != partOut {
			continue
		}
		err := r.followPart(m)
		if now, _ := r.part(m.On); err == nil && now.Move == m.Move && !m.Idle.IsZero() && !now.Idle.IsZero() {
			// Nothing was left to do there on the pass before this one either.
			out, herr := r.bringHome(e, now)
			if herr == nil {
				e.say("%s %s", time.Now().Format(time.RFC3339), out.say(r.Name()))
				continue
			}
			if err = herr; !errors.Is(herr, errPartGone) {
				err = errors.New(notHome + herr.Error())
			}
		}
		if errors.Is(err, errPartGone) {
			continue
		}
		why := ""
		if err != nil {
			why = err.Error()
			r.setOut(m, func(p *partMark) { p.Err = why })
		}
		if why != m.Err {
			e.say("%s FOLLOWING the part of %s on %s: %s", time.Now().Format(time.RFC3339), r.Name(), m.On, cmp.Or(why, "it answers again"))
		}
	}
}

// setOut changes the mark m while it is still the part that is out.
func (r *Repo) setOut(m partMark, fn func(*partMark)) error {
	return r.setPart(m.On, func(p *partMark) error {
		if p.State != partOut || p.Move != m.Move {
			return errPartGone
		}
		fn(p)
		return nil
	})
}

// followPart asks the machine that builds part m how it is, and takes what it says: the tickets first, so that what
// the owner is told has its ticket here, then what they are told, then the line.
func (r *Repo) followPart(m partMark) error {
	p, ok := peers()[m.On]
	if !ok {
		return fmt.Errorf("%s is not paired with this machine any more", m.On)
	}
	ask := pullAsk{Project: r.Name(), After: m.After}
	if !m.At.IsZero() {
		ask.Since = m.At.Add(-partOverlap)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	var got pullReply
	err := p.call(ctx, "/pull", ask, &got)
	cancel()
	switch {
	case err != nil:
		return err
	case got.Gone != "":
		return fmt.Errorf("%s says %s is built on %s", m.On, r.Name(), got.Gone)
	case got.At.IsZero():
		return fmt.Errorf("%s does not build a part of %s", m.On, r.Name())
	case got.Base == "":
		return fmt.Errorf("%s has no branch %s", m.On, r.Cfg.Base)
	}
	now := time.Now()
	if err := r.takeThere(m, got.Tickets, now, now.Sub(got.At)); err != nil {
		return err
	}
	for _, n := range got.Notes {
		if n.Q != nil {
			q := *n.Q
			q.On, n.Q = m.On, &q
		}
		r.tellFrom(awayMark{On: m.On}, n)
		m.After = max(m.After, n.N)
	}
	if len(got.Notes) > 0 { // before anything below can fail: nothing is told twice
		if err := r.setOut(m, func(p *partMark) { p.After = m.After }); err != nil {
			return err
		}
	}
	tip, err := r.takeLine(p, got.Base)
	if err != nil {
		return err
	}
	os.MkdirAll(r.p("parts"), 0o755)
	if err := writeJSON(r.partAgents(m.On), append([]Agent{}, got.Agents...)); err != nil {
		return err
	}
	return r.setOut(m, func(p *partMark) {
		p.Tip, p.Seen, p.At, p.Err = tip, now, got.At, ""
		switch {
		case !got.Idle:
			p.Idle = time.Time{}
		case p.Idle.IsZero():
			p.Idle = now
		}
	})
}

// partAgents is the file with the agents that ran on the machine when it last answered, for the board.
func (r *Repo) partAgents(machine string) string { return r.p("parts", machine+"-agents.json") }

// takeThere writes the tickets as they are on the part's machine over the ones here, which stay away; one made there
// joins the part. ahead is how far the clock here is ahead of the one there.
func (r *Repo) takeThere(m partMark, ts []Ticket, now time.Time, ahead time.Duration) error {
	var take []Ticket
	var join []string
	for _, t := range ts {
		if !idRe.MatchString(t.ID) || t.There == nil {
			continue
		}
		if old, err := r.load(t.ID); err == nil && (old.State != Away || old.On != m.On) {
			if old.State != Landed || old.Commit != t.Commit { // not one it was sent to read, by a clock that is behind
				r.alertOnce(fmt.Sprintf("part-%s-%s", m.On, t.ID), "", "Swarm: two tickets "+t.ID,
					fmt.Sprintf("%s filed a ticket %s (%s) in the part of %s it builds, and there is another ticket %s here: the one there is not shown here", m.On, t.ID, trim(t.Title, 60), r.Name(), t.ID))
			}
			continue
		}
		take = append(take, t)
		if !slices.Contains(m.Tickets, t.ID) {
			join = append(join, t.ID)
		}
	}
	if len(take) == 0 {
		return nil
	}
	// The part has them before they are here: a ticket here that is away and in no part would never come back.
	if err := r.setOut(m, func(p *partMark) {
		p.Tickets = append(p.Tickets, join...)
		slices.Sort(p.Tickets)
		p.Tickets = slices.Compact(p.Tickets)
	}); err != nil {
		return err
	}
	for _, t := range take {
		err := withLock(r.p("tickets", t.ID+".lock"), func() error {
			old, err := r.load(t.ID)
			if err == nil && (old.State != Away || old.On != m.On) {
				return nil
			}
			if err == nil { // when it left is known here only
				t.Dates = withAway(t.Dates, old.Dates)
			}
			t.State, t.On, t.There.At = Away, m.On, now
			if !t.There.Heard.IsZero() {
				t.There.Heard = t.There.Heard.Add(ahead)
			}
			return writeJSON(r.ticketFile(t.ID), t) // as it is there, its times too: save would date it here
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// withAway is a ticket's dates from the other machine with the last time it went away from here put in.
func withAway(there, here []Dated) []Dated {
	for i := len(here) - 1; i >= 0; i-- {
		if d := here[i]; d.What == Away {
			at := slices.IndexFunc(there, func(x Dated) bool { return x.At.After(d.At) })
			if at < 0 {
				at = len(there)
			}
			return slices.Insert(slices.Clone(there), at, d)
		}
	}
	return there
}

// takeLine keeps the tip of the line that p builds its part on under the part's ref, and is that tip.
func (r *Repo) takeLine(p Peer, tip string) (string, error) {
	ref := partRef(p.Name)
	if !r.hasCommit(tip) {
		if err := r.fetchBase(p, ref); err != nil {
			return "", err
		}
		if !r.hasCommit(tip) {
			return rev(r.Main, ref), nil // it was changed while fetching: the next round has it
		}
	}
	_, err := git(r.Main, "update-ref", ref, tip)
	return tip, err
}

// ---- commands and questions ----

// outOn is the machine, when a part it builds is out: the one that has the part's tickets and questions now.
func (r *Repo) outOn(machine string) string {
	if machine == "" {
		return ""
	}
	if p, ok := r.part(machine); !ok || p.State != partOut {
		return ""
	}
	return machine
}

// ticketOn is the machine that builds ticket id in a part, "" when it is this machine's or no ticket.
func (r *Repo) ticketOn(id string) string {
	if !idRe.MatchString(id) {
		return ""
	}
	t, err := r.load(id)
	if err != nil || t.State != Away {
		return ""
	}
	return r.outOn(t.On)
}

// questionOn is the machine question q is answered on, "" for this one: the one it was copied here from, or the one
// that took the ticket that asked it.
func (r *Repo) questionOn(q Question) string {
	return cmp.Or(r.outOn(q.On), r.ticketOn(q.From))
}

// partRoute runs a command that names a ticket or a question of a part on the machine that builds it, as whoever
// runs it here. Every other command runs here: the project is built here.
func (e *Env) partRoute(r *Repo, who, cmd string, args []string) (code int, done bool) {
	if os.Getenv("SWAIRM_FORWARDED") != "" {
		return 0, false
	}
	id, on := "", ""
	var out runReply
	var err error
	switch cmd {
	case "ticket", "tickets":
		if len(args) > 1 && (args[0] == "show" || args[0] == "set") {
			id = args[1]
		}
	case "msg":
		if len(args) > 1 {
			id = strings.ToLower(args[0])
		}
	case "review":
		if len(args) > 0 {
			id = args[0]
		}
	case "answer", "confirm", "followup":
		i := slices.IndexFunc(args, func(a string) bool { return a != "--replace" })
		if i < 0 {
			return 0, false
		}
		n, bad := qNum(args[i])
		q, ok := r.question(n)
		if bad != nil || !ok {
			return 0, false
		}
		id, on = qKey(n), r.questionOn(q)
		if _, text, replace, ok := answerArgs(args); ok && cmd == "answer" && on != "" {
			out, err = r.answerThere(on, n, who, text, replace)
			return e.sayThere(id, on, out, err), true
		}
	}
	if on == "" {
		on = r.ticketOn(id)
	}
	if on == "" {
		return 0, false
	}
	out, err = r.runOn(on, runAsk{Args: append([]string{cmd}, args...), As: who})
	return e.sayThere(id, on, out, err), true
}

// sayThere prints what a command run on the machine that builds id said.
func (e *Env) sayThere(id, on string, out runReply, err error) int {
	if err != nil {
		e.say("UNREACHABLE %s is built on %s: %v", id, on, err)
		return 1
	}
	fmt.Fprint(e.Out, out.Out)
	return out.Code
}

// answerThere answers question n on the machine that builds the part it is from. Once it has the answer, the copy
// here has it too, and its notification goes.
func (r *Repo) answerThere(on string, n int, by, text string, replace bool) (runReply, error) {
	args := []string{"answer", fmt.Sprint(n)}
	if replace {
		args = append(args, "--replace")
	}
	out, err := r.runOn(on, runAsk{Args: append(args, text), As: by})
	if err != nil || out.Code != 0 {
		return out, err
	}
	r.changeQuestion(n, func(q *Question) error {
		q.Answer, q.By, q.Answered = text, by, time.Now()
		return nil
	})
	r.withdrawQuestion(n)
	return out, nil
}

// ---- status ----

// partLine is a part in status.
func (r *Repo) partLine(p partMark, ts []*Ticket) string {
	name := oneLine(partName(p.What, p.Terms), 80)
	if name != "" {
		name = " (" + name + ")"
	}
	switch p.State {
	case partSending:
		return "PART on its way to " + p.On + name
	case partHome:
		return fmt.Sprintf("PART from %s is home%s: waits for %s", p.On, name, cmp.Or(p.Merge, "its merge ticket"))
	}
	count := map[string]int{}
	n := 0
	for _, t := range ts {
		if t.State == Away && t.On == p.On {
			n++
			if t.There != nil {
				count[cmp.Or(t.There.Shown, t.There.State)]++
			}
		}
	}
	var by []string
	for _, s := range []string{Building, InReview, "ready", "waiting", Hold, Cancelled, Landed} {
		if count[s] > 0 {
			by = append(by, fmt.Sprintf("%d %s", count[s], s))
		}
	}
	line := fmt.Sprintf("PART on %s%s since %s: %d tickets", p.On, name, p.Since.Local().Format("Jan 2 15:04"), n)
	if len(by) > 0 {
		line += " (" + strings.Join(by, ", ") + " there)"
	}
	tip, base := cmp.Or(p.Tip, p.Fork), "refs/heads/"+r.Cfg.Base
	apart := func(from, to string) string { return cmp.Or(mustGit(r.Main, "rev-list", "--count", from+".."+to), "?") }
	if tip != "" {
		line += fmt.Sprintf(", %s commit(s) on its line, the base is %s ahead", apart(base, tip), apart(tip, base))
	}
	switch {
	case strings.HasPrefix(p.Err, notHome):
		return line + "; " + p.Err
	case p.Err != "" && p.Seen.IsZero():
		return line + "; not reachable: " + p.Err
	case p.Err != "":
		return line + "; not reachable since " + p.Seen.Local().Format("Jan 2 15:04") + ": " + p.Err
	case p.Seen.IsZero():
		return line + "; not seen yet"
	}
	return line + "; seen " + ago(time.Since(p.Seen)) + " ago"
}
