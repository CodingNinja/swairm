package app

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// One project on two machines, from the first send to the last landing (decision 0097). The parts of it each have
// their own tests; these put a real send, the daemon's passes, a real return and the merge one after the other.
// The tests play every builder with swairm's own commands (start, save, done): no agent command runs on either
// machine. This process is home, and what its daemon does every 15 seconds is homePass.

// runAs is one swairm command on the other machine, in dir, as who (a builder is its ticket's id).
func (m *otherMachine) runAs(who, dir string, args ...string) string {
	c := exec.Command(os.Getenv("SWAIRM_SELF"), args...)
	c.Dir, c.Env = dir, append(slices.Clone(m.env), "SWAIRM_AS="+who)
	out, _ := c.CombinedOutput()
	return string(out)
}

// stop ends the machine's daemon: it answers nothing until startAgain.
func (m *otherMachine) stop(t *testing.T) {
	t.Helper()
	(&partPair{t: t, m: m}).stop()
}

// homePass is home's daemon's pass over what other machines build (followAway), and what it said.
func homePass() string {
	var said bytes.Buffer
	followAway(&Env{Out: &said})
	return said.String()
}

// partOf is the part the machine builds, which must be there.
func partOf(t *testing.T, r *Repo, machine string) partMark {
	t.Helper()
	p, ok := r.part(machine)
	if !ok {
		t.Fatalf("no part on %s: %+v", machine, r.parts())
	}
	return p
}

// has says whether the branch in the checkout dir holds the commit.
func has(dir, commit, branch string) bool { return commit != "" && inHistory(dir, commit, branch) }

func TestPartLifeOnTwoMachines(t *testing.T) {
	m := pairedMachine(t, "life-a")
	// Its init fails on the other machine until the test has set that machine up, so its supervisor starts no agent.
	d := namedRepo(t, "lifeproj", `{"conduct": false, "lanes": 2, "spread": {"life-a": 3}, "spread_min": 3,
		"init": "test -f ~/set-up || { echo NEEDS YOU: set this machine up; exit 1; }"}`)
	commitOn(t, d, "shared", "shared.txt", abc(0, ""))
	r := mustRepo(t, d)
	out, c := sw(t, d, "", "epic", "new", "f", "--title", "The feature", "--brief", "What it is")
	must(t, "f", out, c)
	newTicket(t, d, "a", "--epic", "f", "--scope", "shared.txt")
	newTicket(t, d, "b", "--epic", "f", "--deps", "a", "--scope", "b.txt")
	newTicket(t, d, "c", "--epic", "f", "--scope", "c.txt")
	newTicket(t, d, "ours", "--scope", "shared.txt")
	fork := rev(d, "main")
	there := m.checkout("lifeproj")
	st := func(id string) *Ticket { t.Helper(); return mustLoad(t, r, id) }
	thereRun, hereRun := onMachine(t, m), here(t)

	// Home's supervisor sends the feature by itself.
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	peers()[m.name].lookAt()
	spreadPass(t, s)
	p := partOf(t, r, "life-a")
	if p.State != partOut || !slices.Equal(p.Tickets, []string{"a", "b", "c"}) || p.Fork != fork || p.Block != 10000 || p.Lanes != 3 {
		t.Fatalf("the feature should be out: %+v\n%s", p, s.e.Out)
	}
	if eventCount(r, "SPREAD feature f to life-a: 3 tickets") != 1 || st("ours").State != Open {
		t.Fatalf("spread says so once, and a ticket of no feature stays:\n%s", readFile(r.p("events.log")))
	}
	rr := mustRepo(t, there)
	if g, ok := rr.partGuest(); !ok || g.For != machineName() || len(rr.all()) != 3 || rev(there, "main") != fork || !rr.initWaits() {
		t.Fatalf("the other machine builds the part on a line that starts at the base: %+v, %d tickets", g, len(rr.all()))
	}
	if f, on := rr.conductFlag(); !on || f.Lanes != 3 {
		t.Fatalf("with the lanes spread names: %+v %v", f, on)
	}
	out, c = sw(t, d, "", "start", "a")
	if must(t, "AWAY a is built on life-a", out, c); c == 0 {
		t.Fatal("a ticket that is away must not start at home")
	}
	out, c = sw(t, d, "", "start", "a", "--force")
	if must(t, "AWAY a is built on life-a", out, c); c == 0 || st("a").State != Away {
		t.Fatal("not with --force either")
	}

	// The builder there asks the owner, who answers at home; home files a ticket that waits for one of the part.
	hdir, _, asked := heraldStub(t)
	write(t, filepath.Join(hdir, "reply"), `{"activationType":"dismissed"}`)
	must(t, "ASKED Q10001", m.runAs("a", there, "ask", "human", "Which colour?"), 0)
	homePass()
	asked("Swarm question from a", "Which colour?")
	t.Setenv("SWAIRM_NO_NOTIFY", "1")
	if q, ok := r.question(10001); !ok || q.On != "life-a" || q.Text != "Which colour?" {
		t.Fatalf("the question should be at home: %+v", q)
	}
	out, c = sw(t, d, "human", "answer", "10001", "blue")
	must(t, "ANSWERED", out, c)
	if q, ok := rr.question(10001); !ok || q.Answer != "blue" {
		t.Fatalf("the answer should be there: %+v", q)
	}
	newTicket(t, d, "waits", "--deps", "c", "--scope", "waits.txt")
	out, c = sw(t, d, "", "ticket", "new", "--title", "made here", "--scope", "here.txt")
	must(t, "NEW t-1", out, c)

	// Both machines build: a there and ours here change the same line of the same file. A ticket is filed there.
	buildIn(t, there, "a", thereRun, "shared.txt", abc(5, "line"))
	buildIn(t, d, "ours", hereRun, "shared.txt", abc(5, "base"))
	buildIn(t, there, "b", thereRun, "b.txt", "b\n")
	buildIn(t, there, "c", thereRun, "c.txt", "c\n")
	must(t, "NEW t-10001", thereRun(there, "ticket", "new", "--title", "found there", "--scope", "extra.txt"), 0)
	buildIn(t, there, "t-10001", thereRun, "extra.txt", "extra\n")
	line, base := rev(there, "main"), rev(d, "main")
	commits := map[string]string{}
	for _, id := range []string{"a", "b", "c", "t-10001"} {
		if commits[id] = mustLoad(t, rr, id).Commit; !has(there, commits[id], "main") {
			t.Fatalf("%s should have landed on the line there", id)
		}
	}
	homePass()
	homePass()
	p = partOf(t, r, "life-a")
	if p.State != partOut || !p.Idle.IsZero() || p.Tip != line || rev(d, partRef("life-a")) != line || !slices.Equal(p.Tickets, []string{"a", "b", "c", "t-10001"}) {
		t.Fatalf("it is followed, and not home while its machine is not set up: %+v", p)
	}
	// Neither base is moved by the other machine: the line has none of home's commits, home's base none of the line's.
	if rev(d, "main") != base || rev(there, "main") != line || has(d, commits["a"], "main") || has(there, st("ours").Commit, "main") {
		t.Fatal("a base was moved by the other machine")
	}
	for id := range commits {
		if x := st(id); x.State != Away || x.On != "life-a" || x.There == nil || x.There.State != Landed || !x.LandedAt.IsZero() && x.State == Landed {
			t.Fatalf("%s is away, landed there: %+v %+v", id, x.Live, x.There)
		}
	}
	if s := shown(st("waits"), byID(r.all())); s != "waiting" {
		t.Fatalf("what waits for a ticket of the part is %s", s)
	}
	out, _ = sw(t, d, "", "status")
	must(t, "4 tickets (4 landed there), 4 commit(s) on its line, the base is 1 ahead", out, 0)

	// The owner sets that machine up; nothing is left to do there, and after two passes the part is home.
	write(t, filepath.Join(m.userHome, "set-up"), "")
	must(t, "INIT passed on life-a", thereRun(there, "init"), 0)
	if said := homePass(); strings.Contains(said, "HOME") || partOf(t, r, "life-a").Idle.IsZero() {
		t.Fatalf("idle once is not home yet: %s", said)
	}
	must(t, "HOME part of lifeproj from life-a: 4 landed there, 0 unfinished; merge-1 merges its line", homePass(), 0)
	_, on := rr.conductFlag()
	_, guest := rr.partGuest()
	if n := len(rr.all()); n != 0 || on || guest || rev(there, "main") != line || len(listJSON(rr.p("agents"))) != 0 {
		t.Fatalf("the other machine has %d tickets left, agents on %v, guest %v, %d agents were started", n, on, guest, len(listJSON(rr.p("agents"))))
	}
	if p = partOf(t, r, "life-a"); p.State != partHome || p.Merge != "merge-1" || rev(d, "main") != base {
		t.Fatalf("home: %+v", p)
	}
	for id := range commits {
		if x := st(id); x.State != Away || x.There.State != Landed {
			t.Fatalf("%s must not be landed before the merge: %+v", id, x.Live)
		}
	}
	mt := st("merge-1")
	for _, want := range []string{`a "ticket a": why a is so`, `t-10001 "found there": why t-10001 is so`, `ours "ticket ours": why ours is so`, "Files both sides changed (1): shared.txt"} {
		must(t, want, mt.Brief, 0)
	}
	if mt.Merges != line || mt.Priority != 1 || mt.Model != mergerModel || mt.Title != `Merge feature f built on life-a: 4 tickets` {
		t.Fatalf("merge-1 %q: %+v", mt.Title, mt)
	}
	homePass() // a pass more changes nothing
	if x := st("a"); x.State != Away || len(r.parts()) != 1 {
		t.Fatalf("a pass after it came home changed it: %+v", x.Live)
	}

	// The merge ticket's builder resolves the conflict; it lands as one commit on the base and the line.
	out, c = sw(t, d, "", "start", "merge-1")
	must(t, "CONFLICTS in 1 file(s)", out, c)
	must(t, `shared.txt · on main by ours "ticket ours" · on the line by a "ticket a"`, out, c)
	wt := r.WorktreePath("merge-1")
	write(t, filepath.Join(wt, "shared.txt"), abc(5, "line and base"))
	sw(t, wt, "", "save", "kept both")
	out, c = sw(t, wt, "", "done", "both sides kept")
	must(t, "LANDED merge-1", out, c)
	if got := strings.Fields(mustGit(d, "rev-list", "--parents", "-n", "1", "main")); len(got) != 3 || got[1] != base || got[2] != line {
		t.Fatalf("the base should be one commit on the base as it was (%s) and the line (%s): %v", base, line, got)
	}
	for id, commit := range commits {
		if x := st(id); x.State != Landed || x.Commit != commit || x.On != "" || !has(d, commit, "main") {
			t.Fatalf("%s is landed with the merge, at its commit there (%s): %+v", id, commit, x.Live)
		}
	}
	if len(r.parts()) != 0 || rev(d, partRef("life-a")) != "" || eventCount(r, "MERGED part of life-a: 4 tickets landed") != 1 {
		t.Fatalf("the part is done with: %+v", r.parts())
	}
	if g := r.gateState(); !slices.Contains(g.Since, "t-10001") || !slices.Contains(g.Since, "merge-1") {
		t.Fatalf("the gate counts them as landings: %v", g.Since)
	}

	// What waited for the part is built at home, and every ticket of both sides is landed in one base.
	buildIn(t, d, "waits", hereRun, "waits.txt", "waits\n")
	buildIn(t, d, "t-1", hereRun, "here.txt", "here\n")
	for _, x := range r.all() {
		if x.State != Landed || !has(d, x.Commit, "main") {
			t.Fatalf("%s is %s at %q, which the base should hold", x.ID, x.State, x.Commit)
		}
	}
	if len(r.all()) != 8 {
		t.Fatalf("%d tickets", len(r.all()))
	}
	for f, want := range map[string]string{"shared.txt": abc(5, "line and base"), "b.txt": "b\n", "c.txt": "c\n", "extra.txt": "extra\n", "waits.txt": "waits\n", "here.txt": "here\n"} {
		if got := readFile(filepath.Join(d, f)); got != want {
			t.Fatalf("%s on the base: %q", f, got)
		}
	}

	// The next feature goes to the same machine by itself: its checkout, left on the line, takes the base as it is
	// now, and what is made there is numbered from a block of its own. It is not set up for it, so no agent starts.
	os.Remove(filepath.Join(m.userHome, "set-up"))
	for _, id := range []string{"g1", "g2", "g3"} {
		newTicket(t, d, id, "--epic", "g")
	}
	peers()[m.name].lookAt()
	spreadPass(t, s)
	if p = partOf(t, r, "life-a"); p.State != partOut || p.Block != 20000 || rev(there, "main") != rev(d, "main") {
		t.Fatalf("the next part: %+v, the base there %s, here %s\n%s", p, rev(there, "main"), rev(d, "main"), s.e.Out)
	}
	must(t, "NEW t-20001", thereRun(there, "ticket", "new", "--title", "found later"), 0)
	sendHereOK(t, d, "HOME part of lifeproj from life-a: 0 landed there, 4 unfinished; nothing to merge")
	if x := st("t-20001"); x.State != Open || len(x.Deps) != 0 || st("g1").State != Open || len(r.parts()) != 0 {
		t.Fatalf("nothing was built of it: its tickets are home's as they were: %+v, parts %+v", x.Live, r.parts())
	}
	if len(listJSON(rr.p("agents"))) != 0 || len(listJSON(r.p("agents"))) != 0 {
		t.Fatal("an agent was started")
	}
}

func TestHomeGoesOnWhileTheOtherMachineIsOff(t *testing.T) {
	m := pairedMachine(t, "off-a")
	d := namedRepo(t, "offproj", `{"conduct": false, "init": "exit 1"}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f", "--scope", "a.txt")
	newTicket(t, d, "b", "--epic", "f", "--scope", "b.txt")
	newTicket(t, d, "ours", "--scope", "ours.txt")
	out, c := sw(t, d, "", "send", "off-a", "epic:f")
	must(t, "SENT part of offproj to off-a: 2 tickets", out, c)
	there := m.checkout("offproj")
	rr := mustRepo(t, there)
	thereRun := onMachine(t, m)
	st := func(id string) *Ticket { t.Helper(); return mustLoad(t, r, id) }
	board := boardOf(t)

	// A builder is at work there when the machine goes off.
	must(t, "STARTED a", thereRun(there, "start", "a"), 0)
	homePass()
	seen := partOf(t, r, "off-a")
	if x := st("a"); seen.Seen.IsZero() || seen.Err != "" || x.There == nil || x.There.State != Building {
		t.Fatalf("followed: %+v, a %+v", seen, x.There)
	}
	m.stop(t)
	must(t, "FOLLOWING the part of offproj on off-a: ", homePass(), 0)
	if said := homePass(); strings.Contains(said, "offproj") {
		t.Fatalf("said once, not at every pass: %s", said)
	}

	// Home shows the part as it last saw it, and says since when.
	p := partOf(t, r, "off-a")
	if p.State != partOut || p.Err == "" || !p.Seen.Equal(seen.Seen) || p.Tip != seen.Tip {
		t.Fatalf("a machine that does not answer changes only why: %+v", p)
	}
	if x := st("a"); x.State != Away || x.There.State != Building || st("b").State != Away {
		t.Fatalf("its tickets stay as last seen: %+v", x.There)
	}
	out, _ = sw(t, d, "", "status")
	must(t, "2 tickets (1 building, 1 ready there)", out, 0)
	must(t, "; not reachable since "+p.Seen.Local().Format("Jan 2 15:04")+": ", out, 0)
	out, _ = sw(t, d, "", "ticket", "list")
	must(t, "(on off-a: building", out, 0)
	bs, by := board.state("offproj")
	if len(bs.Parts) != 1 || bs.Parts[0].Err == "" || !bs.Parts[0].Seen.Equal(p.Seen) || bs.Parts[0].Count[Building] != 1 || by["a"].There != Building {
		t.Fatalf("the board: %+v, a %+v", bs.Parts, by["a"])
	}

	// Home goes on: its own tickets start and land, and nothing of the part is taken over or half fetched.
	buildIn(t, d, "ours", here(t), "ours.txt", "ours\n")
	newTicket(t, d, "next", "--scope", "next.txt")
	buildIn(t, d, "next", here(t), "next.txt", "next\n")
	for _, args := range [][]string{{"start", "a"}, {"start", "a", "--force"}, {"ticket", "show", "a"}, {"send", "here"}} {
		if out, c = sw(t, d, "", args...); c == 0 {
			t.Fatalf("%v should fail while off-a is off: %s", args, out)
		}
	}
	must(t, "NOT FETCHED part of offproj from off-a", out, c)
	if p = partOf(t, r, "off-a"); p.State != partOut || st("a").State != Away || rev(d, "swarm/a") != "" && fileExists(r.WorktreePath("a")) {
		t.Fatalf("the part is still out: %+v", p)
	}

	// The other machine builds what it holds without home: its builder lands a and files a ticket.
	wt := filepath.Join(there, ".worktrees", "a")
	write(t, filepath.Join(wt, "a.txt"), "a\n")
	thereRun(wt, "save", "wrote a")
	must(t, "LANDED a", thereRun(wt, "done", "made a"), 0)
	must(t, "NEW t-10001", thereRun(there, "ticket", "new", "--title", "found while off"), 0)
	homePass()
	if x := st("a"); x.There.State != Building || fileExists(r.ticketFile("t-10001")) {
		t.Fatalf("home cannot know yet: %+v", x.There)
	}

	// It is back: the part is followed again, with what happened meanwhile.
	m.startAgain(t)
	must(t, "FOLLOWING the part of offproj on off-a: it answers again", homePass(), 0)
	p = partOf(t, r, "off-a")
	if p.Err != "" || !p.Seen.After(seen.Seen) || p.Tip != rev(there, "main") || rev(d, partRef("off-a")) != p.Tip {
		t.Fatalf("followed again: %+v", p)
	}
	if x, n := st("a"), st("t-10001"); x.There.State != Landed || n.State != Away || n.On != "off-a" || !slices.Equal(p.Tickets, []string{"a", "b", "t-10001"}) {
		t.Fatalf("a landed there and a ticket was filed there: %+v, %+v, part %v", x.There, n.Live, p.Tickets)
	}
	if g, ok := rr.partGuest(); !ok || g.Block != 10000 {
		t.Fatalf("its daemon started again, it still builds the part: %+v", g)
	}
	must(t, "NEW t-10002", thereRun(there, "ticket", "new", "--title", "found after"), 0)
	out, _ = sw(t, d, "", "status")
	must(t, "; seen ", out, 0)

	// And the part comes home and is merged as if nothing had happened.
	buildIn(t, there, "b", thereRun, "b.txt", "b\n")
	sendHereOK(t, d, "HOME part of offproj from off-a: 2 landed there, 2 unfinished; merge-1 merges its line")
	out, c = sw(t, d, "", "start", "merge-1")
	must(t, "the merge was clean and is committed", out, c)
	out, c = sw(t, r.WorktreePath("merge-1"), "", "done", "clean")
	must(t, "LANDED merge-1", out, c)
	for _, f := range []string{"a.txt", "b.txt", "ours.txt", "next.txt"} {
		if !fileExists(filepath.Join(d, f)) {
			t.Fatalf("%s is not on the base", f)
		}
	}
	idx := byID(r.all())
	if st("a").State != Landed || st("b").State != Landed || shown(st("t-10001"), idx) != "ready" || shown(st("t-10002"), idx) != "ready" || len(r.parts()) != 0 {
		t.Fatalf("after the merge: a %s, b %s, parts %+v", st("a").State, st("b").State, r.parts())
	}
	if time.Since(st("a").LandedAt) > time.Minute {
		t.Fatalf("a landed here with the merge: %v", st("a").LandedAt)
	}
}

// A merge ticket is landed by its landing alone. Set landed by hand, the tickets of its part would be landed in a
// base that does not hold their line; cancelled, they would wait for it for ever.
func TestMergeTicketIsNotLandedByHand(t *testing.T) {
	d, line, r := twoLines(t, `{"conduct": false}`)
	commitOn(t, line, "theirs", "line.txt", "x\n")
	tip := rev(line, "HEAD")
	newTicket(t, d, "theirs")
	r.update("theirs", func(t *Ticket) error {
		t.State, t.On, t.Commit, t.There = Away, "gone-a", tip, &There{State: Landed}
		return nil
	})
	mt := asksMerge(t, r, line)
	if err := r.setPart("gone-a", func(p *partMark) error {
		*p = partMark{State: partHome, Move: "m1", Tickets: []string{"theirs"}, Merge: mt.ID, Tip: tip}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{Landed, Cancelled} {
		out, c := sw(t, d, "", "ticket", "set", mt.ID, "state="+state)
		if must(t, "REFUSED "+mt.ID+" merges ", out, c); c == 0 {
			t.Fatalf("state=%s by hand: %s", state, out)
		}
		followParts(&Env{Out: &bytes.Buffer{}}, r)
		if x := mustLoad(t, r, "theirs"); x.State != Away || len(r.parts()) != 1 || mustLoad(t, r, mt.ID).State != Open {
			t.Fatalf("after state=%s the part's ticket is %s, parts %+v", state, x.State, r.parts())
		}
	}
	// The owner merged the line with git: the base holds it, and the ticket may be set landed.
	if _, err := git(d, "merge", "--quiet", "--no-ff", "-m", "by hand", tip); err != nil {
		t.Fatal(err)
	}
	out, c := sw(t, d, "", "ticket", "set", mt.ID, "state=landed")
	if c != 0 {
		t.Fatalf("the base holds the line: %s", out)
	}
	followParts(&Env{Out: &bytes.Buffer{}}, r)
	if x := mustLoad(t, r, "theirs"); x.State != Landed || len(r.parts()) != 0 {
		t.Fatalf("with the line in the base its ticket is %s, parts %+v", x.State, r.parts())
	}
}

// A machine that builds a part for one machine takes nothing of that project from another: what arrives replaces
// the project's tickets there.
func TestPartGuestTakesNothingFromAThirdMachine(t *testing.T) {
	d := namedRepo(t, "guestonly", `{"conduct": false}`)
	r := mustRepo(t, d)
	writeJSON(r.p("guest.json"), guestMark{For: "desk", Since: time.Now(), Part: true, Block: 10000})
	for _, part := range []bool{true, false} {
		if why := mayTake(r, "third", part); !strings.Contains(why, "builds a part of guestonly for desk") {
			t.Fatalf("a part %v from a third machine: %q", part, why)
		}
	}
	if why := mayTake(r, "desk", true); why != "" {
		t.Fatalf("from the machine it builds for, with nothing unfinished here: %q", why)
	}
}

// A machine that built the whole project once follows it since. A part goes there all the same, on a line of its
// own, and a round of following that began before the part arrived moves neither base.
func TestPartGoesToAMachineThatFollowsTheProject(t *testing.T) {
	m := pairedMachine(t, "follow-a")
	d := namedRepo(t, "followproj", `{"conduct": false, "init": "true"}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f", "--scope", "a.txt")
	newTicket(t, d, "ours", "--scope", "ours.txt")
	out, c := sw(t, d, "", "send", "follow-a")
	must(t, "SENT followproj to follow-a: 2 tickets", out, c)
	sendHereOK(t, d, "HERE followproj is back from follow-a: 2 tickets")
	there := m.checkout("followproj")
	rr := mustRepo(t, there)
	old, ok := rr.away()
	if !ok || old.On != machineName() {
		t.Fatalf("follow-a should follow the project here: %+v", old)
	}
	commitFile(t, d, "later.txt", "later\n")

	out, c = sw(t, d, "", "send", "follow-a", "epic:f")
	must(t, "SENT part of followproj to follow-a: 1 tickets", out, c)
	if _, away := rr.away(); away || rev(there, "main") != rev(d, "main") {
		t.Fatal("it follows no more, and its line starts at the base as it is now")
	}
	if g, ok := rr.partGuest(); !ok || g.For != machineName() {
		t.Fatalf("it builds the part for this machine: %+v", g)
	}

	// Its daemon's round with the mark from before, run by this process, which therefore has to know itself as a peer.
	id, err := machineIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var l listenInfo
	if err := readJSON(listenFile(), &l); err != nil {
		t.Fatal(err)
	}
	self := Peer{Name: machineName(), FP: fingerprint(id.cert.Certificate[0]), Addrs: []string{fmt.Sprintf("127.0.0.1:%d", l.Port)}}
	changePeers(func(ps map[string]Peer) { ps[self.Name] = self })
	defer func() {
		changePeers(func(ps map[string]Peer) { delete(ps, self.Name) })
		peerAt.Delete(self.Name)
	}()
	unmoved := func(when string) {
		t.Helper()
		line, base := rev(there, "main"), rev(d, "main")
		err := rr.awaySync(old)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		rr.synced(&Env{Out: &bytes.Buffer{}}, old, err)
		if err := rr.followBase(old, self, base); err != nil { // the part arrived while the base was being fetched
			t.Fatalf("%s: %v", when, err)
		}
		if rev(there, "main") != line || rev(d, "main") != base {
			t.Fatalf("%s: a base was moved: the line %s to %s, the base %s to %s", when, short(line), short(rev(there, "main")), short(base), short(rev(d, "main")))
		}
		if fileExists(rr.p("away-sync.json")) {
			t.Fatalf("%s: it recorded that it follows", when)
		}
	}
	buildIn(t, there, "a", onMachine(t, m), "a.txt", "a\n")
	unmoved("the line is ahead")
	buildIn(t, d, "ours", here(t), "ours.txt", "ours\n")
	unmoved("both went on")
	line, base := rev(there, "main"), rev(d, "main")

	// The part comes home and its merge brings the two together; the machine does not follow the project again.
	sendHereOK(t, d, "HOME part of followproj from follow-a: 1 landed there, 0 unfinished; merge-1 merges its line")
	if _, away := rr.away(); away || rr.guestOf() != "" || rev(d, "main") != base {
		t.Fatal("a machine whose part went home builds nothing and follows nothing, and the base waits for the merge")
	}
	unmoved("the part went home")
	sw(t, d, "", "start", "merge-1")
	out, c = sw(t, r.WorktreePath("merge-1"), "", "done", "clean")
	must(t, "LANDED merge-1", out, c)
	if a := mustLoad(t, r, "a"); a.State != Landed || !has(d, line, "main") || !has(d, base, "main") || rev(there, "main") != line {
		t.Fatalf("the merge holds the line and the base: a %+v", a.Live)
	}
}
