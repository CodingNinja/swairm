package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Sending a part of a project to a paired machine, which builds it on a line of its own (decision 0097). It takes
// the four steps of a move (send.go), so a part is never live on both machines and never lost:
//
//	pack     the part's tickets are away here, so nothing starts them; their agents and jobs are stopped and their
//	         work saved, for those tickets only. The part's mark is "sending".
//	stage    as for a whole project.
//	release  the mark is "out". Only a part still "sending" under this move can be released.
//	start    as for a whole project; the machine numbers what it makes from the part's block.
//
// A send that stops before release is given up: each ticket gets its state back (moveFor at the latest,
// settleParts) and the receiver drops what it staged. One that stops after release is finished by the receiver.

// partMeta says in a pack that only a part of the project comes, and which.
type partMeta struct {
	Terms   []string `json:"terms"`
	What    string   `json:"what,omitempty"` // the mark's
	Tickets []string `json:"tickets"`
	History []string `json:"history,omitempty"` // landed tickets the part's wait for: to read
	Block   int      `json:"block"`
	Lanes   int      `json:"lanes,omitempty"`

	files map[string][]byte // what goes of the state, by its path in it
}

// partLanes is how many builder lanes the machine is told to build a part with (spread), 0 to leave it to that machine.
func partLanes(r *Repo, machine string) int { return max(0, r.Cfg.Spread[machine]) }

// sendPartTo is `swairm send <machine> <terms>`.
func sendPartTo(e *Env, r *Repo, target string, terms []string) int {
	_, on := r.conductFlag()
	init, err := r.sendPart(e, target, partPick{terms: terms, on: on})
	if err != nil {
		e.say("%v", err)
		return 1
	}
	p, err := peerNamed(target)
	if err != nil || !init {
		return 0
	}
	e.say("INIT runs on %s: nothing is built there until it has passed", p.Name)
	return e.forward(r, awayMark{On: p.Name, Since: time.Now()}, "init", []string{"--for", "3"})
}

// partPick is a part to send: the terms that pick it, its name when it goes by another than those (partMark.What),
// and whether its agents are on there, as they are here.
type partPick struct {
	terms []string
	what  string
	on    bool
}

// sendPart sends the tickets the terms pick, and the unfinished ones they wait for, to the machine. An error says
// why in the words to show, its keyword first; nothing has changed then, or it was put back. init is whether the
// project's init runs there now.
func (r *Repo) sendPart(e *Env, machine string, ask partPick) (init bool, err error) {
	p, terms, have, err := r.mayPart(machine, ask.terms)
	if err != nil {
		return false, err
	}
	ask.terms = terms
	e.say("SENDING part of %s to %s: the agents on its tickets stop and their work is saved", r.Name(), p.Name)
	meta, file, err := r.packPart(p.Name, ask, have)
	if err != nil {
		return false, fmt.Errorf("NOT SENT %v", err)
	}
	defer os.Remove(file)
	if err := p.importPack(file); err != nil {
		r.givePartUp(meta.Move)
		return false, fmt.Errorf("NOT SENT %v\nIts tickets are built here as before", err)
	}
	if err := r.releasePart(p.Name, meta); err != nil {
		r.givePartUp(meta.Move)
		return false, fmt.Errorf("NOT SENT %v", err)
	}
	n, words := len(meta.Part.Tickets), partName(ask.what, terms)
	r.event("SENT part to %s: %d tickets (%s)", p.Name, n, words)
	st, err := p.startMove(meta.Move)
	r.leftHere(meta.Part.Tickets)
	if err != nil {
		e.say("SENT part of %s to %s: %d tickets (%s), not started there yet: %v\n%s starts it by itself once it reaches this machine. Back: swairm send here", r.Name(), p.Name, n, words, err, p.Name)
		return false, nil
	}
	agents := "its agents are off there, as they are here"
	if ask.on {
		agents = fmt.Sprintf("it builds them on a line of its own with %d lanes", st.Lanes)
	}
	e.say("SENT part of %s to %s: %d tickets (%s); %s. Back: swairm send here", r.Name(), p.Name, n, words, agents)
	if st.Warn != "" {
		e.say("WARN %s", st.Warn)
	}
	return st.Init, nil
}

// mayPart is every reason not to send a part, looked at before anything changes: first what is known here, then
// what the machine says. It gives the machine, the terms as tickets write them and the commits the machine has.
func (r *Repo) mayPart(machine string, args []string) (p Peer, terms, have []string, err error) {
	no := func(format string, a ...any) (Peer, []string, []string, error) {
		return Peer{}, nil, nil, fmt.Errorf(format, a...)
	}
	if why := r.noInit(); why != "" {
		return no("%s", why)
	}
	if a, ok := r.away(); ok {
		return no("AWAY %s is built on %s. Bring it back first: swairm send here", r.Name(), a.On)
	}
	if m, ok := r.moving(); ok {
		return no("MOVING %s is on its way to %s", r.Name(), m.To)
	}
	if g, ok := r.partGuest(); ok {
		return no("REFUSED %s builds a part of %s for %s: only %s sends a part of it", machineName(), r.Name(), g.For, g.For)
	}
	if p, err = peerNamed(machine); err != nil {
		return no("NOT SENT %v", err)
	}
	if r.guestOf() == p.Name { // it would stop following, and nobody would fetch what this machine keeps for its owner
		return no("REFUSED %s is built here for %s: swairm send here in its folder on %s brings it back, then send a part from there", r.Name(), p.Name, p.Name)
	}
	if m, ok := r.part(p.Name); ok {
		return no("%s", m.taken(r.Name()))
	}
	ts := r.all()
	if terms, err = r.parseFocus(ts, args); err != nil {
		return no("%v", err)
	}
	if _, err = partSet(ts, terms, loadConfig(r.Main).Areas); err != nil {
		return no("%v", err)
	}
	h, err := p.info()
	switch {
	case err != nil:
		return no("NOT SENT %v", err)
	case !h.Parts:
		return no("REFUSED %s runs swairm %s, which builds no part of a project: update it", p.Name, h.Version)
	case h.Proto != peerProto:
		return no("REFUSED %s runs swairm %s and this machine %s: both need the same release to send a part", p.Name, h.Version, Version)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var off offerReply
	base := r.Cfg.Base
	if err := p.call(ctx, "/offer", offerAsk{Name: r.Name(), Root: r.root(), Rel: homeRel(r.Main), Base: base, Part: true}, &off); err != nil {
		return no("NOT SENT %v", err)
	}
	if !off.OK {
		return no("REFUSED %s", off.Why)
	}
	if off.Tip != "" && !r.isAncestor(off.Tip, "refs/heads/"+base) {
		return no("REFUSED %s on %s has commits this checkout does not: bring them here first (git pull from it), then send", base, p.Name)
	}
	return p, terms, off.Have, nil
}

// taken is why no second part of the project goes to the mark's machine.
func (p partMark) taken(project string) string {
	switch p.State {
	case partSending:
		return fmt.Sprintf("REFUSED a part of %s is on its way to %s already", project, p.On)
	case partHome:
		return fmt.Sprintf("REFUSED the part of %s that %s built is back, and its merge has not landed yet: send the next one after that", project, p.On)
	}
	return fmt.Sprintf("REFUSED a part of %s is on %s already (%s): a machine builds one at a time. swairm send here brings it back", project, p.On, partName(p.What, p.Terms))
}

// mayTake is mayReceive, for a part of the project too: a part goes to a machine whose checkout follows the project
// on the sender, and stops following it then (promoteMove), never to one that follows it on a third. A machine that builds a part for one machine takes nothing of
// the project from another.
func mayTake(r *Repo, from string, part bool) string {
	if g, ok := r.partGuest(); ok && g.For != from { // what arrives replaces the project's tickets here
		return fmt.Sprintf("%s builds a part of %s for %s", machineName(), r.Name(), g.For)
	}
	if a, ok := r.away(); ok && part && a.On != from {
		return fmt.Sprintf("%s follows %s, which is built on %s: send the part from there. If %s does not build it any more: swairm send here --lost in its folder on %s, then send again",
			machineName(), r.Name(), a.On, a.On, machineName())
	}
	return mayReceive(r, from)
}

// packPart takes the part's tickets out of what is built here and writes what the machine to needs into one file.
// From here the part is sending; an error gives it up.
func (r *Repo) packPart(to string, ask partPick, have []string) (meta moveMeta, file string, err error) {
	mark, err := r.markPart(to, ask)
	if err != nil {
		r.givePartUp(mark.Move)
		return meta, "", err
	}
	defer func() {
		if err != nil {
			r.givePartUp(mark.Move)
		}
	}()
	if err = r.stopPart(mark); err != nil {
		return meta, "", err
	}
	base := r.Cfg.Base
	tip := rev(r.Main, "refs/heads/"+base)
	if tip == "" {
		return meta, "", fmt.Errorf("the base branch %s does not exist", base)
	}
	meta = moveMeta{Move: mark.Move, Proto: peerProto, Version: Version, From: machineName(), Name: r.Name(), Root: r.root(),
		Rel: homeRel(r.Main), Base: base, Refs: map[string]string{base: tip}, Conduct: ask.on, Guest: true, Tickets: len(mark.Tickets),
		GitName: mustGit(r.Main, "config", "user.name"), GitEmail: mustGit(r.Main, "config", "user.email"), Tag: r.newestTag(tip)}
	meta.Part = &partMeta{Terms: ask.terms, What: ask.what, Tickets: mark.Tickets, Block: mark.Block, Lanes: partLanes(r, to)}
	for _, id := range mark.Tickets {
		if sha := rev(r.Main, "refs/heads/"+r.Branch(id)); sha != "" {
			meta.Refs[r.Branch(id)] = sha
		}
	}
	if meta.Part.files, meta.Part.History, err = r.partFiles(mark); err != nil {
		return meta, "", err
	}
	file, err = r.writePack(&meta, have)
	return meta, file, err
}

// markPart makes the terms' tickets away and records them as a part on its way to the machine to. It holds the
// claim lock, so no builder claims one of them meanwhile. After an error the mark it returns is given up.
func (r *Repo) markPart(to string, ask partPick) (mark partMark, err error) {
	err = withLock(r.p("claim.lock"), func() error {
		ts := r.all()
		ids, err := partSet(ts, ask.terms, loadConfig(r.Main).Areas)
		if err != nil {
			return err
		}
		block, err := r.newBlock()
		if err != nil {
			return err
		}
		idx, was := byID(ts), map[string]string{}
		for _, id := range ids {
			was[id] = idx[id].State
		}
		if err := r.setPart(to, func(p *partMark) error {
			if p.State != "" {
				return errors.New(p.taken(r.Name()))
			}
			*p = partMark{Since: time.Now(), Move: newMoveID(), Terms: ask.terms, What: ask.what, Tickets: ids, Was: was, Block: block, Lanes: partLanes(r, to), State: partSending}
			mark = *p
			mark.On = to
			return nil
		}); err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := r.update(id, func(t *Ticket) error {
				if t.State != was[id] {
					return fmt.Errorf("%s is %s since a moment ago: try again", id, t.State)
				}
				t.State, t.On, t.There, t.quiet = Away, to, &There{State: was[id], At: time.Now()}, true
				return nil
			}); err != nil {
				return err
			}
		}
		if m, ok := r.moving(); ok { // the whole project started to move meanwhile; it looks at parts the same way
			return fmt.Errorf("%s is on its way to %s", r.Name(), m.To)
		}
		return nil
	})
	return mark, err
}

// stopPart ends the agents and jobs of the part's tickets, no other's, and commits what their worktrees hold.
func (r *Repo) stopPart(mark partMark) error {
	in := func(id string) bool { return mark.Was[id] != "" }
	// A builder that was claimed and not started yet (its worktree is made, or reset) starts whatever its ticket
	// says by then: its start is waited for and the builder stopped. Nothing twice in a row is nothing.
	for deadline, none := time.Now().Add(stopFor), 0; none < 2; time.Sleep(300 * time.Millisecond) {
		none++
		for _, a := range r.runningAgents() {
			if in(a.Ticket) {
				none = 0
				if stopJobProcess(a.Pid) == nil {
					os.Remove(r.p("alive", a.Ticket)) // stopped: givePartUp does not take it for being built
				}
			}
		}
		for id, was := range mark.Was {
			if pid, _ := r.startMark(id); was == Building && pid > 0 && alive(pid) {
				none = 0
			}
		}
		if none == 0 && time.Now().After(deadline) {
			return fmt.Errorf("the agents on its tickets did not end in %s (a worktree_reset may still run): try again in a minute", ago(stopFor))
		}
	}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && j.running() && in(j.Owner) {
			r.stopJob(j)
		}
	}
	for _, id := range mark.Tickets {
		if err := r.keepWork(id, "its part of the project went to "+mark.On); err != nil {
			return err
		}
		if mark.Was[id] == Building {
			os.Remove(r.p("alive", id))
			r.unmarkStart(id)
		}
	}
	return nil
}

// partFiles is what goes of the project's state with the part, by path: its tickets as they were before they were
// away, the landed ones they wait for (history), the features they name, the messages to them they have not read
// and their open questions.
func (r *Repo) partFiles(mark partMark) (files map[string][]byte, history []string, err error) {
	files = map[string][]byte{}
	put := func(path string, v any) error {
		b, err := json.MarshalIndent(v, "", " ")
		files[path] = append(b, '\n')
		return err
	}
	idx := byID(r.all())
	epics, landed := map[string]bool{}, map[string]bool{}
	for _, id := range mark.Tickets {
		t := idx[id]
		if t == nil || t.State != Away {
			return nil, nil, fmt.Errorf("%s changed while its builder was stopped: try again", id)
		}
		for _, d := range t.Deps {
			if dt := idx[d]; dt != nil && dt.State == Landed && !landed[d] {
				landed[d] = true
				epics[strings.ToLower(dt.Epic)] = true
				if err := put("tickets/"+d+".json", dt); err != nil {
					return nil, nil, err
				}
			}
		}
		epics[strings.ToLower(t.Epic)] = true
		back := *t
		if n := len(back.Dates); n > 0 && back.Dates[n-1].What == Away {
			back.Dates = slices.Clone(back.Dates[:n-1])
		}
		back.On, back.There, back.State = "", nil, mark.Was[id]
		if back.State == Building { // as stopWork leaves it: handed over, so it starts first there
			now := time.Now()
			back.State, back.HandedOver, back.NotBefore = Open, now, time.Time{}
			back.Dates = append(slices.Clone(back.Dates), Dated{At: now.Truncate(time.Second), What: "reopened",
				Note: "its part of the project went to " + mark.On + ": its builder was stopped and its work is on its branch", By: r.by()})
		}
		if err := put("tickets/"+id+".json", back); err != nil {
			return nil, nil, err
		}
	}
	for _, ep := range r.epicRecords() {
		if epics[strings.ToLower(ep.ID)] {
			if err := put("epics/"+ep.ID+".json", ep); err != nil {
				return nil, nil, err
			}
		}
	}
	seen := map[string]int{}
	for id := range mark.Was {
		seen[id] = r.seen(id)
	}
	for _, f := range listJSON(r.p("msgs")) {
		m, ok := readMsg(f)
		if n, mine := seen[m.To]; ok && mine && m.N > n {
			if err := put("msgs/"+filepath.Base(f), m); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, q := range r.questions() {
		if mark.Was[q.From] != "" && q.Answer == "" {
			if err := put("questions/"+filepath.Base(r.questionFile(q.N)), q); err != nil {
				return nil, nil, err
			}
		}
	}
	return files, sortedKeys(landed), nil
}

// releasePart hands the part over once the machine holds it: from here only that machine builds it.
func (r *Repo) releasePart(machine string, meta moveMeta) error {
	return r.setPart(machine, func(p *partMark) error {
		if p.State != partSending || p.Move != meta.Move || time.Since(p.Since) > moveFor {
			return fmt.Errorf("the send was given up on %s: its tickets are built here again", machineName())
		}
		for _, id := range p.Tickets {
			if t, err := r.load(id); err != nil || t.State != Away { // a landing that ran on in someone's own session
				return fmt.Errorf("%s changed on its way: try again", id)
			}
		}
		p.State, p.Since, p.Fork = partOut, time.Now(), meta.Refs[meta.Base]
		return nil
	})
}

// givePartUp gives up a part that was never released: its tickets have their states back and its mark is gone. It
// holds the parts lock throughout, so a part is released or given up, never both.
func (r *Repo) givePartUp(move string) {
	on := ""
	err := r.editParts(func(ps []partMark) ([]partMark, error) {
		i := slices.IndexFunc(ps, func(p partMark) bool { return move != "" && p.Move == move && p.State == partSending })
		if i < 0 {
			return nil, errors.New("not on its way")
		}
		p := ps[i]
		on = p.On
		for _, id := range p.Tickets {
			r.update(id, func(t *Ticket) error {
				if t.State != Away || t.On != p.On {
					return errors.New("it never left, or has moved on since")
				}
				t.State, t.quiet = p.Was[id], true
				t.dateWhy = "the send to " + p.On + " was given up"
				if t.State == Building && !r.stillBuilt(id) {
					t.State, t.HandedOver, t.NotBefore = Open, time.Now(), time.Time{}
					t.dateWhy += ": its builder was stopped and its work is on its branch"
				}
				return nil
			})
		}
		return slices.Delete(ps, i, i+1), nil
	})
	if err == nil {
		r.event("SEND of a part to %s given up: its tickets are built here again", on)
	}
}

// stillBuilt: the builder of a ticket whose part was given up was not stopped: it runs, is about to start, or is a
// session of someone's own that was heard from.
func (r *Repo) stillBuilt(id string) bool {
	pid, _ := r.startMark(id)
	return r.liveBuilder(id, "") != "" || pid > 0 && alive(pid) || fileExists(r.p("alive", id))
}

// leftHere clears up after tickets that another machine builds now: their worktrees are retired and their file
// locks dropped. Their branches stay. A worktree a process still works in waits for the next look (settleParts).
func (r *Repo) leftHere(ids []string) {
	for _, id := range ids {
		if t, err := r.load(id); err == nil && t.State == Away && fileExists(filepath.Join(r.WorktreePath(id), ".git")) {
			r.retireWorktree(id)
		}
	}
	for _, f := range listJSON(r.p("locks")) {
		var l fileLock
		if readJSON(f, &l) == nil && slices.Contains(ids, l.Ticket) {
			os.Remove(f)
		}
	}
}

// partMoved says how a part's move from this machine stands, as serveMoved does: "" when it is no part's.
func (r *Repo) partMoved(move string) string {
	for _, p := range r.parts() {
		switch {
		case move == "" || p.Move != move:
		case p.State != partSending:
			return "released"
		case time.Since(p.Since) <= moveFor:
			return "moving"
		}
	}
	return ""
}

// settleParts is the daemon's look at the parts of this machine's projects whose send was cut off: one never
// released in moveFor is given up, and what a released one left here is cleared up.
func settleParts(e *Env) {
	for dir := range registeredRepos() {
		if !fileExists(filepath.Join(dir, ".git", "swarm", "parts.json")) {
			continue
		}
		r, err := openRepoQuiet(dir)
		if err != nil {
			continue
		}
		for _, p := range r.parts() {
			switch {
			case p.State == partOut:
				r.leftHere(p.Tickets)
			case p.State == partSending && time.Since(p.Since) > moveFor:
				r.givePartUp(p.Move)
				e.say("%s SEND of a part of %s to %s given up after %s: its tickets are built here again", time.Now().Format(time.RFC3339), r.Name(), p.On, ago(moveFor))
			}
		}
	}
}
