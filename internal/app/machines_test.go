package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// A second machine for a test: its own machine home and user home, and a real daemon in a process of its own,
// which listens on this machine only. The test's own process is the first machine.
type otherMachine struct {
	name     string
	home     string // its machine home
	userHome string // its user's home: a project sent to it lands below
	port     int
	env      []string
}

var ownPeerServer sync.Once

// pairedMachine starts a second machine called name and pairs this process with it, the way the owner does: it
// shows a code (swairm pair), and this one is given the code and its address.
func pairedMachine(t *testing.T, name string) *otherMachine {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the second machine is started as on unix")
	}
	ownPeerServer.Do(func() { // this machine answers the other one too, on a port of its own
		if _, err := startPeerServer(0); err != nil {
			t.Fatal(err)
		}
	})
	m := &otherMachine{name: name, home: t.TempDir(), userHome: t.TempDir()}
	m.userHome, _ = filepath.EvalSymlinks(m.userHome)
	write(t, filepath.Join(m.home, "config.json"), `{"machine_name": "`+name+`"}`)
	m.env = append(os.Environ(), "SWAIRM_HOME="+m.home, "HOME="+m.userHome, "SWAIRM_PORT=0", "SWAIRM_NO_NOTIFY=")
	logf, _ := os.Create(filepath.Join(m.home, "test-daemon.log"))
	d := exec.Command(os.Getenv("SWAIRM_SELF"), "daemon")
	d.Env, d.Stdout, d.Stderr = m.env, logf, logf
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Process.Kill()
		d.Wait()
		logf.Close()
		changePeers(func(ps map[string]Peer) { delete(ps, name) })
		peerAt.Delete(name)
	})
	code, wait := m.showsCode(t)
	var l listenInfo
	if !reached(func() bool {
		return readJSON(filepath.Join(m.home, "machines", "listen.json"), &l) == nil && l.Port > 0
	}) {
		t.Fatalf("the second machine never listened:\n%s", readFile(logf.Name()))
	}
	m.port = l.Port
	out, c := sw(t, t.TempDir(), "", "pair", code, fmt.Sprintf("127.0.0.1:%d", m.port))
	must(t, "PAIRED with "+name, out, c)
	if said := wait(); !strings.Contains(said, "PAIRED with "+machineName()) {
		t.Fatalf("the machine that showed the code should say it is paired:\n%s", said)
	}
	return m
}

// showsCode runs swairm pair on the other machine: the code it shows, and a wait for the rest it says.
func (m *otherMachine) showsCode(t *testing.T) (code string, wait func() string) {
	t.Helper()
	pc := exec.Command(os.Getenv("SWAIRM_SELF"), "pair")
	pc.Env = m.env
	pipe, _ := pc.StdoutPipe()
	pc.Stderr = pc.Stdout
	if err := pc.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(pipe)
	first := ""
	if sc.Scan() {
		first = sc.Text()
	}
	f := strings.Fields(first)
	if len(f) < 2 || f[0] != "PAIRING" {
		pc.Process.Kill()
		t.Fatalf("swairm pair should show a code, got %q", first)
	}
	return f[1], func() string {
		var rest []string
		for sc.Scan() {
			rest = append(rest, sc.Text())
		}
		pc.Wait()
		return strings.Join(rest, "\n")
	}
}

// namedRepo is a repository in a folder called name: a project moves between machines under its folder's name.
func namedRepo(t *testing.T, name, cfg string) string {
	t.Helper()
	top, _ := filepath.EvalSymlinks(t.TempDir())
	d := filepath.Join(top, name)
	os.MkdirAll(d, 0o755)
	// An author of the repository's own: a check runs without the test's git variables, and a machine whose git
	// can work out no author from its host's name failed every test whose check commits.
	for _, c := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "t"}, {"config", "user.email", "t@t"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		if _, err := git(d, c...); err != nil {
			t.Fatal(err)
		}
	}
	if cfg != "" {
		write(t, filepath.Join(d, "swairm.json"), cfg)
		git(d, "add", "swairm.json")
		git(d, "commit", "-q", "-m", "cfg")
	}
	t.Cleanup(func() { jobsEnded(t, d) })
	return d
}

func commitFile(t *testing.T, dir, name, text string) {
	t.Helper()
	write(t, filepath.Join(dir, name), text)
	if _, err := git(dir, "add", name); err != nil {
		t.Fatal(err)
	}
	if _, err := git(dir, "commit", "-q", "-m", "add "+name); err != nil {
		t.Fatal(err)
	}
}

// The whole of it: two machines are paired with a code, a project is sent to the second, which holds its tickets
// and the work its builder had not committed; from the first, its commands, its board and its questions reach it,
// and the base follows both ways; then it is brought back.
func TestProjectIsSentToAnotherMachineAndBroughtBack(t *testing.T) {
	m := pairedMachine(t, "mini-a")
	d := namedRepo(t, "moveproj", `{"conduct": false, "init": "echo set up > .machine-ready; echo READY tools are here"}`)
	out, c := sw(t, d, "", "ticket", "new", "--id", "a", "--title", "file a", "--scope", "a.txt", "--accept", "a exists :: test -f a.txt")
	must(t, "NEW a", out, c)
	out, c = sw(t, d, "", "ticket", "new", "--id", "b", "--title", "file b", "--brief", "Long brief of b")
	must(t, "NEW b", out, c)
	out, c = sw(t, d, "", "start", "a")
	must(t, "STARTED a", out, c)
	write(t, filepath.Join(d, ".worktrees", "a", "a.txt"), "not committed yet\n")
	git(d, "worktree", "add", "--quiet", "-b", "swarm/b", filepath.Join(d, ".worktrees", "b"), "main") // what an earlier builder of b left
	write(t, filepath.Join(d, ".worktrees", "b", "b.txt"), "left behind\n")

	// A job its builder started is the swarm's and stops with it; one the owner started in the checkout is theirs.
	out, c = sw(t, filepath.Join(d, ".worktrees", "a"), "", "run", "--bg", "--name", "built", "--", "sleep 60")
	must(t, "job:built", out, c)
	out, c = sw(t, d, "", "run", "--bg", "--name", "mine", "--", "sleep 60")
	must(t, "job:mine", out, c)
	out, c = sw(t, d, "", "machines")
	must(t, "OK mini-a", out, c)
	out, c = sw(t, d, "", "send", "mini")
	must(t, "SENT moveproj to mini-a: 2 tickets", out, c)
	must(t, "READY tools are here", out, c) // its init ran there, and what it said came back
	must(t, "INIT passed on mini-a", out, c)

	// Here it is away: nothing is built or started, whatever the conduct flag says.
	r, _ := openRepo(d)
	if j, _ := r.job("built"); j.running() {
		t.Fatal("a job a builder started should stop when the project moves")
	}
	if j, _ := r.job("mine"); !j.running() {
		t.Fatal("the owner's own job in the checkout should run on")
	}
	out, c = sw(t, d, "", "run", "--stop", "mine") // the checkout's own job: stopped here, not on the other machine
	must(t, "STOPPED", out, c)
	a, away := r.away()
	if !away || a.On != "mini-a" {
		t.Fatalf("the project should be away on mini-a: %+v %v", a, away)
	}
	os.Remove(r.p("conduct.off"))
	writeJSON(r.p("conduct.on"), conductFlag{Lanes: 2, Since: time.Now()})
	if conductIsOn(r) {
		t.Fatal("no agents start here for a project built on another machine")
	}
	os.Remove(r.p("conduct.on"))
	out, c = sw(t, d, "", "start", "b")
	must(t, "AWAY moveproj is built on mini-a", out, c)
	out, c = sw(t, d, "", "send", "mini-a")
	must(t, "AWAY moveproj is built on mini-a", out, c)

	// There it is whole: the builder's uncommitted work is on its ticket's branch, the ticket ready to be taken up.
	there := filepath.Join(m.userHome, "swairm-projects", "moveproj")
	var in initRec
	if !fileExists(filepath.Join(there, ".machine-ready")) || readJSON(filepath.Join(there, ".git", "swarm", "init.json"), &in) != nil || !in.OK || in.Due {
		t.Fatalf("its init should have run in the checkout there and passed: %+v", in)
	}
	if got, err := git(there, "show", "swarm/a:a.txt"); err != nil || got != "not committed yet" {
		t.Fatalf("the builder's uncommitted work should have moved on its branch: %q %v", got, err)
	}
	if got, err := git(there, "show", "swarm/b:b.txt"); err != nil || got != "left behind" {
		t.Fatalf("what an earlier builder left in a ready ticket's worktree should have moved too: %q %v", got, err)
	}
	var ta Ticket
	if err := readJSON(filepath.Join(there, ".git", "swarm", "tickets", "a.json"), &ta); err != nil || ta.State != Open || ta.HandedOver.IsZero() {
		t.Fatalf("the ticket being built should be ready there, as one handed over: %+v %v", ta, err)
	}

	// Commands run in this checkout act there.
	out, c = sw(t, d, "", "ticket", "new", "--id", "c", "--title", "made from afar")
	must(t, "NEW c", out, c)
	if !fileExists(filepath.Join(there, ".git", "swarm", "tickets", "c.json")) || fileExists(r.p("tickets", "c.json")) {
		t.Fatal("a ticket made here belongs to the machine that builds the project")
	}
	out, c = sw(t, d, "", "status")
	must(t, "AWAY built on mini-a", out, c)
	must(t, "moveproj · base main", out, c)

	// The board shows that machine's state of it, and its API reaches it.
	st, _ := r.cachedBoard([]string{"moveproj"})
	if st.Away != "mini-a" || len(st.Tickets) != 3 {
		t.Fatalf("the board should show the project as mini-a has it: away %q err %q, %d tickets", st.Away, st.AwayErr, len(st.Tickets))
	}
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/ticket?repo=moveproj&id=b")
	if err != nil {
		t.Fatal(err)
	}
	var det ticketDetail
	json.NewDecoder(resp.Body).Decode(&det)
	resp.Body.Close()
	if det.Brief != "Long brief of b" {
		t.Fatalf("the board's ticket sheet should come from mini-a: %+v", det)
	}
	resp, err = http.Get(srv.URL + "/api/ticket?repo=*&id=moveproj/b") // under All projects
	if err != nil {
		t.Fatal(err)
	}
	det = ticketDetail{}
	json.NewDecoder(resp.Body).Decode(&det)
	resp.Body.Close()
	if det.Brief != "Long brief of b" {
		t.Fatalf("under All projects too: %+v", det)
	}

	// What lands there moves the base here.
	commitFile(t, there, "landed.txt", "landed there\n")
	if err := r.awaySync(a); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(d, "landed.txt")) || rev(d, "main") != rev(there, "main") {
		t.Fatal("what landed there should be in this checkout")
	}
	// A commit made here goes there.
	commitFile(t, d, "here.txt", "made here\n")
	if err := r.awaySync(a); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(there, "here.txt")) || rev(d, "main") != rev(there, "main") {
		t.Fatal("a commit made here should be on the base there")
	}
	// Both moved: the commit made here goes on top of what landed there.
	commitFile(t, there, "there2.txt", "x\n")
	commitFile(t, d, "here2.txt", "y\n")
	for i := 0; i < 2 && rev(d, "main") != rev(there, "main"); i++ {
		if err := r.awaySync(a); err != nil {
			t.Fatal(err)
		}
	}
	if rev(d, "main") != rev(there, "main") || !fileExists(filepath.Join(d, "there2.txt")) || !fileExists(filepath.Join(there, "here2.txt")) {
		t.Fatalf("both checkouts should hold both commits: here %s there %s", rev(d, "main"), rev(there, "main"))
	}

	// A question its agent asks the owner is asked here, and the answer given here reaches it.
	hdir, _, seen := heraldStub(t)
	write(t, filepath.Join(hdir, "reply"), `{"activationType":"replied","userText":"blue"}`)
	out, c = sw(t, d, "a", "ask", "human", "Which colour?")
	must(t, "Q1", out, c)
	if err := r.awaySync(a); err != nil {
		t.Fatal(err)
	}
	seen("Swarm question from a", "Which colour?")
	var q Question
	if !reached(func() bool {
		return readJSON(filepath.Join(there, ".git", "swarm", "questions", "000001.json"), &q) == nil && q.Answer == "blue"
	}) {
		t.Fatalf("the answer given in the notification here should be on mini-a: %+v", q)
	}

	// Back: the tickets made there are here, the branch too, and that machine follows this one from now on.
	out, c = sw(t, d, "", "send", "here")
	must(t, "HERE moveproj is back from mini-a: 3 tickets", out, c)
	if _, away := r.away(); away {
		t.Fatal("the project should be built here again")
	}
	out, c = sw(t, d, "", "ticket", "list")
	must(t, "made from afar", out, c)
	if got, _ := git(d, "show", "swarm/a:a.txt"); got != "not committed yet" {
		t.Fatalf("the ticket's branch should be back: %q", got)
	}
	var back awayMark
	if readJSON(filepath.Join(there, ".git", "swarm", "away.json"), &back) != nil || back.On != machineName() {
		t.Fatalf("mini-a should know the project is built on %s now: %+v", machineName(), back)
	}
	out, c = sw(t, d, "", "send", "here")
	must(t, "HERE moveproj is built on this machine", out, c)
}

// A project says how a machine is set up for it: swairm send refuses one that does not. On the machine it arrives
// on, its init runs first; while it has not passed nothing is built there, and what it printed last (what only a
// person can do) comes back to whoever sent it.
func TestInitSetsTheMachineUpBeforeAnythingIsBuilt(t *testing.T) {
	d := namedRepo(t, "noinit", `{"conduct": false}`)
	out, c := sw(t, d, "", "send", "anywhere")
	if c == 0 || !strings.Contains(out, "REFUSED noinit has no init in swairm.json") {
		t.Fatalf("a project that does not say how to set a machine up is not sent: %s", out)
	}
	out, c = sw(t, d, "", "init")
	if c == 0 || !strings.Contains(out, "NO INIT") {
		t.Fatalf("swairm init without one says how to set it: %s", out)
	}

	m := pairedMachine(t, "mini-c")
	d = namedRepo(t, "needsyou", `{"init": "echo installing what it can; echo NEEDS YOU: log in to the build service; exit 1"}`)
	out, c = sw(t, d, "", "ticket", "new", "--id", "a", "--title", "file a")
	must(t, "NEW a", out, c)
	out, c = sw(t, d, "", "send", "mini-c")
	if c == 0 || !strings.Contains(out, "SENT needsyou to mini-c") || !strings.Contains(out, "NEEDS YOU: log in to the build service") || !strings.Contains(out, "INIT FAILED on mini-c") {
		t.Fatalf("a failed init says what the script asked for, to whoever sent the project: %s", out)
	}
	there := filepath.Join(m.userHome, "swairm-projects", "needsyou")
	rr, err := openRepo(there)
	if err != nil {
		t.Fatal(err)
	}
	if !rr.initWaits() || !strings.Contains(rr.initShown(), "NEEDS YOU: log in to the build service") {
		t.Fatalf("until its init passes nothing is built there: %+v", rr.initState())
	}
	if f, on := rr.conductFlag(); !on || f.Lanes == 0 {
		t.Fatal("its agents are on there, as they were here: only the init holds them")
	}
	time.Sleep(2500 * time.Millisecond) // the supervisor there has made its passes by now
	if n := len(rr.allAgents()); n != 0 {
		t.Fatalf("no agent starts before the init has passed, %d did", n)
	}
	out, c = sw(t, d, "", "status")
	must(t, "INIT FAILED on mini-c", out, c)
	var told []outNote
	for _, f := range listJSON(filepath.Join(there, ".git", "swarm", "outbox")) {
		var n outNote
		if readJSON(f, &n) == nil && n.Kind == "alert" {
			told = append(told, n)
		}
	}
	if len(told) != 1 || !strings.Contains(told[0].Title, "needsyou needs you on mini-c") || !strings.Contains(told[0].Message, "NEEDS YOU: log in to the build service") {
		t.Fatalf("the owner is told once, where they sit, what only they can do: %+v", told)
	}
	// Done what it asked: the init passes when it is run again, and the project is built.
	out, c = sw(t, d, "", "conduct", "off") // this test starts no agents
	must(t, "OFF", out, c)
	out, c = sw(t, d, "", "config", "init=echo READY")
	if c != 0 {
		t.Fatalf("config: %s", out)
	}
	out, c = sw(t, d, "", "init")
	must(t, "INIT passed on mini-c", out, c)
	if rr.initWaits() || rr.initShown() != "" {
		t.Fatalf("passed, nothing waits on it: %+v", rr.initState())
	}
}

// When an init ends, the daemon's pass and the command that waited for it can both come by: it is recorded, and
// written to the activity log, once.
func TestAnInitThatEndedIsRecordedOnce(t *testing.T) {
	d := namedRepo(t, "onceinit", `{"conduct": false, "init": "true"}`)
	out, c := sw(t, d, "", "run", "--bg", "--name", "init", "--", "true")
	if c != 0 {
		t.Fatalf("run: %s", out)
	}
	out, c = sw(t, d, "", "wait", "job:init")
	if c != 0 {
		t.Fatalf("wait: %s", out)
	}
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(r.p("init.json"), initRec{Due: true}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rr, err := openRepoQuiet(d)
			if err != nil {
				t.Error(err)
				return
			}
			<-start
			if rec := rr.settleInit(); !rec.OK || rec.Due {
				t.Errorf("every caller sees that it passed: %+v", rec)
			}
		}()
	}
	close(start)
	wg.Wait()
	log, _ := os.ReadFile(r.p("events.log"))
	if n := strings.Count(string(log), "INIT passed"); n != 1 {
		t.Fatalf("an init that passed is written to the activity log once, not %d times", n)
	}
}

// A wrong code pairs nothing, and five of them close the code.
func TestPairingNeedsTheCode(t *testing.T) {
	m := pairedMachine(t, "mini-b")
	code, wait := m.showsCode(t)
	wrong := "AAAA-AAAA"
	if wrong == code {
		wrong = "BBBB-BBBB"
	}
	addr := fmt.Sprintf("127.0.0.1:%d", m.port)
	before := len(peers())
	for i := 0; i < pairTries; i++ {
		out, c := sw(t, t.TempDir(), "", "pair", wrong, addr)
		if c == 0 || !strings.Contains(out, "NOT PAIRED") {
			t.Fatalf("a wrong code must not pair: %s", out)
		}
	}
	if len(peers()) != before {
		t.Fatal("a wrong code added a machine")
	}
	if said := wait(); !strings.Contains(said, "CLOSED") {
		t.Fatalf("five wrong codes should close the code: %s", said)
	}
	out, c := sw(t, t.TempDir(), "", "pair", code, addr)
	if c == 0 || !strings.Contains(out, "NOT PAIRED") {
		t.Fatalf("a closed code must not pair, even when it is the right one: %s", out)
	}
	// A machine that is not paired gets nothing but the pairing door.
	fp, err := certOf(addr)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findMachines(0, time.Second, addr) {
		if f.FP != fp || f.Name != "mini-b" || f.Pairing {
			t.Fatalf("the machine should answer a broadcast with who it is: %+v", f)
		}
	}
	os.Rename(filepath.Join(machinesDir(), "key.pem"), filepath.Join(machinesDir(), "key.pem.kept"))
	os.Rename(filepath.Join(machinesDir(), "cert.pem"), filepath.Join(machinesDir(), "cert.pem.kept"))
	idMu.Lock()
	delete(idByDir, machinesDir())
	idMu.Unlock()
	peerTransports.Clear()
	defer func() {
		os.Rename(filepath.Join(machinesDir(), "key.pem.kept"), filepath.Join(machinesDir(), "key.pem"))
		os.Rename(filepath.Join(machinesDir(), "cert.pem.kept"), filepath.Join(machinesDir(), "cert.pem"))
		idMu.Lock()
		delete(idByDir, machinesDir())
		idMu.Unlock()
		peerTransports.Clear()
	}()
	resp, err := peerHTTP(fp).Get("https://" + addr + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a machine with another certificate must get 404, got %d", resp.StatusCode)
	}
}

// A move that is not finished is given up, and the project is built where it was: it cannot be released later.
func TestMoveGivenUpIsBuiltHereAgain(t *testing.T) {
	d := namedRepo(t, "giveup", `{"conduct": false}`)
	out, c := sw(t, d, "", "ticket", "new", "--id", "a", "--title", "file a")
	must(t, "NEW a", out, c)
	r, _ := openRepo(d)
	r.conductOn(2)
	defer r.conductOff()
	meta, file, err := r.pack("elsewhere", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file)
	if conductIsOn(r) || !r.paused() {
		t.Fatal("nothing starts here while the project is on its way")
	}
	if _, _, err := r.pack("elsewhere", true, nil); err == nil {
		t.Fatal("a project on its way cannot be packed again")
	}
	if out, c := sw(t, d, "", "ticket", "new", "--id", "late", "--title", "too late"); c == 0 || !strings.Contains(out, "MOVING giveup") {
		t.Fatalf("what a command changed now would be left behind: %s", out)
	}
	r.resume(meta.Move)
	if !conductIsOn(r) || r.paused() {
		t.Fatal("a move given up leaves the project built here, its agents on as before")
	}
	if err := r.release(meta.Move); err == nil {
		t.Fatal("a move given up cannot be released")
	}
	if _, away := r.away(); away {
		t.Fatal("the project must not be away")
	}
	// Released, it is away, and its agents are off in the files too: a swairm that knows nothing of machines would
	// not build it either. Taken back as it was sent, its agents are on again with the lanes it had.
	meta, file2, err := r.pack("elsewhere", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file2)
	if err := r.release(meta.Move); err != nil {
		t.Fatal(err)
	}
	a, away := r.away()
	if !away || !a.Conduct || a.Lanes != 2 || fileExists(r.p("conduct.on")) || !fileExists(r.p("conduct.off")) {
		t.Fatalf("released, the project is away with its agents off here, the lanes it had kept: %+v", a)
	}
	out, c = sw(t, d, "", "send", "here", "--lost")
	must(t, "TAKEN BACK giveup", out, c)
	if f, on := r.conductFlag(); !on || f.Lanes != 2 || r.paused() {
		t.Fatalf("taken back, it is built here with the lanes it had: %+v %v", f, on)
	}
	// One that took too long counts as given up by itself.
	writeJSON(r.p("moving.json"), movingMark{Move: "old", To: "elsewhere", At: time.Now().Add(-moveFor - time.Minute)})
	if r.paused() || r.release("old") == nil {
		t.Fatal("a move older than moveFor is given up")
	}
	os.Remove(r.p("moving.json"))
}

// A project built here for another machine keeps what its agents need of the owner for that machine, which
// fetches it: nothing is shown on this one.
func TestGuestProjectKeepsNotificationsForItsSender(t *testing.T) {
	_, calls, _ := heraldStub(t)
	d := namedRepo(t, "guestproj", `{"conduct": false}`)
	out, c := sw(t, d, "", "ticket", "new", "--id", "a", "--title", "file a")
	must(t, "NEW a", out, c)
	r, _ := openRepo(d)
	writeJSON(r.p("guest.json"), guestMark{For: "desk", Since: time.Now()})
	out, c = sw(t, d, "a", "ask", "human", "Ship it?")
	must(t, "Q1", out, c)
	out, c = sw(t, d, "a", "msg", "human", "half way")
	must(t, "SENT", out, c)
	if b, _ := os.ReadFile(calls); len(b) > 0 {
		t.Fatalf("a guest project shows nothing on this machine:\n%s", b)
	}
	notes := r.outboxAfter(0)
	if len(notes) != 2 || notes[0].Q == nil || notes[0].Q.Text != "Ship it?" || notes[1].Kind != "message" {
		t.Fatalf("the question and the message should wait for the other machine: %+v", notes)
	}
	out, c = sw(t, d, "human", "answer", "1", "yes")
	must(t, "ANSWERED", out, c)
	notes = r.outboxAfter(notes[1].N) // what was fetched is dropped
	if len(notes) != 1 || notes[0].Withdraw != 1 {
		t.Fatalf("an answer takes the question's notification away there: %+v", notes)
	}
	if len(listJSON(r.p("outbox"))) != 1 {
		t.Fatal("notifications that arrived are dropped")
	}
}

// While the machine that builds a project does not answer, the board goes on showing the state it last gave,
// with why and since when: an empty board would read as the tickets being gone.
func TestBoardKeepsTheLastStateOfAMachineThatDoesNotAnswer(t *testing.T) {
	d := namedRepo(t, "awaydown", `{"conduct": false}`)
	r, _ := openRepo(d)
	a := awayMark{On: "not-there", Since: time.Now(), Move: "m1"}
	writeJSON(r.p("away.json"), a)
	st := r.awayBoard(a, []string{"awaydown"})
	if st.AwayErr == "" || !st.AwayAsOf.IsZero() || len(st.Tickets) != 0 || st.Away != "not-there" {
		t.Fatalf("with nothing seen yet the board says only that the machine does not answer: %+v", st)
	}
	seen := time.Now().Add(-3 * time.Minute)
	awayLast.Store(r.Main, awaySeen{move: "m1", at: seen, st: boardState{Repo: "awaydown", Tickets: make([]boardTicket, 2), Now: seen}})
	st = r.awayBoard(a, []string{"awaydown"})
	if st.AwayErr == "" || len(st.Tickets) != 2 || !st.AwayAsOf.Equal(seen) || time.Since(st.Now) > time.Minute {
		t.Fatalf("the last state it gave stays, with when it was given: err %q, %d tickets, as of %v", st.AwayErr, len(st.Tickets), st.AwayAsOf)
	}
	a.Move = "m2" // sent there again since: the earlier stay's state is not this one's
	if st = r.awayBoard(a, []string{"awaydown"}); len(st.Tickets) != 0 || !st.AwayAsOf.IsZero() {
		t.Fatalf("another stay's state must not be shown: %+v", st)
	}
	os.Remove(r.p("away.json"))
}

// Every builder commits. A machine whose git knows no author takes the one the project's sender commits as, for
// that project alone; with none to take, the owner is told.
func TestProjectBringsItsAuthorToAMachineThatHasNone(t *testing.T) {
	d := namedRepo(t, "authorless", "")
	r, _ := openRepo(d)
	for _, c := range [][]string{{"config", "--unset", "user.name"}, {"config", "--unset", "user.email"}, {"config", "user.useConfigOnly", "true"}} {
		git(d, c...) // git may not guess an author from the host's name: this machine has none
	}
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	if w := r.takeAuthor("", ""); !strings.Contains(w, "git knows no author") {
		t.Fatalf("with no author on either machine the owner is told: %q", w)
	}
	if w := r.takeAuthor("The Owner", "owner@example.test"); w != "" {
		t.Fatalf("the sender's author should be taken: %q", w)
	}
	if got := mustGit(d, "config", "--local", "user.email"); got != "owner@example.test" {
		t.Fatalf("the author is set for this repository: %q", got)
	}
	if _, err := git(d, "commit", "-q", "--allow-empty", "-m", "a builder's commit"); err != nil {
		t.Fatalf("git can commit now: %v", err)
	}
	git(d, "config", "user.email", "its-own@example.test")
	if w := r.takeAuthor("Someone Else", "else@example.test"); w != "" || mustGit(d, "config", "user.email") != "its-own@example.test" {
		t.Fatalf("a machine that has an author keeps it: %q", w)
	}
}

func TestMachineNamesAndCodes(t *testing.T) {
	for in, want := range map[string]string{"Davids Mac-mini": "davids-mac-mini", " Studio_2 ": "studio-2", "--x--": "x", "": ""} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
	code := newPairCode()
	if len(code) != 8 || normCode(strings.ToLower(showCode(code))) != code {
		t.Errorf("a code survives being shown and typed: %q %q", code, showCode(code))
	}
	for _, c := range code {
		if !strings.ContainsRune(pairAlphabet, c) {
			t.Errorf("code %q has a symbol outside its alphabet", code)
		}
	}
	key := pairKey(code)
	if pairProof(key, "join", "a", "b") == pairProof(key, "join", "b", "a") || pairProof(key, "join", "a", "b") == pairProof(key, "wait", "a", "b") {
		t.Error("a proof is for one step and one pair of certificates, in order")
	}
	for rel, want := range map[string]bool{"tickets/a.json": true, "focus.json": true, "locks/x/y": true, "jobs/x.json": false,
		"../x": false, "conduct.on": false, "away.json": false, "tickets/../../x": false} {
		if got := movesWith(rel); got != want {
			t.Errorf("movesWith(%q) = %v, want %v", rel, got, want)
		}
	}
}
