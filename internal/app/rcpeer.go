package app

// Remote Control with more than one machine (decision 0090): each machine runs its own session, and lists the
// others'. The machine that builds a project for another one also tells its own session what the other has not
// fetched in time: that one may be asleep, just when its owner is away from it.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var rcPeerWait = 3 * time.Second // how long the paired machines have to answer, all together

// rcMachine is a paired machine's Remote Control, by the name it has here.
type rcMachine struct {
	Machine string `json:"machine"`
	Phase   string `json:"phase"`
	Link    string `json:"link,omitempty"`
	Why     string `json:"why,omitempty"`
	Fix     string `json:"fix,omitempty"`
}

// rcAskPeer asks p for its Remote Control. Nothing comes of a machine that does not answer, or whose swairm is too
// old to know of it (404).
func rcAskPeer(ctx context.Context, p Peer) (rcMachine, bool) {
	resp, err := p.do(ctx, http.MethodGet, "/board/api/rc", nil, "")
	if err != nil {
		return rcMachine{}, false
	}
	defer resp.Body.Close()
	var got boardRCFull
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&got) != nil || got.Phase == "" {
		return rcMachine{}, false
	}
	m := rcMachine{Machine: p.Name, Phase: got.Phase, Why: rcClean(got.Why, rcTextMax), Fix: rcClean(got.Fix, rcTextMax)}
	if strings.HasPrefix(got.Link, "https://") { // the board makes it a link
		m.Link = rcClean(got.Link, rcTextMax)
	}
	return m, true
}

// rcMachines asks every paired machine at once and gives the ones that answered within rcPeerWait, by name.
func rcMachines() []rcMachine {
	ps := peers()
	if len(ps) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), rcPeerWait)
	defer cancel()
	type reply struct {
		m  rcMachine
		ok bool
	}
	got := make(chan reply, len(ps)) // with room for the late ones: looking for a machine does not end with ctx
	for _, p := range ps {
		go func() {
			m, ok := rcAskPeer(ctx, p)
			got <- reply{m, ok}
		}()
	}
	var out []rcMachine
wait:
	for range ps {
		select {
		case r := <-got:
			if r.ok {
				out = append(out, r.m)
			}
		case <-ctx.Done():
			break wait
		}
	}
	slices.SortFunc(out, func(a, b rcMachine) int { return strings.Compare(a.Machine, b.Machine) })
	return out
}

// line is the machine's line in swairm rc.
func (m rcMachine) line() string {
	s := "ALSO " + m.Machine + " "
	switch m.Phase {
	case rcOn:
		return strings.TrimSpace(s + "ON " + m.Link)
	case rcOff:
		return s + "OFF"
	case rcNeedsYou:
		return s + "NEEDS YOU " + m.Why + ". Then, on " + m.Machine + ": " + m.Fix
	case rcWaiting:
		return s + "WAITING " + m.Why
	}
	return s + "STARTING"
}

type rcPeersSeen struct {
	at time.Time
	ms []rcMachine
}

var rcPeersLast atomic.Pointer[rcPeersSeen] // what the paired machines said at the daemon's last look

// rcLookAtPeers is the daemon's look at them, for the board.
func rcLookAtPeers() { rcPeersLast.Store(&rcPeersSeen{ms: rcMachines(), at: time.Now()}) }

// rcPeersBoard is that look, for the board, which never waits for a machine that is off.
func rcPeersBoard() []rcMachine {
	if v := rcPeersLast.Load(); v != nil && time.Since(v.at) < 3*awayEvery {
		return v.ms
	}
	return nil
}

// ---- the outbox of a project built here for another machine ----

// rcOutRec is outbox/rc: how far the project's outbox was handed over, and how far this machine's session was told
// of it. It goes with the outbox when the project moves.
type rcOutRec struct {
	Fetched int   `json:"fetched"`
	Told    int   `json:"told"`
	Back    []int `json:"back,omitempty"` // told and then taken back (rcFetched): the phone never heard of these
}

var rcOutMu sync.Mutex // only the daemon hands over and tells, so its own lock will do

func (r *Repo) rcOutFile() string { return r.p("outbox", "rc") }

func (r *Repo) rcOutRec() (rec rcOutRec) {
	_ = readJSON(r.rcOutFile(), &rec)
	return rec
}

// rcTells is whether a session is told of n at all: a question, message or alert, as tellNow has it.
func (n outNote) rcTells() bool {
	return n.Withdraw == 0 && n.Note == nil && (n.Kind == "question" || n.Kind == "message" || n.Kind == "alert")
}

// rcEvent is n as an event for the session here, as old as n is: due at once when n is told late.
func (n outNote) rcEvent(project string) rcEvent {
	ev := rcEvent{Project: project, Kind: n.Kind, Who: n.ID, Text: n.Message, At: n.At}
	if n.Q != nil {
		ev.N = n.Q.N
	}
	return ev
}

// rcOutbox tells the session here, once, of what the machine r is built for has not fetched in rc_after minutes. It
// stays in the outbox: that machine shows it when it wakes.
func (r *Repo) rcOutbox() {
	m := machineConfig()
	if !*m.RC || m.RCAfter < 0 {
		return
	}
	rcOutMu.Lock()
	defer rcOutMu.Unlock()
	rec := r.rcOutRec()
	was := rec.Told
	for _, f := range listJSON(r.p("outbox")) {
		var n outNote
		if readJSON(f, &n) != nil || n.N <= max(rec.Fetched, rec.Told) {
			continue
		}
		if time.Since(n.At) < time.Duration(m.RCAfter)*time.Minute {
			break // the later ones are younger
		}
		rec.Told = n.N
		if !n.rcTells() {
			continue
		}
		ev := n.rcEvent(r.Name())
		if _, state := rcLine(ev); state != rcDrop { // answered meanwhile
			rcTell(ev)
		}
	}
	if rec.Told != was {
		_ = writeJSON(r.rcOutFile(), rec)
	}
}

// rcFetched marks what is handed over now, notes, as fetched. What the session here was told of already carries
// Phoned, so that the other machine's does not tell the phone again; what still waits here for a session is taken
// back, as that machine tells it now. after is the last one it is known to have: what follows may be handed over
// twice, when a reply was lost.
func (r *Repo) rcFetched(after int, notes []outNote) {
	if len(notes) == 0 {
		return
	}
	rcOutMu.Lock()
	defer rcOutMu.Unlock()
	rec := r.rcOutRec()
	rec.Back = slices.DeleteFunc(rec.Back, func(n int) bool { return n <= after })
	for i, n := range notes {
		if n.N > rec.Told || !n.rcTells() || slices.Contains(rec.Back, n.N) {
			continue
		}
		if rcTakeBack(n.rcEvent(r.Name())) {
			rec.Back = append(rec.Back, n.N)
		} else {
			notes[i].Phoned = true
		}
	}
	rec.Fetched = max(rec.Fetched, notes[len(notes)-1].N)
	_ = writeJSON(r.rcOutFile(), rec)
}

// rcTakeBack removes ev from the queue; it is whether it was still there.
func rcTakeBack(ev rcEvent) (was bool) {
	_ = withLock(rcEventLock(), func() error {
		for _, f := range listJSON(rcEventDir()) {
			var q rcEvent
			if readJSON(f, &q) != nil || q.Project != ev.Project || q.N != ev.N {
				continue
			}
			if ev.N == 0 && (q.Kind != ev.Kind || q.Who != ev.Who || q.Text != ev.Text || !q.At.Equal(ev.At)) {
				continue
			}
			was = os.Remove(f) == nil || was
		}
		return nil
	})
	return was
}

// rcOutboxes is the daemon's pass over the projects built here for another machine.
func rcOutboxes() {
	if !*machineConfig().RC {
		return
	}
	for dir := range registeredRepos() {
		if !fileExists(filepath.Join(dir, ".git", "swarm", "guest.json")) {
			continue
		}
		if r, err := openRepoQuiet(dir); err == nil && r.guestOf() != "" {
			r.rcOutbox()
		}
	}
}
