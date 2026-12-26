package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A part of the project comes home from the machine that built it (decision 0097): by itself once nothing of it can
// go on there, or by `swairm send here`. It takes the four steps of a move (send.go), so it is never live on both
// machines and never lost:
//
//	pack     the machine that built it stops the project's agents, saves their work and packs what is not at home:
//	         its tickets, the unfinished ones' branches, their messages, the questions and the line.
//	stage    home unpacks it beside its live state. Its base stays as it is.
//	release  the machine writes that the part ended (part-ended.json) and clears it away. From here home has it.
//	start    home puts it in place: a ticket that landed there waits for the line's merge, away as before; every
//	         other one is home's again, with the merge ticket among what it waits for.
//
// A return that stops before release is given up by the machine that built the part, and home drops what it staged.
// One that stops after release is finished by home's daemon (settleIncoming), and the clearing by the machine's own
// (settleEnded). Putting in place can be done again from the start: the mark leaves "out" last.

// ---- on the machine that built the part ----

// partEnded: a part was built here and has gone home in the move Move. It is what makes the release of it: what is
// left of the part here after it is only to be cleared away.
type partEnded struct {
	Move  string    `json:"move"`
	To    string    `json:"to"`
	At    time.Time `json:"at"`
	Lanes int       `json:"lanes,omitempty"` // its builder lanes here, for the next part
}

func (r *Repo) partEnded() (e partEnded) {
	_ = readJSON(r.p("part-ended.json"), &e)
	return e
}

// packHome stops the part built here for the machine to and writes what home needs into one file. From here the
// project is moving; an error gives the return up.
func (r *Repo) packHome(to string, block int, have []string) (meta moveMeta, file string, err error) {
	g, ok := r.partGuest()
	if !ok || g.For != to || g.Block != block {
		return meta, "", fmt.Errorf("%s builds no such part of %s for %s", machineName(), r.Name(), to)
	}
	if m, ok := r.moving(); ok {
		return meta, "", fmt.Errorf("the part of %s is on its way to %s already", r.Name(), m.To)
	}
	base := r.Cfg.Base
	f, on := r.conductFlag()
	mark := movingMark{Move: newMoveID(), To: to, At: time.Now(), Conduct: on, Lanes: f.Lanes}
	if err = writeJSON(r.p("moving.json"), mark); err != nil {
		return meta, "", err
	}
	defer func() {
		if err != nil {
			r.resume(mark.Move)
		}
	}()
	if err = r.stopWork(to); err != nil {
		return meta, "", err
	}
	meta = moveMeta{Move: mark.Move, Proto: peerProto, Version: Version, From: machineName(), Name: r.Name(), Root: r.root(),
		Rel: homeRel(r.Main), Base: base, Refs: map[string]string{}, Home: true, Part: &partMeta{Block: block, files: map[string][]byte{}}}
	err = withLock(r.p("land.lock"), func() error { // a landing in someone's own session ends first
		if mark.Tip = rev(r.Main, "refs/heads/"+base); mark.Tip == "" {
			return fmt.Errorf("the base branch %s does not exist", base)
		}
		meta.Refs[base] = mark.Tip
		if err := r.homeFiles(&meta, g); err != nil {
			return err
		}
		return writeJSON(r.p("moving.json"), mark)
	})
	if err != nil {
		return meta, "", err
	}
	file, err = r.writePack(&meta, have)
	return meta, file, err
}

// homeFiles adds to a return's pack what home does not have: every ticket but the landed ones that came to be read,
// the branch of each that has not landed, the features, the questions, and the messages its unfinished tickets have
// not read.
func (r *Repo) homeFiles(meta *moveMeta, g guestMark) error {
	put := func(path string, v any) error {
		b, err := json.Marshal(v)
		meta.Part.files[path] = b
		return err
	}
	ts := r.all()
	idx, seen := byID(ts), map[string]int{}
	for _, t := range ts {
		if t.State == Landed && t.LandedAt.Before(g.Since) {
			continue
		}
		t.There = &There{State: t.State, Shown: shown(t, idx)}
		if err := put("tickets/"+t.ID+".json", t); err != nil {
			return err
		}
		meta.Part.Tickets = append(meta.Part.Tickets, t.ID)
		if t.State == Landed {
			continue
		}
		if sha := rev(r.Main, "refs/heads/"+r.Branch(t.ID)); sha != "" {
			meta.Refs[r.Branch(t.ID)] = sha
		}
		seen[t.ID] = r.seen(t.ID)
	}
	meta.Tickets = len(meta.Part.Tickets)
	for _, ep := range r.epicRecords() {
		if err := put("epics/"+ep.ID+".json", ep); err != nil {
			return err
		}
	}
	for _, q := range r.questions() {
		if err := put("questions/"+filepath.Base(r.questionFile(q.N)), q); err != nil {
			return err
		}
	}
	// A message numbered below the block is home's own, which has it: only how far they were read goes back.
	read := map[string]int{}
	for _, f := range listJSON(r.p("msgs")) {
		m, ok := readMsg(f)
		n, mine := seen[m.To]
		switch {
		case !ok || !mine:
		case m.N < g.Block && m.N <= n:
			read[m.To] = max(read[m.To], m.N)
		case m.N >= g.Block && m.N > n:
			if err := put("msgs/"+filepath.Base(f), m); err != nil {
				return err
			}
		}
	}
	for id, n := range read {
		meta.Part.files["seen/"+id] = []byte(strconv.Itoa(n))
	}
	return nil
}

// endPart ends the part built here: home holds it. The caller holds the move lock.
func (r *Repo) endPart(m movingMark) error {
	err := withLock(r.p("land.lock"), func() error {
		if tip := rev(r.Main, "refs/heads/"+r.Cfg.Base); tip != m.Tip {
			return fmt.Errorf("%s moved on %s since the part was packed: try again", r.Cfg.Base, machineName())
		}
		return writeJSON(r.p("part-ended.json"), partEnded{Move: m.Move, To: m.To, At: time.Now(), Lanes: m.Lanes})
	})
	if err != nil {
		return err
	}
	r.clearPart(m)
	return nil
}

// clearPart takes away what an ended part left here: its tickets with all that is about them, its worktrees and
// branches, and its agents' switch. The base stays where it is: the next part, or the project, moves it forward.
// moving.json goes last, so a clearing that is cut off is found and done again.
func (r *Repo) clearPart(m movingMark) {
	r.conductOff()
	for _, t := range r.all() {
		if fileExists(filepath.Join(r.WorktreePath(t.ID), ".git")) {
			r.retireWorktree(t.ID)
		}
		if t.State != Landed { // home has it; git keeps one that is checked out in a worktree with changes
			git(r.Main, "branch", "-D", "--quiet", r.Branch(t.ID))
		}
	}
	for _, d := range []string{"tickets", "epics", "msgs", "questions", "seen", "locks", "alive", "starting"} {
		os.RemoveAll(r.p(d))
		os.MkdirAll(r.p(d), 0o755)
	}
	for _, f := range []string{"focus.json", "schedule.json", "gate.json", "init.json"} {
		os.Remove(r.p(f))
	}
	os.RemoveAll(r.p("outbox"))
	os.Remove(r.p("guest.json"))
	os.Remove(r.p("moving.json"))
	r.event("PART went home to %s: nothing of the project is built here now", m.To)
	forget(r)
}

// settleEnded finishes the clearing of each part that ended on this machine and was cut off.
func settleEnded() {
	for dir := range registeredRepos() {
		var m movingMark
		var ended partEnded
		st := filepath.Join(dir, ".git", "swarm")
		if readJSON(filepath.Join(st, "moving.json"), &m) != nil || readJSON(filepath.Join(st, "part-ended.json"), &ended) != nil || m.Move != ended.Move {
			continue
		}
		if r, err := openRepoQuiet(dir); err == nil {
			r.resume(m.Move) // a part that ended is not built here again: this clears it
		}
	}
}

// ---- at home ----

// notHome starts a mark's Err when the part's machine answers and the part could not be fetched.
const notHome = "not brought home: "

// errReturned: the staged return is not there any more, which it is once it was put in place.
var errReturned = errors.New("no part is waiting here: the return was given up, or is done")

// partReturn is how a part came home.
type partReturn struct {
	On     string
	Landed int // tickets that landed there
	Left   int // unfinished ones
	Merge  string
}

func (p partReturn) say(project string) string {
	s := fmt.Sprintf("HOME part of %s from %s: %d landed there, %d unfinished; ", project, p.On, p.Landed, p.Left)
	if p.Merge == "" {
		return s + "nothing to merge"
	}
	return s + fmt.Sprintf("%s merges its line (swairm ticket show %s)", p.Merge, p.Merge)
}

func landedThere(t *Ticket) bool { return t.There != nil && t.There.State == Landed }

// awayWith: t is a ticket of the part m that has not come home.
func awayWith(t *Ticket, m partMark) bool { return t.State == Away && t.On == m.On }

// returned counts the tickets of a part that is home.
func (r *Repo) returned(m partMark) partReturn {
	out := partReturn{On: m.On, Merge: m.Merge}
	for _, id := range m.Tickets {
		t, err := r.load(id)
		switch {
		case err != nil || t.State == Cancelled:
		case t.State == Landed || awayWith(t, m) && landedThere(t):
			out.Landed++
		default:
			out.Left++
		}
	}
	return out
}

// moved is how a move from p stands there: moving, released or gone.
func (p Peer) moved(project, move string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := p.do(ctx, http.MethodGet, "/moved?project="+url.QueryEscape(project)+"&move="+url.QueryEscape(move), nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", replyErr(p, resp)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	return strings.TrimSpace(string(b)), err
}

// stagedReturn is the move in which part m is staged here whole and not in place yet, "" when there is none.
func (r *Repo) stagedReturn(m partMark) string {
	for _, f := range listJSON(incomingDir()) {
		var rec incoming
		if readJSON(f, &rec) == nil && rec.home() && rec.From == m.On && rec.Dir == r.Main && rec.Meta.Part.Block == m.Block {
			return rec.Move
		}
	}
	return ""
}

// home: what is staged is a part that comes back to this machine.
func (rec incoming) home() bool { return rec.Meta.Home && rec.Meta.Part != nil }

// mayPartBack says why a part from the machine from is not taken back, "" when it is the one that is out there.
func (r *Repo) mayPartBack(from string, block int) string {
	if m, ok := r.part(from); !ok || m.State != partOut || m.Block != block {
		return fmt.Sprintf("no such part of %s is out on %s", r.Name(), from)
	}
	return ""
}

// bringing holds the lock under which part m is brought home, so the daemon and a command do not both do it, and
// gives the mark as it is then.
func (r *Repo) bringing(m partMark, fn func(m partMark) error) error {
	os.MkdirAll(r.p("parts"), 0o755)
	l, ok := tryLock(r.p("parts", m.On+".lock"))
	if !ok {
		return errors.New("it is being fetched right now")
	}
	defer l.Close()
	if now, ok := r.part(m.On); !ok || now.Move != m.Move || now.State != partOut {
		return errPartGone
	} else {
		return fn(now)
	}
}

// bringHome fetches part m from the machine that built it and puts it in place here.
func (r *Repo) bringHome(e *Env, m partMark) (out partReturn, err error) {
	err = r.bringing(m, func(m partMark) error {
		p, ok := peers()[m.On]
		if !ok {
			return fmt.Errorf("%s is not paired with this machine any more: swairm pair, or swairm send here %s --lost", m.On, m.On)
		}
		e.say("FETCHING part of %s from %s", r.Name(), m.On)
		// An earlier try may have been cut off with the part staged: it stands as that machine says it does.
		move, state := r.stagedReturn(m), ""
		if move != "" {
			if state, err = p.moved(r.Name(), move); err != nil {
				return err
			}
			if state != "released" && state != "moving" {
				r.dropStaged(move)
				move = ""
			}
		}
		if move == "" {
			if move, err = r.stageReturn(p, m); err != nil {
				return err
			}
			state = "moving"
			if !strings.HasPrefix(m.Err, notHome) { // said once, not at each try of the daemon's
				r.event("FETCHING part from %s", m.On)
			}
		}
		if state == "moving" {
			r.followPart(m) // what its agents still told the owner goes with the part there
			if err := r.releaseReturn(p, move); err != nil {
				return err
			}
		}
		if out, err = finishReturn(move); errors.Is(err, errReturned) { // the daemon was first
			if now, ok := r.part(m.On); !ok || now.Move != m.Move || now.State == partHome {
				if ok && now.Move == m.Move {
					m = now
				}
				out, err = r.returned(m), nil
			}
		}
		return err
	})
	return out, err
}

// stageReturn has p pack part m and stages it here.
func (r *Repo) stageReturn(p Peer, m partMark) (move string, err error) {
	b, _ := json.Marshal(packAsk{Project: r.Name(), Have: r.tips(), Part: m.Block})
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	resp, err := p.do(ctx, http.MethodPost, "/pack", strings.NewReader(string(b)), "application/json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", replyErr(p, resp)
	}
	meta, err := stageMove(p.Name, resp.Body)
	if err != nil && meta.Move != "" {
		p.abort(r.Name(), meta.Move)
	}
	return meta.Move, err
}

// abort tells p that a move from it is not taken: it builds what it packed again.
func (p Peer) abort(project, move string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p.call(ctx, "/abort?project="+url.QueryEscape(project)+"&move="+url.QueryEscape(move), nil, nil)
}

// releaseReturn has p end the part that is staged here. When that fails the return is given up there and dropped
// here; when p does not say how it stands, the stage is left for settleIncoming.
func (r *Repo) releaseReturn(p Peer, move string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	err := p.call(ctx, "/release?project="+url.QueryEscape(r.Name())+"&move="+url.QueryEscape(move), nil, nil)
	cancel()
	if err == nil {
		return nil
	}
	p.abort(r.Name(), move) // does nothing to a part that did end
	switch state, serr := p.moved(r.Name(), move); {
	case serr != nil:
		return fmt.Errorf("%v (it is fetched, and put in place once %s says the part ended there)", err, p.Name)
	case state == "released":
		return nil
	case state == "gone":
		r.dropStaged(move)
	}
	return err
}

// finishReturn puts a part that is staged here and released there in place.
func finishReturn(move string) (out partReturn, err error) {
	recF := filepath.Join(incomingDir(), move+".json")
	err = withLock(recF+".lock", func() error {
		var rec incoming
		if readJSON(recF, &rec) != nil || !rec.home() {
			return errReturned
		}
		r, err := openRepo(rec.Dir)
		if err != nil {
			return err
		}
		stage := r.p("incoming", move)
		if !fileExists(stage) {
			os.Remove(recF)
			return errors.New("what was staged of the part is gone")
		}
		if out, err = r.partBack(rec, stage); err != nil {
			return err
		}
		r.dropStaged(move)
		if cached, _, err := repoByName(r.Name()); err == nil {
			forget(cached)
		}
		return nil
	})
	return out, err
}

// partBack puts a staged part in place. Cut off at any point, it can be done again: a message or a ticket that is in
// place already is left as it is, and the mark changes last.
func (r *Repo) partBack(rec incoming, stage string) (partReturn, error) {
	meta := rec.Meta
	m, ok := r.part(rec.From)
	if !ok || m.Block != meta.Part.Block || m.State == partHome { // all of it was done but dropping the stage
		return r.returned(m), nil
	}
	if m.State != partOut {
		return partReturn{}, errors.New(m.taken(r.Name()))
	}
	tip := meta.Refs[meta.Base]
	if _, err := git(r.Main, "update-ref", partRef(m.On), tip); err != nil {
		return partReturn{}, err
	}
	ts, renamed := r.theirTickets(m, stage)
	as := func(id string) string { return cmp.Or(renamed[id], id) }
	for _, f := range listJSON(filepath.Join(stage, "state", "epics")) {
		if here := r.p("epics", filepath.Base(f)); !fileExists(here) {
			os.MkdirAll(filepath.Dir(here), 0o755)
			os.Rename(f, here)
		}
	}
	if err := r.takeMsgs(stage, m.Block, as); err != nil {
		return partReturn{}, err
	}
	for _, f := range listJSON(filepath.Join(stage, "state", "questions")) {
		var q Question
		if readJSON(f, &q) != nil {
			continue
		}
		q.On, q.From = "", as(q.From)
		here := r.questionFile(q.N)
		if err := withLock(here+".lock", func() error { return writeJSON(here, q) }); err != nil {
			return partReturn{}, err
		}
	}
	if err := r.takeThere(m, ts, time.Now(), 0); err != nil {
		return partReturn{}, err
	}
	for name, sha := range meta.Refs {
		id := as(strings.TrimPrefix(name, r.Branch("")))
		if name == meta.Base || !slices.ContainsFunc(ts, func(t Ticket) bool { return t.ID == id }) {
			continue
		}
		if err := r.placeBranch(r.Branch(id), sha, m.On); err != nil {
			return partReturn{}, err
		}
	}
	return r.takeBack(m, tip)
}

// theirTickets are the staged tickets to put in place: none that is in place already, nor one that was home's to
// begin with. One whose id home gave to another ticket meanwhile is renamed after its machine; renamed holds those.
func (r *Repo) theirTickets(m partMark, stage string) (ts []Ticket, renamed map[string]string) {
	renamed = map[string]string{}
	var all []Ticket
	for _, f := range listJSON(filepath.Join(stage, "state", "tickets")) {
		var t Ticket
		if readJSON(f, &t) != nil || !idRe.MatchString(t.ID) || t.There == nil {
			continue
		}
		if old, err := r.load(t.ID); err == nil && !awayWith(old, m) && !slices.Contains(m.Tickets, t.ID) {
			if old.State == Landed && old.Commit == t.Commit {
				continue
			}
			renamed[t.ID] = t.ID + "-" + m.On
		}
		all = append(all, t)
	}
	as := func(id string) string { return cmp.Or(renamed[id], id) }
	for _, t := range all {
		if was := t.ID; as(was) != was {
			t.ID = as(was)
			r.event("RENAMED %s from %s is %s here: %s is another ticket", was, m.On, t.ID, was)
		}
		for i, d := range t.Deps {
			t.Deps[i] = as(d)
		}
		t.FollowUpOf = as(t.FollowUpOf)
		if old, err := r.load(t.ID); err == nil && !awayWith(old, m) {
			continue
		}
		ts = append(ts, t)
	}
	return ts, renamed
}

// takeMsgs puts a staged part's messages in place, each under the next number here: a reader is shown what is above
// the last one it saw, and a number of the part's block would hide what is sent here afterwards. A message's new
// number is in its file's name before it is sent, so doing this again sends none twice.
func (r *Repo) takeMsgs(stage string, block int, as func(string) string) error {
	dir := filepath.Join(stage, "state", "msgs")
	for _, f := range listJSON(dir) {
		var m Msg
		if err := readJSON(f, &m); err != nil {
			return err
		}
		n := 0
		if c, _ := fmt.Sscanf(filepath.Base(f), "as-%d-", &n); c != 1 {
			var err error
			if n, err = r.next("msg"); err != nil {
				return err
			}
			to := filepath.Join(dir, fmt.Sprintf("as-%d-%s", n, filepath.Base(f)))
			if err := os.Rename(f, to); err != nil {
				return err
			}
			f = to
		}
		m.N, m.To, m.From = n, as(m.To), as(m.From)
		if err := writeJSON(r.p("msgs", fmt.Sprintf("%08d.json", n)), m); err != nil {
			return err
		}
		os.Remove(f)
	}
	es, _ := os.ReadDir(filepath.Join(stage, "state", "seen"))
	for _, e := range es { // home's own messages that were read there
		if n, err := strconv.Atoi(readFile(filepath.Join(stage, "state", "seen", e.Name()))); err == nil && n < block {
			r.markSeen(as(e.Name()), n)
		}
	}
	return nil
}

// takeBack makes a part home's whose tickets are here as they were there. Its line, up to tip, gets a merge ticket;
// the tickets that landed on it stay away until that lands, every other one waits for it. A line the base has already
// needs no merge: its part is done with. The claim lock keeps a builder from starting a ticket half way.
func (r *Repo) takeBack(m partMark, tip string) (out partReturn, err error) {
	var merge *Ticket
	err = withLock(r.p("claim.lock"), func() error {
		if now, ok := r.part(m.On); !ok || now.Move != m.Move || now.State != partOut {
			return errPartGone
		} else {
			m = now
		}
		if !r.isAncestor(tip, "refs/heads/"+r.Cfg.Base) {
			if merge, err = r.mergeOf(m, tip); err != nil {
				return err
			}
			m.Merge = merge.ID
		}
		for _, id := range m.Tickets {
			if t, err := r.load(id); err != nil || !awayWith(t, m) || landedThere(t) {
				continue
			}
			if _, err := r.update(id, func(t *Ticket) error {
				if t.State = m.Was[id]; t.There != nil {
					t.State = t.There.State
				}
				if t.State == Building || t.State == "" {
					t.State, t.HandedOver, t.NotBefore = Open, time.Now(), time.Time{}
				}
				if merge != nil && t.State != Cancelled && !slices.Contains(t.Deps, merge.ID) {
					t.Deps = append(slices.Clone(t.Deps), merge.ID)
				}
				t.dateWhy, t.quiet = "its part came home from "+m.On, true
				return nil
			}); err != nil {
				return err
			}
		}
		if merge == nil {
			r.landTheirs(m)
			out = r.returned(m)
			r.forgetPart(m)
			return nil
		}
		out = r.returned(m)
		return r.setOut(m, func(p *partMark) {
			p.State, p.Merge, p.Tip, p.Err, p.Idle = partHome, merge.ID, tip, "", time.Time{}
		})
	})
	if err != nil {
		return out, err
	}
	r.event("%s", strings.TrimSuffix(out.say(r.Name()), " (swairm ticket show "+out.Merge+")"))
	if merge != nil { // it may have landed before the part was marked home
		if t, err := r.load(merge.ID); err == nil && t.State == Landed {
			r.partMerged(t)
		}
	}
	return out, nil
}

// mergeOf is the ticket that merges the part's line, the one there is when the part was put in place before and
// that was cut off.
func (r *Repo) mergeOf(m partMark, tip string) (*Ticket, error) {
	for _, t := range r.all() {
		if t.Merges == tip && t.State != Cancelled {
			return t, nil
		}
	}
	var theirs []*Ticket
	for _, id := range m.Tickets {
		if t, err := r.load(id); err == nil && awayWith(t, m) && landedThere(t) {
			theirs = append(theirs, t)
		}
	}
	slices.SortStableFunc(theirs, func(a, b *Ticket) int { return a.LandedAt.Compare(b.LandedAt) })
	return r.fileMerge(mergeAsk{Line: tip, Fork: m.Fork, From: m.On, What: r.termWords(m.Terms), Theirs: theirs})
}

// termWords says what the terms of a part pick: a feature by its title. Tickets named one by one that are all of one
// feature, as spread sends them, are said as that feature.
func (r *Repo) termWords(terms []string) string {
	feature := ""
	for i, w := range terms {
		id, ok := strings.CutPrefix(w, "id:")
		if t, err := r.load(id); !ok || err != nil || t.Epic == "" || i > 0 && !strings.EqualFold(t.Epic, feature) {
			feature = ""
			break
		} else {
			feature = t.Epic
		}
	}
	if feature != "" {
		terms = []string{"epic:" + feature}
	}
	var ws []string
	for _, w := range terms {
		k, v, _ := strings.Cut(w, ":")
		if k == "epic" {
			for _, ep := range r.epicRecords() {
				if strings.EqualFold(ep.ID, v) && ep.Title != "" {
					v = strconv.Quote(ep.Title)
				}
			}
		}
		ws = append(ws, strings.TrimSpace(k+" "+v))
	}
	return cmp.Or(strings.Join(ws, ", "), "a part of "+r.Name())
}

// landTheirs lands the part's tickets that landed on its line, which the base has now, each with its commit there.
func (r *Repo) landTheirs(m partMark) {
	for _, id := range m.Tickets {
		if _, err := r.update(id, func(t *Ticket) error {
			if !awayWith(t, m) || !landedThere(t) {
				return errPartGone
			}
			t.State, t.LandedAt, t.quiet = Landed, time.Now(), true
			return nil
		}); err == nil {
			r.afterLanding(id)
		}
	}
}

// forgetPart drops the part's mark and what was kept of its line; true for the one caller that dropped it.
func (r *Repo) forgetPart(m partMark) (dropped bool) {
	r.editParts(func(ps []partMark) ([]partMark, error) {
		n := len(ps)
		ps = slices.DeleteFunc(ps, func(p partMark) bool { return p.On == m.On && p.Move == m.Move })
		dropped = len(ps) < n
		return ps, nil
	})
	if dropped {
		git(r.Main, "update-ref", "-d", partRef(m.On))
		os.Remove(r.partAgents(m.On))
	}
	return dropped
}

// partMerged finishes the part whose line the landed ticket merged: what landed there is landed here now. It is
// whether there was one; the owner is told of the merge and the part together.
func (r *Repo) partMerged(merge *Ticket) bool {
	i := slices.IndexFunc(r.parts(), func(p partMark) bool { return p.State == partHome && p.Merge == merge.ID })
	if i < 0 {
		return false
	}
	m := r.parts()[i]
	r.landTheirs(m)
	n := 0
	for _, id := range m.Tickets { // an unfinished one waited for the merge: what is landed now landed there
		if t, err := r.load(id); err == nil && t.State == Landed {
			n++
		}
	}
	if r.forgetPart(m) {
		r.event("MERGED part of %s: %d tickets landed", m.On, n)
		r.announceOn(merge.ID, "landed", fmt.Sprintf("%s: the part built on %s is merged, %d tickets landed", short(merge.Commit), m.On, n), "")
	}
	return true
}

// ---- a machine that is gone for good ----

// partLost takes back part m from a machine that will not answer again: what home fetched of its line is merged,
// with the tickets whose commit is in it as landed there; every other ticket is home's as it was last seen, from the
// branch it was sent with. lost are the ones whose work there is not here.
func (r *Repo) partLost(m partMark) (out partReturn, lost []string, err error) {
	err = r.bringing(m, func(m partMark) error {
		if move := r.stagedReturn(m); move != "" { // all of it was fetched: nothing is lost
			out, err = finishReturn(move)
			return err
		}
		tip := cmp.Or(rev(r.Main, partRef(m.On)), m.Fork)
		for _, id := range m.Tickets {
			gone := false
			if _, err := r.update(id, func(t *Ticket) error {
				if !awayWith(t, m) {
					return errPartGone
				}
				if t.There == nil {
					t.There = &There{State: m.Was[id]}
				}
				t.quiet = true
				switch s := t.There.State; {
				case s == Landed && (t.Commit == "" || r.isAncestor(t.Commit, tip)):
				case s == Landed || s == Building || s == InReview:
					gone = true
					t.There.State, t.Commit, t.LandedAt, t.Conflict = Open, "", time.Time{}, nil
					t.Results, t.ResultsFor, t.HandedOver = nil, "", time.Time{}
				}
				return nil
			}); err != nil {
				continue
			}
			if gone {
				lost = append(lost, id)
				r.send("swairm", id, fmt.Sprintf("What was built of this on %s is lost: that machine is gone. Your branch is as it was when the ticket was sent there, so what the notes say was done since is not in it.", m.On))
			}
		}
		out, err = r.takeBack(m, tip)
		return err
	})
	return out, lost, err
}

// ---- swairm send here ----

// partsHere is `swairm send here [<machine>] [--lost]` at home while parts are out: it brings each home, or the one
// named.
func partsHere(e *Env, r *Repo, machine string, lost bool) int {
	ps := r.parts()
	if machine != "" {
		exact := func(p partMark) bool { return p.On == machine }
		if !slices.ContainsFunc(ps, exact) { // a part of its name that only one has, as everywhere
			exact = func(p partMark) bool { return strings.Contains(p.On, machine) }
		}
		if ps = slices.DeleteFunc(ps, func(p partMark) bool { return !exact(p) }); len(ps) != 1 {
			var on []string
			for _, p := range r.parts() {
				on = append(on, p.On)
			}
			e.say("NONE no part of %s is on %q; parts are on: %s", r.Name(), machine, cmp.Or(strings.Join(on, ", "), "no machine"))
			return 1
		}
	} else if lost {
		e.say("REFUSED name the machine that is gone for good: swairm send here <machine> --lost")
		return 1
	}
	code := 0
	for _, m := range ps {
		var out partReturn
		var gone []string
		var err error
		switch {
		case m.State == partSending:
			e.say("SENDING the part for %s is on its way there: run this again in a minute", m.On)
			code = 1
			continue
		case m.State == partHome:
			e.say("%s", r.returned(m).say(r.Name()))
			continue
		case lost:
			out, gone, err = r.partLost(m)
		default:
			out, err = r.bringHome(e, m)
		}
		if err != nil {
			e.say("NOT FETCHED part of %s from %s: %v", r.Name(), m.On, err)
			code = 1
			continue
		}
		e.say("%s", out.say(r.Name()))
		if lost {
			e.say("LOST %s", lostNote(m, gone))
			r.event("LOST part on %s: %s", m.On, lostNote(m, gone))
		}
	}
	return code
}

// lostNote says what of a lost part is not here.
func lostNote(m partMark, gone []string) string {
	s := "what " + m.On + " did "
	if m.Seen.IsZero() {
		s += "is not here: it never answered"
	} else {
		s += "after " + m.Seen.Local().Format("Jan 2 15:04") + " is not here"
	}
	if len(gone) > 0 {
		s += "; built again from the branch it was sent with: " + strings.Join(gone, ", ")
	}
	return s + ". Should " + m.On + " turn up again, stop its agents there: swairm conduct off"
}
