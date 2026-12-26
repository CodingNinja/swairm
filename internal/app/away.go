package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A project that is built on another machine (decision 0090). Its checkout here is away: the swarm's commands run
// in it are run on the machine that builds it, the board shows that machine's state of it, its base follows what
// lands there, and what its agents need of the owner is told here. The daemon does the following (followAway);
// nothing is built here meanwhile, whatever its conduct flag says.
//
// On the machine that builds it for another one, the project is a guest: everything runs as for any project, but
// its notifications are kept for the machine that sent it to fetch (the outbox), since the owner sits there.

const (
	awayEvery  = 15 * time.Second // how often the daemon follows each away project, and looks at moves cut off
	awayRef    = "refs/swairm/away/"
	outboxKeep = time.Hour // a routine notification nobody fetched in this long is dropped
	outboxMost = 200       // notifications handed over at once
	runFor     = 70 * time.Minute
)

// awayMark: the project is built on another machine.
type awayMark struct {
	On      string    `json:"on"`
	Since   time.Time `json:"since"`
	Move    string    `json:"move,omitempty"`    // the move that took it there
	Conduct bool      `json:"conduct,omitempty"` // its agents were on here when it left, with Lanes builder lanes
	Lanes   int       `json:"lanes,omitempty"`
}

func (r *Repo) away() (awayMark, bool) {
	var a awayMark
	if readJSON(r.p("away.json"), &a) != nil || a.On == "" {
		return a, false
	}
	return a, true
}

// guestMark: the project is built here for another machine, which sent it and tells the owner about it.
type guestMark struct {
	For   string    `json:"for"`
	Since time.Time `json:"since"`
	Part  bool      `json:"part,omitempty"`  // only a part of it, on a line of its own (decision 0097)
	Block int       `json:"block,omitempty"` // the block its new tickets, questions and messages are numbered from
}

// guestOf is the machine this project is built for, "" when it is this machine's own.
func (r *Repo) guestOf() string {
	var g guestMark
	if readJSON(r.p("guest.json"), &g) != nil {
		return ""
	}
	return g.For
}

// paused: nothing is started for the project here, because it is built on another machine or on its way to one.
func (r *Repo) paused() bool {
	if _, ok := r.away(); ok {
		return true
	}
	_, ok := r.moving()
	return ok
}

// awayDir is whether the project whose main checkout is dir is built on another machine: for the daemon's loops,
// which open no repository to find out.
func awayDir(dir string) bool {
	var a awayMark
	return readJSON(filepath.Join(dir, ".git", "swarm", "away.json"), &a) == nil && a.On != ""
}

// projectsWith are the projects here that the machine name builds (on), and the ones built here for it (forIt).
func projectsWith(name string) (on, forIt []string) {
	for dir, n := range registeredRepos() {
		var a awayMark
		var g guestMark
		st := filepath.Join(dir, ".git", "swarm")
		if readJSON(filepath.Join(st, "away.json"), &a) == nil && a.On == name {
			on = append(on, n)
		}
		if readJSON(filepath.Join(st, "guest.json"), &g) == nil && g.For == name {
			forIt = append(forIt, n)
		}
	}
	sort.Strings(on)
	sort.Strings(forIt)
	return on, forIt
}

// boardMachine is a paired machine as the board's header shows it.
type boardMachine struct {
	Name   string   `json:"name"`
	Up     bool     `json:"up"`               // it answered at the daemon's last look
	Builds []string `json:"builds,omitempty"` // this machine's projects it builds
	For    []string `json:"for,omitempty"`    // its projects that are built here

	Parts []machinePart `json:"parts,omitempty"` // the parts of this machine's projects it builds
}

// peerUp: the machine answered at the daemon's last look. It asks nobody.
func peerUp(name string) bool {
	v, ok := peerAt.Load(name)
	if !ok {
		return false
	}
	x := v.(peerSeen)
	return x.err == nil && time.Since(x.at) < 3*awayEvery
}

// boardMachines are the machines this one is paired with, for the board: the daemon looks at each on every pass
// of followAway, so nothing here waits for a machine that is off.
func boardMachines() []boardMachine {
	var out []boardMachine
	for _, n := range peerNames() {
		m := boardMachine{Name: n}
		m.Up = peerUp(n)
		m.Builds, m.For = projectsWith(n)
		m.Parts = partsOn(n)
		out = append(out, m)
	}
	return out
}

// lookAt asks p whether it is there, and remembers the answer for the board: where it last answered first, then
// everywhere it is known by.
func (p Peer) lookAt() {
	if v, ok := peerAt.Load(p.Name); ok {
		if x := v.(peerSeen); x.err == nil && p.hello(x.addr) {
			peerAt.Store(p.Name, peerSeen{addr: x.addr, at: time.Now()})
			return
		}
		peerAt.Delete(p.Name)
	}
	p.reach()
}

// ---- commands ----

// awayRoute decides where a command run in an away checkout runs. What acts on this checkout's own files runs
// here: moving the project, a job of the owner's and a wait for it. A builder's commands are refused: nothing is
// built here. Everything else is the swarm's, and runs on the machine that builds the project.
func (e *Env) awayRoute(r *Repo, a awayMark, cmd string, args []string) (code int, done bool) {
	switch cmd {
	case "send", "notify-reply":
		return 0, false
	case "run":
		if len(args) == 2 && (args[0] == "--now" || args[0] == "--stop") {
			if _, err := r.job(args[1]); err != nil {
				break // not a job of this checkout: one of the swarm's
			}
		}
		return 0, false
	case "wait":
		if waitsHere(r, args) {
			return 0, false
		}
	case "start", "save", "done", "task":
		e.say("AWAY %s is built on %s: nothing is built in this checkout. Bring it back: swairm send here", r.Name(), a.On)
		return 1, true
	}
	if os.Getenv("SWAIRM_FORWARDED") != "" {
		e.say("LOST %s: %s was told it is built here, and this machine has it built on %s. Take it back on the machine that has its tickets: swairm send here --lost", r.Name(), machineName(), a.On)
		return 1, true
	}
	return e.forward(r, a, cmd, args), true
}

// waitsHere: every condition of a wait is a job of this checkout.
func waitsHere(r *Repo, args []string) bool {
	n := 0
	for i := 0; i < len(args); i++ {
		if args[i] == "--for" {
			i++
			continue
		}
		name, ok := strings.CutPrefix(args[i], "job:")
		if !ok {
			return false
		}
		if _, err := r.job(name); err != nil {
			return false
		}
		n++
	}
	return n > 0
}

type runAsk struct {
	Project string   `json:"project"`
	Args    []string `json:"args"`
	As      string   `json:"as,omitempty"`
	Stdin   string   `json:"stdin,omitempty"`
}

type runReply struct {
	Out  string `json:"out"`
	Code int    `json:"code"`
}

// forward runs one swairm command on the machine that builds r, as whoever runs it here, and prints what it says.
func (e *Env) forward(r *Repo, a awayMark, cmd string, args []string) int {
	in := runAsk{Args: append([]string{cmd}, args...), As: e.As}
	if slices.Contains(args, "-") { // the command reads its input: a plan to import
		b, _ := io.ReadAll(e.in())
		in.Stdin = string(b)
	}
	out, err := r.runOn(a.On, in)
	if err != nil {
		e.say("UNREACHABLE %s is built on %s: %v\nIts commands and board work again once it answers. To take the project back as it was sent: swairm send here --lost", r.Name(), a.On, err)
		return 1
	}
	if cmd == "status" {
		e.say("AWAY built on %s since %s; this checkout follows its %s (%s)", a.On, a.Since.Format("Jan 2 15:04"), r.Cfg.Base, r.syncNote())
	}
	fmt.Fprint(e.Out, out.Out)
	return out.Code
}

// runOn has the machine run a command in its checkout of r.
func (r *Repo) runOn(machine string, in runAsk) (out runReply, err error) {
	p, ok := peers()[machine]
	if !ok {
		return out, fmt.Errorf("%s is not paired with this machine any more (swairm pair)", machine)
	}
	in.Project = r.Name()
	ctx, cancel := context.WithTimeout(context.Background(), runFor)
	defer cancel()
	return out, p.call(ctx, "/run", in, &out)
}

// serveRun runs one swairm command for a paired machine in a project that is built here, in its main checkout.
func serveRun(w http.ResponseWriter, req *http.Request) {
	var in runAsk
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<20)).Decode(&in); err != nil || len(in.Args) == 0 {
		http.Error(w, "project and args are required", http.StatusBadRequest)
		return
	}
	r := projectHere(w, in.Project)
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), runFor)
	defer cancel()
	c := exec.CommandContext(ctx, selfPath(), in.Args...)
	// The command of whoever ran it there, never an agent of this machine's; a second hop is refused (awayRoute).
	c.Dir, c.Env, c.WaitDelay = r.Main, append(daemonEnv(), "SWAIRM_AS="+in.As, "SWAIRM_FORWARDED=1"), 5*time.Second
	c.Stdin = strings.NewReader(in.Stdin)
	b, err := c.CombinedOutput()
	out := runReply{Out: string(b)}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		out.Code = ee.ExitCode()
	case err != nil:
		out.Out, out.Code = out.Out+"FAILED "+err.Error()+"\n", 1
	}
	if cached, _, err := repoByName(in.Project); err == nil {
		forget(cached)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// ---- the board ----

// awaySeen is the last state of an away project its machine gave the board, and when: what the board goes on
// showing, marked as old, while that machine does not answer.
type awaySeen struct {
	move string // the stay it is from: a project sent again starts with none
	at   time.Time
	st   boardState
}

var awayLast sync.Map // a project's main checkout -> awaySeen

// awayBoard is the board's state of a project built on another machine: that machine's own. When it does not
// answer, it is the last state it gave, with why and since when: an empty project would read as its tickets
// being gone. With none to show (the daemon started since), an empty one that says so.
func (r *Repo) awayBoard(a awayMark, names []string) boardState {
	st := boardState{Repo: r.Name(), Repos: names, Base: r.Cfg.Base, Away: a.On, Machine: machineNow(), Machines: boardMachines(), RC: rcBoard(), Now: time.Now(),
		Agents: []boardAgent{}, Tickets: []boardTicket{}, Questions: []Question{}, Events: []string{}}
	down := func(why string) boardState {
		if v, ok := awayLast.Load(r.Main); ok && v.(awaySeen).move == a.Move {
			last := v.(awaySeen)
			st = last.st
			st.Now, st.AwayAsOf, st.Machine = time.Now(), last.at, machineNow()
		}
		st.Repos, st.Away, st.AwayErr, st.Machines, st.RC = names, a.On, why, boardMachines(), rcBoard()
		return st
	}
	p, ok := peers()[a.On]
	if !ok {
		return down(a.On + " is not paired with this machine any more")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	resp, err := p.do(ctx, http.MethodGet, "/board/api/state?repo="+url.QueryEscape(r.Name()), nil, "")
	if err != nil {
		return down(err.Error())
	}
	defer resp.Body.Close()
	var got boardState
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&got) != nil || got.Repo != r.Name() {
		return down(a.On + " does not have " + r.Name() + " (swairm machines)")
	}
	got.Repos, got.Away, got.Guest, got.Machines = names, a.On, "", st.Machines // this machine's own view of the machines
	got.RC = st.RC                                                              // and its own Remote Control
	awayLast.Store(r.Main, awaySeen{move: a.Move, at: time.Now(), st: got})
	return got
}

// awayNamed is the project of that name when it is built on another machine.
func awayNamed(name string) (*Repo, awayMark, bool) {
	if name == "" || name == allRepos {
		return nil, awayMark{}, false
	}
	r, _, err := repoByName(name)
	if err != nil {
		return nil, awayMark{}, false
	}
	a, ok := r.away()
	return r, a, ok
}

func anyAway() bool {
	for dir := range registeredRepos() {
		if awayDir(dir) {
			return true
		}
	}
	return false
}

// awayProxy wraps the board's API: a request about a project that is built on another machine is answered by
// that machine's board, so every view and action of the board works on it; so is one about a ticket or an agent of
// a part that another machine builds, when the project itself is built here (partTarget). The state and the project menu are
// not passed on: they hold every project, each from where it is built (cachedBoard).
func awayProxy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path
		if callerOf(req).Name != "" { // a paired machine, known by its key: its board checked its own page
			req.Header.Set("X-Swairm", "1")
		}
		if !strings.HasPrefix(path, "/api/") || path == "/api/state" || path == "/api/projects" || path == "/api/ping" || !anyAway() && len(withParts()) == 0 {
			next.ServeHTTP(w, req)
			return
		}
		q := req.URL.Query()
		var body map[string]json.RawMessage
		var raw []byte
		if req.Method == http.MethodPost {
			raw, _ = io.ReadAll(http.MaxBytesReader(w, req.Body, 8<<20))
			json.Unmarshal(raw, &body)
			req.Body = io.NopCloser(bytes.NewReader(raw))
		}
		get := func(k string) string {
			var s string
			if v, ok := body[k]; ok && json.Unmarshal(v, &s) == nil {
				return s
			}
			return q.Get(k)
		}
		set := func(k, v string) {
			if _, ok := body[k]; ok {
				body[k], _ = json.Marshal(v)
				return
			}
			q.Set(k, v)
		}
		repo := get("repo")
		if repo == allRepos { // under All projects a ticket or an agent is "project/name"
			for _, k := range []string{"id", "name"} {
				if n, rest, ok := strings.Cut(get(k), "/"); ok {
					if _, _, away := awayNamed(n); away {
						repo = n
						set("repo", n)
						set(k, rest)
						break
					}
				}
			}
		}
		r, a, ok := awayNamed(repo)
		var ask partAsk
		if !ok {
			if ask, ok = partTarget(path, get); !ok {
				next.ServeHTTP(w, req)
				return
			}
		}
		if req.Method == http.MethodPost && req.Header.Get("X-Swairm") != "1" { // another site's page, as in boardHandler
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if ask.r != nil {
			set("repo", ask.r.Name())
			set(ask.key, ask.val)
			if body != nil {
				raw, _ = json.Marshal(body)
			}
			servePart(w, req, next, ask, q, raw)
			return
		}
		var send io.Reader
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		if req.Method == http.MethodPost {
			send = bytes.NewReader(raw)
		}
		p, paired := peers()[a.On]
		if !paired {
			http.Error(w, a.On+", which builds "+repo+", is not paired with this machine any more", http.StatusBadGateway)
			return
		}
		resp, err := p.do(req.Context(), req.Method, "/board"+path+"?"+q.Encode(), send, req.Header.Get("Content-Type"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		passOn(w, resp)
		if req.Method == http.MethodPost {
			forget(r)
		}
	})
}

// passOn answers a board request with another machine's reply to it.
func passOn(w http.ResponseWriter, resp *http.Response) {
	for _, k := range []string{"Content-Type", "Content-Length", "Cache-Control"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// awayAct sends one of the board's actions about r to the machine that builds it: what the board does for every
// project at once (lanes, the gate's mode, a health check) reaches the ones built elsewhere this way.
func (r *Repo) awayAct(a awayMark, path string, body map[string]any) error {
	p, ok := peers()[a.On]
	if !ok {
		return fmt.Errorf("%s is not paired with this machine any more", a.On)
	}
	body["repo"] = r.Name()
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := p.do(ctx, http.MethodPost, "/board"+path, bytes.NewReader(b), "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return replyErr(p, resp)
	}
	return nil
}

// ---- what its agents need of the owner ----

// outNote is one notification of a guest project, kept for the machine it is built for: a ticket event as Herald
// shows it (Note, its Open the part after the board's address), a message or an alert (Kind, ID, Title, Message),
// a question to answer from (Q, with Kind), or a question to take away again (Withdraw).
type outNote struct {
	N        int         `json:"n"`
	At       time.Time   `json:"at"`
	Note     *heraldNote `json:"note,omitempty"`
	Kind     string      `json:"kind,omitempty"`
	ID       string      `json:"id,omitempty"`
	Title    string      `json:"title,omitempty"`
	Message  string      `json:"message,omitempty"`
	Q        *Question   `json:"q,omitempty"`
	Withdraw int         `json:"withdraw,omitempty"`
	Phoned   bool        `json:"phoned,omitempty"` // the session there told the owner's phone already (rcFetched)
}

// outbox keeps a notification for the machine the project is built for.
func (r *Repo) outbox(n outNote) {
	num, err := r.next("outbox")
	if err != nil {
		return
	}
	n.N, n.At = num, time.Now()
	os.MkdirAll(r.p("outbox"), 0o755)
	writeJSON(r.p("outbox", fmt.Sprintf("%09d.json", num)), n)
}

// outboxAfter hands over the notifications after number after, the oldest first, and drops the ones before it,
// which arrived. A routine one that waited longer than outboxKeep is dropped too: it is no news any more.
func (r *Repo) outboxAfter(after int) []outNote {
	var out []outNote
	for _, f := range listJSON(r.p("outbox")) {
		var n outNote
		if readJSON(f, &n) != nil || n.N <= after || n.Note != nil && time.Since(n.At) > outboxKeep {
			os.Remove(f)
			continue
		}
		if len(out) < outboxMost {
			out = append(out, n)
		}
	}
	return out
}

func (r *Repo) questionFile(n int) string { return r.p("questions", fmt.Sprintf("%06d.json", n)) }

// tellFrom tells the owner, on this machine, of something the machine that builds r kept for them. A question is
// copied here first: the notification it becomes is answered from, and the answer goes back (answerOwner).
func (r *Repo) tellFrom(a awayMark, n outNote) {
	if os.Getenv("SWAIRM_NO_NOTIFY") != "" {
		return
	}
	tell := r.tellNow
	if n.Phoned {
		tell = r.showNow
	}
	switch {
	case n.Withdraw > 0:
		var q Question
		if qf := r.questionFile(n.Withdraw); readJSON(qf, &q) == nil && q.Answer == "" {
			q.Answer, q.Answered = "answered on "+a.On, time.Now()
			writeJSON(qf, q)
		}
		r.stopReply(n.Withdraw, false)
	case n.Q != nil:
		q := *n.Q
		q.Answer = ""
		writeJSON(r.questionFile(q.N), q)
		tell(n.Kind, n.ID, n.Title, n.Message, &q)
	case n.Note != nil:
		if h := heraldPath(); h != "" {
			x := *n.Note
			x.Open = r.boardURL() + x.Open
			r.herald(h, x)
		}
	default:
		tell(n.Kind, n.ID, n.Title, n.Message, nil)
	}
}

// answerOwner records the owner's answer to question n, given in a notification: here, or on the machine that
// builds the project (or the part of it the question is from: answer does that).
func (r *Repo) answerOwner(n int, text string) error {
	a, ok := r.away()
	if !ok {
		_, err := r.answer(n, "human", text, false)
		return err
	}
	var b bytes.Buffer
	if code := (&Env{Out: &b, As: "human"}).forward(r, a, "answer", []string{strconv.Itoa(n), text}); code != 0 {
		return errors.New(oneLine(b.String(), 200))
	}
	var q Question
	if qf := r.questionFile(n); readJSON(qf, &q) == nil {
		q.Answer, q.By, q.Answered = text, "human", time.Now()
		writeJSON(qf, q)
	}
	return nil
}

// ---- following its base ----

type pullAsk struct {
	Project string    `json:"project"`
	After   int       `json:"after"`
	Since   time.Time `json:"since,omitzero"` // for a part: only the tickets changed since then, by the asked machine's clock
}

type pullReply struct {
	Base  string    `json:"base"`            // the base's commit on the machine that builds the project
	Notes []outNote `json:"notes,omitempty"` // what its agents need of the owner, since After
	Gone  string    `json:"gone,omitempty"`  // it is not built there: the machine it went to

	// For a machine whose part of the project is built there (partPull). At is when, by the clock there.
	At      time.Time `json:"at,omitzero"`
	Tickets []Ticket  `json:"tickets,omitempty"`
	Agents  []Agent   `json:"agents,omitempty"` // the ones running there
	Idle    bool      `json:"idle,omitempty"`   // nothing of the part can go on there
}

func servePull(w http.ResponseWriter, req *http.Request) {
	var in pullAsk
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r := projectHere(w, in.Project)
	if r == nil {
		return
	}
	var out pullReply
	if a, ok := r.away(); ok {
		out.Gone = a.On
	} else if from := callerOf(req).Name; r.guestOf() == from {
		if g, ok := r.partGuest(); ok {
			r.partPull(&out, g, in.Since)
		}
		out.Notes = r.outboxAfter(in.After)
		r.rcFetched(in.After, out.Notes)
	}
	out.Base = rev(r.Main, "refs/heads/"+r.Cfg.Base) // last: it holds every ticket that is landed above
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// serveBundle sends the base's commits the asker lacks, as a git bundle; nothing when it lacks none.
func serveBundle(w http.ResponseWriter, req *http.Request) {
	var in struct {
		Project string   `json:"project"`
		Have    []string `json:"have"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r := projectHere(w, in.Project)
	if r == nil {
		return
	}
	file, err := r.bundleBase(in.Have)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if file == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer os.Remove(file)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, req, file)
}

// bundleBase writes a git bundle of the base's commits that are not in have; "" when there are none.
func (r *Repo) bundleBase(have []string) (string, error) {
	args := []string{"refs/heads/" + r.Cfg.Base}
	for _, h := range have {
		if r.hasCommit(h) {
			args = append(args, "^"+h)
		}
	}
	if n := mustGit(r.Main, append([]string{"rev-list", "--count"}, args...)...); n == "" || n == "0" {
		return "", nil
	}
	dir := filepath.Join(machinesDir(), "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file := filepath.Join(dir, "base-"+newMoveID()+".bundle")
	if _, err := git(r.Main, append([]string{"bundle", "create", "--quiet", file}, args...)...); err != nil {
		return "", err
	}
	return file, nil
}

var errBaseMoved = errors.New("the base moved meanwhile")

// serveBase takes commits made on the asker's checkout onto the base here, under the landing lock, and only when
// they are built on the base as it is: the asker rebases them when it is not (followBase).
func serveBase(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	r := projectHere(w, q.Get("project"))
	if r == nil {
		return
	}
	old, tip, base := q.Get("old"), q.Get("new"), r.Cfg.Base
	dir := filepath.Join(machinesDir(), "tmp")
	os.MkdirAll(dir, 0o700)
	file := filepath.Join(dir, "in-"+newMoveID()+".bundle")
	f, err := os.Create(file)
	if err == nil {
		_, err = io.Copy(f, req.Body)
		f.Close()
	}
	defer os.Remove(file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	in := "refs/swairm/in/" + base
	n := ""
	err = withLock(r.p("land.lock"), func() error {
		if rev(r.Main, "refs/heads/"+base) != old {
			return errBaseMoved
		}
		if _, err := git(r.Main, "fetch", "--quiet", "--no-tags", file, "+refs/heads/"+base+":"+in); err != nil {
			return err
		}
		defer git(r.Main, "update-ref", "-d", in)
		if rev(r.Main, in) != tip || !r.isAncestor(old, tip) {
			return errors.New("what arrived is not built on the base")
		}
		n = mustGit(r.Main, "rev-list", "--count", old+".."+tip)
		return r.moveBase(old, tip)
	})
	switch {
	case errors.Is(err, errBaseMoved):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		r.event("BASE %s: %s commit(s) made on %s's checkout", short(tip), n, callerOf(req).Name)
		w.Write([]byte("{}"))
	}
}

// awaySyncRec is how far this checkout has followed the machine that builds its project.
type awaySyncRec struct {
	After  int       `json:"after"`           // the last notification fetched
	Synced time.Time `json:"synced,omitzero"` // when the two bases last agreed
	Err    string    `json:"err,omitempty"`   // why they do not, as last seen
	Told   string    `json:"told,omitempty"`  // the Err the owner was told of
}

// ownerErr is something only the owner can settle: the daemon tells them once.
type ownerErr struct{ msg string }

func (e ownerErr) Error() string { return e.msg }

func (r *Repo) syncRec() awaySyncRec {
	var s awaySyncRec
	readJSON(r.p("away-sync.json"), &s)
	return s
}

// syncNote says in a few words how this checkout follows its project's base.
func (r *Repo) syncNote() string {
	s := r.syncRec()
	switch {
	case s.Err != "":
		return "not in step: " + s.Err
	case s.Synced.IsZero():
		return "not in step yet"
	}
	return "in step " + ago(time.Since(s.Synced)) + " ago"
}

// awaySync follows the machine that builds r once: it fetches what its agents need of the owner and tells them,
// then brings this checkout's base and the one there in step.
func (r *Repo) awaySync(a awayMark) error {
	p, ok := peers()[a.On]
	if !ok {
		return fmt.Errorf("%s is not paired with this machine any more", a.On)
	}
	s := r.syncRec()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	var got pullReply
	err := p.call(ctx, "/pull", pullAsk{Project: r.Name(), After: s.After}, &got)
	cancel()
	if err != nil {
		return err
	}
	if got.Gone != "" {
		return fmt.Errorf("%s says %s is built on %s", a.On, r.Name(), got.Gone)
	}
	for _, n := range got.Notes {
		r.tellFrom(a, n)
		s.After = max(s.After, n.N)
	}
	if !r.follows(a) {
		return nil
	}
	if len(got.Notes) > 0 {
		writeJSON(r.p("away-sync.json"), s)
	}
	return r.followBase(a, p, got.Base)
}

// follows is whether this checkout still follows its project under the mark a. A round of following may take
// minutes, and a part of the project may be put in place here meanwhile (promoteMove): from then on the base here
// is the part's line, which must neither go to the base there nor take it.
func (r *Repo) follows(a awayMark) bool {
	now, ok := r.away()
	return ok && now.On == a.On && now.Move == a.Move && r.guestOf() == ""
}

// followBase brings this checkout's base and theirs, the base on the machine that builds the project, in step,
// the way git pull --rebase and git push do: what landed there moves the base here forward; commits made here
// go there when they are built on theirs; when both moved, the commits made here are rebased onto theirs first,
// in a main checkout that has the base checked out and nothing uncommitted. It stops when the project is not
// followed under the mark a any more.
func (r *Repo) followBase(a awayMark, p Peer, theirs string) error {
	base := r.Cfg.Base
	if theirs == "" {
		return fmt.Errorf("%s has no branch %s", p.Name, base)
	}
	ref := awayRef + base
	if !r.hasCommit(theirs) {
		if err := r.fetchBase(p, ref); err != nil {
			return err
		}
		if !r.hasCommit(theirs) {
			return nil // it moved on while fetching: the next round has it
		}
	}
	mine := rev(r.Main, "refs/heads/"+base)
	if !r.follows(a) { // asked after the fetch, which can take long, and after mine was read: mine is no part's line
		return nil
	}
	git(r.Main, "update-ref", ref, theirs)
	switch {
	case mine == theirs:
		return nil
	case mine == "":
		_, err := git(r.Main, "update-ref", "refs/heads/"+base, theirs)
		return err
	case r.isAncestor(mine, theirs):
		if err := r.moveBase(mine, theirs); err != nil {
			return ownerErr{fmt.Sprintf("%s landed work this checkout cannot take: %v", p.Name, err)}
		}
		return nil
	case !r.isAncestor(theirs, mine):
		n := mustGit(r.Main, "rev-list", "--count", theirs+".."+mine)
		if mustGit(r.Main, "symbolic-ref", "--quiet", "--short", "HEAD") != base || mustGit(r.Main, "status", "--porcelain", "--untracked-files=no") != "" {
			return ownerErr{fmt.Sprintf("%s commit(s) on %s here and work landed on %s: check out %s in %s with nothing uncommitted, and they are put on top of what landed", n, base, p.Name, base, r.Main)}
		}
		if _, err := git(r.Main, "rebase", "--quiet", theirs); err != nil {
			git(r.Main, "rebase", "--abort")
			return ownerErr{fmt.Sprintf("%s commit(s) on %s here conflict with what landed on %s: in %s run git rebase %s, resolve, git rebase --continue", n, base, p.Name, r.Main, ref)}
		}
		mine = rev(r.Main, "refs/heads/"+base)
	}
	return r.pushBase(p, ref, theirs, mine)
}

// fetchBase fetches the base's commits this checkout lacks from p into ref.
func (r *Repo) fetchBase(p Peer, ref string) error {
	b, _ := json.Marshal(map[string]any{"project": r.Name(), "have": r.tips()})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	resp, err := p.do(ctx, http.MethodPost, "/bundle", bytes.NewReader(b), "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return replyErr(p, resp)
	}
	dir := filepath.Join(machinesDir(), "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file := filepath.Join(dir, "base-"+newMoveID()+".bundle")
	defer os.Remove(file)
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		return err
	}
	_, err = git(r.Main, "fetch", "--quiet", "--no-tags", file, "+refs/heads/"+r.Cfg.Base+":"+ref)
	return err
}

// pushBase takes the commits made here on top of theirs to the machine that builds the project. A base that moved
// there meanwhile refuses them, and the next round rebases.
func (r *Repo) pushBase(p Peer, ref, theirs, mine string) error {
	file, err := r.bundleBase([]string{theirs})
	if err != nil || file == "" {
		return err
	}
	defer os.Remove(file)
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	q := url.Values{"project": {r.Name()}, "old": {theirs}, "new": {mine}}
	resp, err := p.do(ctx, http.MethodPost, "/base?"+q.Encode(), f, "application/octet-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		git(r.Main, "update-ref", ref, mine)
		r.event("BASE %s taken to %s, which builds the project", short(mine), p.Name)
		return nil
	case http.StatusConflict:
		return nil // work landed there meanwhile: the next round puts these commits on top of it
	}
	return replyErr(p, resp)
}

// followAway is the daemon's pass over the projects that are built on other machines, and the moves cut off: each
// away project and each part of one is followed once, a move that was never released is given up, and a project staged here is started
// or dropped as its sender says.
func followAway(e *Env) {
	for _, p := range peers() {
		p.lookAt()
	}
	rcLookAtPeers()
	rcOutboxes()
	for dir := range registeredRepos() {
		st := filepath.Join(dir, ".git", "swarm")
		isAway, isMoving, hasParts := awayDir(dir), fileExists(filepath.Join(st, "moving.json")), fileExists(filepath.Join(st, "parts.json"))
		if !isAway && !isMoving && !hasParts {
			continue
		}
		r, err := openRepoQuiet(dir)
		if err != nil {
			continue
		}
		if isMoving {
			var m movingMark
			if readJSON(r.p("moving.json"), &m) == nil && time.Since(m.At) > moveFor {
				r.resume(m.Move)
				e.say("%s MOVE of %s to %s given up after %s: it is built here again", time.Now().Format(time.RFC3339), r.Name(), m.To, ago(moveFor))
			}
		}
		if a, ok := r.away(); ok {
			r.synced(e, a, r.awaySync(a))
		} else if hasParts {
			followParts(e, r)
		}
	}
	settleIncoming(e)
	settleInits()
}

// synced records how a round of following went. The owner is told once of what only they can settle (commits
// here that do not go on top of what landed there, a checkout that cannot take what landed), not of a machine that
// is off: the board says that.
func (r *Repo) synced(e *Env, a awayMark, err error) {
	if !r.follows(a) { // it is built here since: nothing is followed, and the next stay elsewhere starts afresh
		return
	}
	s := r.syncRec()
	was := s.Err
	s.Err = ""
	if err != nil {
		s.Err = err.Error()
	} else {
		s.Synced, s.Told = time.Now(), ""
	}
	if s.Err != was {
		e.say("%s FOLLOWING %s on %s: %s", time.Now().Format(time.RFC3339), r.Name(), a.On, cmp.Or(s.Err, "in step again"))
	}
	var mine ownerErr
	if errors.As(err, &mine) && s.Told != s.Err {
		s.Told = s.Err
		r.alertOnce(fmt.Sprintf("away-%x", sha1.Sum([]byte(s.Err)))[:21], "", "Swarm: "+r.Name()+" is out of step with "+a.On, s.Err)
	}
	writeJSON(r.p("away-sync.json"), s)
}

// awayOf is r's away mark, when it was found and is built on another machine.
func awayOf(r *Repo, err error) (awayMark, bool) {
	if err != nil || r == nil {
		return awayMark{}, false
	}
	return r.away()
}

// awaySearch is the board's ticket search in a project built on another machine, each hit's id under key.
func (r *Repo) awaySearch(a awayMark, q, key string) []searchResult {
	p, ok := peers()[a.On]
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	resp, err := p.do(ctx, http.MethodGet, "/board/api/search?"+url.Values{"repo": {r.Name()}, "q": {q}}.Encode(), nil, "")
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var got struct {
		Hits []searchResult `json:"hits"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&got) != nil {
		return nil
	}
	for i := range got.Hits {
		got.Hits[i].ID = key + got.Hits[i].ID
	}
	return got.Hits
}
