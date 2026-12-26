package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// rcOther pairs this machine with a stand-in for another one, which answers what its board says of Remote Control.
func rcOther(t *testing.T, name string, rc http.HandlerFunc) {
	t.Helper()
	dir := t.TempDir()
	cert, err := newMachineCert(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hello", func(http.ResponseWriter, *http.Request) {})
	if rc != nil {
		mux.HandleFunc("GET /board/api/rc", rc)
	}
	s := httptest.NewUnstartedServer(mux)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert}
	s.StartTLS()
	rcPaired(t, name, fingerprint(cert.Certificate[0]), s.Listener.Addr().String())
	t.Cleanup(s.Close)
}

func rcPaired(t *testing.T, name, fp, addr string) {
	t.Helper()
	if _, err := addPeer(name, fp, []string{addr}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		changePeers(func(ps map[string]Peer) { delete(ps, name) })
		peerAt.Delete(name)
	})
}

func TestRCMachines(t *testing.T) {
	t.Setenv("SWAIRM_PORT", "0") // the network is not asked for the machine that is off
	real := pairedMachine(t, "rc-real")
	says := func(rc boardRCFull) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(rc) }
	}
	rcOther(t, "rc-on", says(boardRCFull{boardRC: boardRC{Phase: rcOn, Link: rcTestLink}}))
	rcOther(t, "rc-needs", says(boardRCFull{boardRC: boardRC{Phase: rcNeedsYou, Link: "javascript:1"}, Why: "it is\ntoo old", Fix: "claude update"}))
	rcOther(t, "rc-old", nil) // 404
	release := make(chan struct{})
	rcOther(t, "rc-slow", func(w http.ResponseWriter, req *http.Request) { <-release })
	t.Cleanup(func() { close(release) }) // before its server closes
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcPaired(t, "rc-gone", "00", gone.Addr().String())
	gone.Close()

	start := time.Now()
	out, code := sw(t, t.TempDir(), "", "rc")
	took := time.Since(start)
	want := []string{
		"ALSO rc-needs NEEDS YOU it is too old. Then, on rc-needs: claude update",
		"ALSO rc-on ON " + rcTestLink,
		"ALSO rc-real OFF",
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || !strings.HasPrefix(out, "OFF ") || !slices.Equal(lines[1:], want) {
		t.Fatalf("swairm rc, exit %d:\n%s", code, out)
	}
	if took > rcPeerWait+2*time.Second {
		t.Logf("swairm rc took %s for machines that may take %s", took, rcPeerWait)
	}

	// The board shows the daemon's last look and asks no machine itself.
	get := func(by string) (got boardRCFull) {
		t.Helper()
		w, req := httptest.NewRecorder(), httptest.NewRequest("GET", "/api/rc", nil)
		if by != "" {
			req = req.WithContext(context.WithValue(req.Context(), peerKey{}, Peer{Name: by}))
		}
		boardHandler().ServeHTTP(w, req)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	rcPeersLast.Store(nil)
	t.Cleanup(func() { rcPeersLast.Store(nil) })
	if got := get(""); got.Phase != rcOff || got.Also != nil {
		t.Fatalf("before the daemon looked: %+v", got)
	}
	changePeers(func(ps map[string]Peer) { delete(ps, "rc-slow") }) // seen above: no second wait for it
	rcLookAtPeers()
	got := get("").Also
	if len(got) != 3 || got[0].Fix != "claude update" || got[0].Link != "" || got[1].Link != rcTestLink || got[2].Phase != rcOff {
		t.Fatalf("on the board: %+v", got)
	}
	if got := get("rc-on"); got.Also != nil {
		t.Fatalf("a paired machine is told of the others: %+v", got)
	}

	// Nothing here turns the other machine's on.
	p := peers()[real.name]
	resp, err := p.do(context.Background(), http.MethodPost, "/board/api/rc", strings.NewReader(`{"on":true}`), "application/json")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /api/rc from a paired machine: %s", resp.Status)
	}
	t.Setenv("SWAIRM_FORWARDED", "1")
	if out, code := sw(t, t.TempDir(), "", "config", "rc=true"); code != 2 || !strings.HasPrefix(out, "REFUSED ") || *machineConfig().RC {
		t.Fatalf("config rc=true from a paired machine: exit %d %s", code, out)
	}
}

func TestRCOutbox(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	_, calls, seen := heraldStub(t)
	d := namedRepo(t, "rcguest", `{"conduct": false}`)
	out, c := sw(t, d, "", "ticket", "new", "--id", "a", "--title", "file a")
	must(t, "NEW a", out, c)
	r, _ := openRepo(d)
	writeJSON(r.p("guest.json"), guestMark{For: "desk", Since: time.Now()})

	ask := func(text string) { t.Helper(); out, c := sw(t, d, "a", "ask", "human", text); must(t, "Q", out, c) }
	msg := func(text string) { t.Helper(); out, c := sw(t, d, "a", "msg", "human", text); must(t, "SENT", out, c) }
	kept := func() int { return len(listJSON(r.p("outbox"))) }
	// late makes everything in the outbox older than rc_after, and the daemon passes.
	late := func() {
		t.Helper()
		for _, f := range listJSON(r.p("outbox")) {
			var n outNote
			if err := readJSON(f, &n); err != nil {
				t.Fatal(err)
			}
			n.At = n.At.Add(-3 * time.Minute)
			writeJSON(f, n)
		}
		rcOutboxes()
	}
	queue := func(why string, want ...string) {
		t.Helper()
		var got []string
		for _, ev := range rcQueue() {
			got = append(got, ev.Text)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: the session is told %q, want %q", why, got, want)
		}
	}
	pull := func(after int) (notes []outNote) {
		t.Helper()
		b, _ := json.Marshal(pullAsk{Project: r.Name(), After: after})
		req := httptest.NewRequest("POST", "/pull", strings.NewReader(string(b)))
		w := httptest.NewRecorder()
		servePull(w, req.WithContext(context.WithValue(req.Context(), peerKey{}, Peer{Name: "desk"})))
		var got pullReply
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		return got.Notes
	}
	said := func() { // the session's watcher said what is queued
		for _, f := range listJSON(rcEventDir()) {
			os.Remove(f)
		}
	}

	ask("Ship it?") // Q1, note 1
	late()
	queue("rc is off")
	rcSet(t, "rc=true")
	for _, f := range listJSON(r.p("outbox")) { // as new
		var n outNote
		readJSON(f, &n)
		n.At = time.Now()
		writeJSON(f, n)
	}
	rcOutboxes()
	queue("before rc_after")
	late()
	queue("nobody fetched it", "Ship it?")
	if ev := rcQueue()[0]; ev.N != 1 || ev.Kind != "question" || ev.Who != "a" || time.Since(ev.At) < 2*time.Minute {
		t.Fatalf("the event should be the question, due at once: %+v", ev)
	}
	if line, state := rcLine(rcQueue()[0]); state != rcSay || line != "rcguest Q1 from a: Ship it?" {
		t.Fatalf("the watcher says %q (%d)", line, state)
	}
	if kept() != 1 {
		t.Fatal("it stays in the outbox")
	}
	said()
	rcOutboxes()
	queue("told once")
	if b, _ := os.ReadFile(calls); len(b) > 0 {
		t.Fatalf("no notification is shown on this machine:\n%s", b)
	}

	// The project is this machine's own to its session.
	if ps := projects([]string{"rcguest"}); len(ps) != 1 || ps[0].Machine != "" || ps[0].Questions != 1 {
		t.Fatalf("projects: %+v", ps)
	}

	// Answered before it was due (the outbox holds the question, then its withdrawal): no event. Answered after: its event goes, and the other machine takes it back.
	ask("Answered?") // Q2, notes 2 and 3
	out, c = sw(t, d, "human", "answer", "2", "yes")
	must(t, "ANSWERED", out, c)
	late()
	queue("answered before")
	ask("Soon?") // Q3, notes 4 and 5
	late()
	queue("asked", "Soon?")
	out, c = sw(t, d, "human", "answer", "3", "yes")
	must(t, "ANSWERED", out, c)
	queue("answered after")

	// The other machine wakes, and fetches all of it: the phone heard of Q1, not of what waits for a session still.
	msg("half way") // note 6
	late()
	queue("a message", "half way")
	msg("fresh") // note 7
	notes := pull(0)
	if len(notes) != 7 || notes[4].Withdraw != 3 {
		t.Fatalf("fetched: %+v", notes)
	}
	queue("that machine tells it now")
	for _, notes := range [][]outNote{notes, pull(0)} { // the same when a reply was lost
		if !notes[0].Phoned || notes[5].Phoned || notes[6].Phoned {
			t.Fatalf("told already: Q1 only: %+v", notes)
		}
	}
	late()
	queue("fetched")
	if pull(7); kept() != 0 {
		t.Fatal("what arrived is dropped")
	}
	msg("later") // note 8: told as ever
	late()
	queue("after that", "later")
	said()

	// On the owner's machine what the phone heard of is shown, and not told to its session again.
	own := rcProj(t)
	a := awayMark{On: "other"}
	own.tellFrom(a, outNote{Kind: "message", ID: "a", Title: "t", Message: "heard", Phoned: true})
	own.tellFrom(a, outNote{Kind: "message", ID: "a", Title: "t", Message: "not heard"})
	seen("--message heard")
	queue("on the owner's machine", "not heard")
}
