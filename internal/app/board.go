package app

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed board.html
var boardHTML []byte

// cmdBoard makes sure the daemon is up and prints (or opens) the board's address.
func cmdBoard(e *Env, args []string) int {
	if len(args) > 0 && args[0] == "--serve" { // foreground, for machines without the daemon
		ln := fmt.Sprintf("127.0.0.1:%d", boardPort())
		e.say("BOARD http://%s/", ln)
		if err := http.ListenAndServe(ln, boardHandler()); err != nil {
			return e.fail(err)
		}
		return 0
	}
	ensureDaemon()
	url := fmt.Sprintf("http://127.0.0.1:%d/", boardPort())
	if r, err := openRepo(e.Cwd); err == nil {
		r.register()
		url = boardURL(r)
	}
	e.say("BOARD %s", url)
	if len(args) > 0 && args[0] == "--open" {
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
		exec.Command(opener, url).Start()
	}
	return 0
}

// ticketDetail: the fields a card shows only when it is opened (GET /api/ticket).
type ticketDetail struct {
	Brief    string                     `json:"brief,omitempty"`
	Accept   Checks                     `json:"accept,omitempty"`
	Scope    []string                   `json:"scope,omitempty"`
	Read     []string                   `json:"read,omitempty"`
	Review   bool                       `json:"review,omitempty"` // a reviewer must pass it
	Attempts int                        `json:"attempts,omitempty"`
	Log      []Note                     `json:"log,omitempty"`   // the last 100
	Fails    []CheckRun                 `json:"fails,omitempty"` // each failed run of its checks, newest first (checkFails)
	More     map[string]json.RawMessage `json:"more,omitempty"`  // the ticket's own keys
}

type boardTicket struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Milestone  string    `json:"milestone"`
	Epic       string    `json:"epic,omitempty"`
	Labels     []string  `json:"labels,omitempty"`
	Areas      []string  `json:"areas,omitempty"` // from swairm.json areas and its scope
	State      string    `json:"state"`
	Priority   int       `json:"priority"`
	Deps       []string  `json:"deps,omitempty"`
	Heard      string    `json:"heard,omitempty"`
	Stale      bool      `json:"stale,omitempty"`
	Cut        bool      `json:"cut,omitempty"` // its start was cut off: no builder, it is started again at once
	Cost       float64   `json:"cost,omitempty"`
	LandedAt   time.Time `json:"landed_at,omitzero"`
	Updated    time.Time `json:"updated,omitzero"`
	Bounces    int       `json:"bounces,omitempty"`
	Bounce     string    `json:"bounce,omitempty"`
	Watch      bool      `json:"watch,omitempty"`     // watched by the owner: every event about it is a notification
	FailRuns   int       `json:"fail_runs,omitempty"` // failed runs of its checks on record (checkFails)
	HoldWhy    string    `json:"hold_reason,omitempty"`
	Results    []Result  `json:"results,omitempty"`
	Model      string    `json:"model,omitempty"`
	Effort     string    `json:"effort_level,omitempty"`
	MaxContext int       `json:"max_context,omitempty"` // its own context limit, as set on the ticket
	// Its limits where they are not the repository's (limits.go): where its agent wraps up and is stopped, its token
	// budget, and the limit it asks for with its model's window when the window cut it.
	CtxMax    int        `json:"ctx_max,omitempty"`
	CtxStop   int        `json:"ctx_stop,omitempty"`
	TokWarn   int        `json:"tok_warn,omitempty"`
	CtxAsked  int        `json:"ctx_asked,omitempty"`
	CtxWindow int        `json:"ctx_window,omitempty"`
	Attempts  int        `json:"attempts,omitempty"`
	Agent     string     `json:"agent,omitempty"`
	Context   int        `json:"context,omitempty"`
	Tokens    int        `json:"tokens,omitempty"` // used by every agent that worked on it
	Size      int        `json:"size,omitempty"`   // estimated lines, for the forecast
	Type      string     `json:"type,omitempty"`
	Started   time.Time  `json:"started,omitzero"`
	FilesOf   string     `json:"files_of,omitempty"` // a ready ticket waiting for this building ticket's files
	Waiting   string     `json:"waiting,omitempty"`  // what its builder is blocked in swairm wait on, and since when
	WaitSince time.Time  `json:"wait_since,omitzero"`
	Summary   string     `json:"summary,omitempty"`    // what the task is, in one line, from the on-device model
	Agents    []string   `json:"agents,omitempty"`     // every agent that worked on it, oldest first
	Runs      []agentRun `json:"runs,omitempty"`       // the same agents with how each one went, oldest first
	Tool      string     `json:"tool,omitempty"`       // its running agent's latest tool call
	Doing     string     `json:"doing,omitempty"`      // what that call does, or the agent's latest message
	Cmd       string     `json:"cmd,omitempty"`        // that call's shell command, when it runs swairm (the board links what it names)
	DoingAt   time.Time  `json:"doing_at,omitzero"`    // when that agent's log last grew
	DoingFrom time.Time  `json:"doing_since,omitzero"` // when that call or message began (the card counts from it)
	CPU       []int      `json:"cpu,omitempty"`        // its running agent's recent CPU samples (percent of one core)
	Mem       []int      `json:"mem,omitempty"`        // and memory samples (MB)
	Net       []int      `json:"net,omitempty"`        // and network samples (KB so far, macOS)
	CtxS      []int      `json:"ctx_s,omitempty"`      // and its context at each sample
	TokS      []int      `json:"tok_s,omitempty"`      // and its own tokens at each sample
	On        string     `json:"on,omitempty"`         // the machine that builds it in a part (State is Away), and its state there
	There     string     `json:"there,omitempty"`      // as shown there; "": not seen there yet
	Dates     [][]any    `json:"dates,omitempty"`      // its dates, kept small for the poll: unix seconds, what, note (cut), by, and its link where it has one
}

// agentRun is one agent's turn on a ticket, so the board can show a ticket handed from agent to agent.
type agentRun struct {
	Name    string    `json:"name"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Context int       `json:"context"`
	Tokens  int       `json:"tokens,omitempty"`
	How     string    `json:"how"` // live, handed over, stopped, landed, submitted, blocked, skipped, exit N, ended
}

// runOf says how an agent's turn went: from the WRAP UP it got, or else from its last line's keyword.
func runOf(a Agent, stopCtx int) agentRun {
	run := agentRun{Name: a.Name, Started: a.Started, Ended: a.Ended, Context: a.Context, Tokens: a.Tokens}
	last := a.Result
	if i := strings.LastIndex(strings.TrimSpace(last), "\n"); i >= 0 {
		last = strings.TrimSpace(last)[i+1:]
	}
	word := strings.ToLower(strings.Trim(strings.SplitN(strings.TrimSpace(last)+" ", " ", 2)[0], "*:"))
	switch {
	case a.live():
		run.How = "live"
	case a.Warned && a.Context >= cmp.Or(a.Stop, stopCtx):
		run.How = "stopped"
	case word == "landed" || word == "submitted" || word == "skipped":
		run.How = word
	case a.Warned:
		run.How = "handed over"
	case word == "blocked":
		run.How = word
	case a.Exit > 0:
		run.How = "exit " + strconv.Itoa(a.Exit)
	default:
		run.How = "ended"
	}
	return run
}

// boardAgent is an agent as the board shows it: its record and, while it runs, what it is doing.
type boardAgent struct {
	Agent
	Tool    string    `json:"tool,omitempty"`
	Doing   string    `json:"doing,omitempty"`
	Cmd     string    `json:"cmd,omitempty"`
	DoingAt time.Time `json:"doing_at,omitzero"`
	Since   time.Time `json:"doing_since,omitzero"`
	On      string    `json:"on,omitempty"` // the machine it runs on, when it builds a part there
}

type boardState struct {
	Pace      float64        `json:"pace,omitempty"` // median minutes from claim to landing, recent tickets
	PaceN     int            `json:"pace_n,omitempty"`
	Repo      string         `json:"repo"`
	Repos     []string       `json:"repos"`
	Base      string         `json:"base"`
	Gate      GateState      `json:"gate"`
	GateOn    bool           `json:"gate_on"`
	GateMode  *GateMode      `json:"gate_mode,omitempty"` // when the gate runs by itself; under All "mixed" when projects differ
	GateWhen  string         `json:"gate_when,omitempty"` // the same in a few words
	Conduct   bool           `json:"conduct"`
	Lanes     int            `json:"lanes"`
	On        int            `json:"on,omitempty"` // All projects only: how many of its Of projects have agents on
	Of        int            `json:"of,omitempty"`
	MaxCtx    int            `json:"max_context"`
	StopCtx   int            `json:"stop_context"`
	TokWarn   int            `json:"token_warn"`
	Agents    []boardAgent   `json:"agents"`
	Focus     []boardFocus   `json:"focus,omitempty"`     // the owner's focus; under All, each project's
	ForFocus  []string       `json:"for_focus,omitempty"` // the tickets a focus starts first: those it matches and their deps
	NextUp    []string       `json:"next_up,omitempty"`   // the ready tickets in the order they start (work.go's startOrder)
	Recent    []boardAgent   `json:"recent,omitempty"`    // the last agents that ended
	Tickets   []boardTicket  `json:"tickets"`
	Epics     []Epic         `json:"epics,omitempty"`
	Questions []Question     `json:"questions"`
	Events    []string       `json:"events"`
	Cost      float64        `json:"cost"`
	Jobs      []boardJob     `json:"jobs,omitempty"`      // this repository's running jobs; All projects: every repository's
	Health    []Finding      `json:"health,omitempty"`    // the repository's health findings the owner does not ignore (health.go)
	HealthRan time.Time      `json:"health_ran,omitzero"` // when the health checks last ran; zero: never
	Machine   machineState   `json:"machine"`
	Now       time.Time      `json:"now"`
	Away      string         `json:"away,omitempty"`      // the machine that builds the project, when it is not this one (away.go)
	AwayErr   string         `json:"away_err,omitempty"`  // why that machine's state of it is not shown, or not fresh
	AwayAsOf  time.Time      `json:"away_as_of,omitzero"` // with AwayErr: when that machine last gave the state shown
	Init      string         `json:"init,omitempty"`      // the project arrived here and its init has not passed: "running", or why it failed (init.go)
	Guest     string         `json:"guest,omitempty"`     // the machine the project is built here for
	Machines  []boardMachine `json:"machines,omitempty"`  // the machines this one is paired with, and whether each answers
	Parts     []boardPart    `json:"parts,omitempty"`     // the parts of the project other machines build, or that wait for their merge
	RC        boardRC        `json:"rc"`                  // this machine's Remote Control (boardrc.go)
}

// boardFocus is one group of a focus as the board shows it: its terms, how many tickets it starts first, whose
// under All.
type boardFocus struct {
	Repo  string   `json:"repo,omitempty"`
	Terms []string `json:"terms"`
	N     int      `json:"n"`
}

var (
	repoMu    sync.Mutex
	repoCache = map[string]*Repo{}
)

// repoByName finds a registered repository by its short name (the first one when nothing is asked for).
func repoByName(name string) (*Repo, []string, error) {
	repos := registeredRepos()
	var names []string
	byName := map[string]string{}
	for dir, n := range repos {
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		names = append(names, n)
		byName[n] = dir
	}
	sort.Strings(names)
	if name == "" && len(names) > 0 {
		name = names[0]
	}
	dir, ok := byName[name]
	if !ok {
		return nil, names, fmt.Errorf("no repository %q", name)
	}
	repoMu.Lock()
	defer repoMu.Unlock()
	if r := repoCache[dir]; r != nil {
		return r, names, nil
	}
	r, err := openRepo(dir)
	if err == nil {
		repoCache[dir] = r
	}
	return r, names, err
}

// stateTTL: a repository's board state is rebuilt at most this often, one build at a time, however many tabs poll
// it. A request never waits for a rebuild: it gets the last state built while the next one is made in the
// background. Building reads every ticket file, which took 6-20 s on a loaded machine (2026-11-30, 600 tickets,
// fseventsd busy). That holds for state nobody looked at for a while too: switching to another project on the
// board used to wait for a full build, so it opens on the last build and the page marks it as refreshing (its
// "now" is when it was built). Only the first ask for a repository, or the first after a change made on the
// board, waits.
const stateTTL = time.Second

var stateCache sync.Map // key (repository directory, or allRepos) -> *stateEntry; a change made on the board deletes it

// warmBoards builds, one after another in the background, the state of every repository the board lists that
// has none yet, so the first switch to one does not wait for a build either.
var warmOnce sync.Once

func warmBoards(names []string) {
	warmOnce.Do(func() {
		go func() {
			for _, n := range names {
				if r, _, err := repoByName(n); err == nil {
					if _, ok := stateCache.Load(r.Main); !ok {
						r.cachedBoard(names)
					}
				}
			}
		}()
	})
}

func boardHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(boardHTML)
	})
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, req *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"version": Version, "pid": os.Getpid()})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, req *http.Request) {
		want := req.URL.Query().Get("repo")
		r, names, err := repoByName(want)
		w.Header().Set("Content-Type", "application/json")
		var b []byte
		switch {
		case want == allRepos && len(names) > 0:
			b = allBoard(names)
		case err != nil:
			json.NewEncoder(w).Encode(boardState{Repos: names, Machines: boardMachines(), RC: rcBoard(), Now: time.Now()})
			return
		default:
			_, b = r.cachedBoard(names)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Write(b)
		warmBoards(names)
	})
	// The project menu: each repository's lanes and ticket counts, from its last built state.
	mux.HandleFunc("GET /api/usage", serveUsage)   // the header's machine meter
	mux.HandleFunc("GET /api/search", serveSearch) // ticket search, as swairm ticket search ranks it
	mux.HandleFunc("GET /api/projects", func(w http.ResponseWriter, req *http.Request) {
		_, names, _ := repoByName("")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(projects(names))
	})
	// One ticket's long fields (brief, checks, log), fetched when its card is opened: they were 80% of every
	// poll's state (2 MB for 700 tickets).
	mux.HandleFunc("GET /api/ticket", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		r, id, err := boardTarget(q.Get("repo"), q.Get("id"))
		var t *Ticket
		if err == nil {
			t, err = r.load(id)
		}
		if err != nil {
			http.Error(w, "no such ticket", http.StatusNotFound)
			return
		}
		d := ticketDetail{Brief: t.Brief, Accept: t.Accept, Scope: t.Scope, Read: t.Read, Review: bool(t.Review),
			Attempts: t.Attempts, More: t.Extra}
		if n := len(t.Log); n > 0 {
			d.Log = t.Log[max(0, n-100):]
		}
		d.Fails = checkFails(t)
		for i := range d.Fails { // runs from before tails were kept: what the logs still hold
			for j, f := range d.Fails[i].Failed {
				if len(t.CheckFails) == 0 && f.Log != "" {
					d.Fails[i].Failed[j].Tail = tailOf(readFile(f.Log), checkTailLines, checkTailBytes)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(d)
	})
	mux.HandleFunc("POST /api/answer", func(w http.ResponseWriter, req *http.Request) {
		// A custom header forces a CORS preflight, which we never grant: other sites cannot post here.
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			N    int    `json:"n"`
			Text string `json:"text"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" {
			http.Error(w, "repo, n and text are required", http.StatusBadRequest)
			return
		}
		r, _, err := repoByName(in.Repo)
		if err == nil {
			_, err = r.answer(in.N, "human", strings.TrimSpace(in.Text), false)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		forget(r)
		w.Write([]byte(`{"ok":true}`))
	})
	// A ticket action from the board runs the command the CLI runs, as "human", so the same rules hold (a hold needs a
	// reason, accept lands through the same checks). Its output line is the reply.
	mux.HandleFunc("POST /api/ticket/act", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			ID   string `json:"id"`
			Act  string `json:"act"`
			Text string `json:"text"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.ID == "" || in.Act == "" {
			http.Error(w, "repo, id and act are required", http.StatusBadRequest)
			return
		}
		r, id, err := boardTarget(in.Repo, in.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		out, code := r.boardAct(id, in.Act, strings.TrimSpace(in.Text))
		forget(r)
		if code != 0 {
			http.Error(w, out, http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
	// A ticket edited in the board's ticket sheet: only the keys that changed, as ticket set takes them (boardEdit).
	mux.HandleFunc("POST /api/ticket/edit", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string            `json:"repo"`
			ID   string            `json:"id"`
			Set  map[string]string `json:"set"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.ID == "" {
			http.Error(w, "repo, id and set are required", http.StatusBadRequest)
			return
		}
		r, id, err := boardTarget(in.Repo, in.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		out, code := r.boardEdit(id, in.Set)
		forget(r)
		if code != 0 {
			http.Error(w, out, http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
	// The owner's focus from the board: terms add a group, off with terms removes that group, no terms end it. It
	// runs swairm focus as "human". Repo is the project's own name, also under All.
	mux.HandleFunc("POST /api/focus", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo  string   `json:"repo"`
			Terms []string `json:"terms"`
			Off   bool     `json:"off"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Repo == "" {
			http.Error(w, "repo is required", http.StatusBadRequest)
			return
		}
		r, _, err := repoByName(in.Repo)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if len(in.Terms) == 0 || in.Off {
			in.Terms = append([]string{"off"}, in.Terms...)
		}
		var buf strings.Builder
		own := *r
		own.By = "owner"
		code := cmdFocus(&Env{Out: &buf, Cwd: r.Main, As: "human"}, &own, "human", in.Terms)
		forget(r)
		if out := strings.TrimSpace(buf.String()); code != 0 {
			http.Error(w, out, http.StatusConflict)
		} else {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"out": out})
		}
	})
	// An agent's transcript from block after on: the board follows a running agent with it.
	mux.HandleFunc("GET /api/agent", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		r, name, err := boardTarget(q.Get("repo"), q.Get("name"))
		var tr transcript
		if err == nil {
			after, _ := strconv.Atoi(q.Get("after"))
			tr, err = r.transcript(name, max(0, after), r.Cfg.Agent)
		}
		if err != nil {
			http.Error(w, "no such agent", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(tr)
	})
	mux.HandleFunc("GET /api/agent/log", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		r, name, err := boardTarget(q.Get("repo"), q.Get("name"))
		if err == nil {
			_, err = r.loadAgent(name)
		}
		if err != nil {
			http.Error(w, "no such agent", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		http.ServeFile(w, req, r.p("agents", name+".log"))
	})
	// An image in one of the agent's tool results (a screenshot it took or read), by the call's id and the image's
	// place in the result. A call's result never changes, so the browser keeps it.
	mux.HandleFunc("GET /api/agent/image", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		r, name, err := boardTarget(q.Get("repo"), q.Get("name"))
		if n, nerr := strconv.Atoi(q.Get("n")); err == nil && nerr == nil {
			if typ, img, ok := r.agentImage(name, q.Get("id"), n); ok {
				w.Header().Set("Content-Type", typ)
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
				w.Header().Set("Content-Length", strconv.Itoa(len(img)))
				w.Write(img)
				return
			}
		}
		http.Error(w, "no such image", http.StatusNotFound)
	})
	// Full check output, scoped to an attempt belonging to this agent. No caller-supplied filesystem paths.
	mux.HandleFunc("GET /api/agent/check-log", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		r, name, err := boardTarget(q.Get("repo"), q.Get("name"))
		if err == nil {
			var a Agent
			a, err = r.loadAgent(name)
			if err == nil {
				index, parseErr := strconv.Atoi(q.Get("check"))
				for _, run := range r.agentCheckLogs(a) {
					if run.ID != q.Get("run") || parseErr != nil || index < 0 || index >= len(run.Checks) {
						continue
					}
					if log := run.Checks[index].Log; log != "" {
						w.Header().Set("Content-Type", "text/plain; charset=utf-8")
						http.ServeFile(w, req, r.p("runs", a.Ticket, run.ID, log))
						return
					}
				}
			}
		}
		http.Error(w, "no such check log", http.StatusNotFound)
	})
	// Lanes: how many builders the daemon keeps running. Fewer lets the extra ones finish their ticket and stop.
	mux.HandleFunc("POST /api/lanes", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo  string `json:"repo"`
			Lanes int    `json:"lanes"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Lanes < 0 || in.Lanes > 20 {
			http.Error(w, "repo and lanes (0 to 20) are required", http.StatusBadRequest)
			return
		}
		targets := []string{in.Repo}
		how := "set on the board"
		if in.Repo == allRepos { // All projects: every repository gets these lanes
			_, targets, _ = repoByName("")
			how = "set for all projects on the board"
		}
		var errs []string
		for _, n := range targets {
			r, _, err := repoByName(n)
			if a, away := awayOf(r, err); away { // built on another machine: its lanes are set there
				if err := r.awayAct(a, "/api/lanes", map[string]any{"lanes": in.Lanes}); err != nil {
					errs = append(errs, n+": "+err.Error())
				}
				forget(r)
				continue
			}
			if err == nil {
				if in.Lanes == 0 {
					r.conductOff()
				} else {
					err = r.conductOn(in.Lanes)
				}
			}
			if err != nil {
				errs = append(errs, n+": "+err.Error())
				continue
			}
			r.event("LANES %d (%s)", in.Lanes, how)
			forget(r)
		}
		if len(errs) > 0 {
			http.Error(w, strings.Join(errs, "; "), http.StatusConflict)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	})
	// A running job's log, its last 64 KB: the Jobs view shows it under the job's row and follows it.
	mux.HandleFunc("GET /api/job/log", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		r, j, err := findJob(q.Get("repo"), q.Get("name"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(r.logTail(j, 64<<10)))
	})
	// Stop a job from the board, as `swairm run --stop` does; the ticket that started it is told.
	mux.HandleFunc("POST /api/job/stop", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, "repo and name are required", http.StatusBadRequest)
			return
		}
		r, j, err := findJob(in.Repo, in.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		out := r.stopJobByOwner(j)
		forget(r)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
	// A job's type from the board: daemon or oneshot.
	mux.HandleFunc("POST /api/job/type", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			Name string `json:"name"`
			Type string `json:"type"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, "repo, name and type are required", http.StatusBadRequest)
			return
		}
		r, j, err := findJob(in.Repo, in.Name)
		if err == nil {
			err = r.setJobType(j.Name, in.Type)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		r.event("TYPE job:%s %s by the owner", j.Name, in.Type)
		forget(r)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": "TYPE job:" + j.Name + " " + in.Type})
	})
	// Describe a job from the board: what it is for, in markdown.
	mux.HandleFunc("POST /api/job/desc", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			Name string `json:"name"`
			Desc string `json:"desc"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, "repo, name and desc are required", http.StatusBadRequest)
			return
		}
		r, j, err := findJob(in.Repo, in.Name)
		if err == nil {
			err = r.describeJob(j.Name, in.Desc)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		r.event("DESCRIBED job:%s by the owner", j.Name)
		forget(r)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": "DESCRIBED job:" + j.Name})
	})
	// Restart a job from the board: stop it, then start it again as it was started.
	mux.HandleFunc("POST /api/job/restart", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, "repo and name are required", http.StatusBadRequest)
			return
		}
		r, j, err := findJob(in.Repo, in.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		out, err := r.restartJobByOwner(j)
		forget(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
	// Start a job that waits for a heavy slot at once, without one, as `swairm run --now` does.
	mux.HandleFunc("POST /api/job/now", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, "repo and name are required", http.StatusBadRequest)
			return
		}
		r, j, err := findJob(in.Repo, in.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		out := r.runJobNow(j, "the owner (on the board)")
		forget(r)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
	// Run the full gate now, as `swairm gate` does: a background job, unless one is running. The reply is one line.
	mux.HandleFunc("POST /api/gate", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string `json:"repo"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, "repo is required", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if in.Repo == allRepos { // a gate belongs to one repository
			json.NewEncoder(w).Encode(map[string]string{"out": "Pick a project to run its gate"})
			return
		}
		r, _, err := repoByName(in.Repo)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		out := r.boardGate()
		forget(r)
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
	// When the gate runs by itself: a mode and its one value, for one repository or, under All projects, for every
	// repository that has a gate. Kept in the repository's state; swairm.json is not written.
	mux.HandleFunc("POST /api/gate/mode", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo  string `json:"repo"`
			Mode  string `json:"mode"`
			At    string `json:"at"`
			Load  int    `json:"load"`
			Every int    `json:"every"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Repo == "" {
			http.Error(w, "repo and mode are required", http.StatusBadRequest)
			return
		}
		targets, how := []string{in.Repo}, "set on the board"
		if in.Repo == allRepos {
			_, targets, _ = repoByName("")
			how = "set for all projects on the board"
		}
		var errs []string
		when := ""
		for _, n := range targets {
			r, _, err := repoByName(n)
			if err != nil {
				if in.Repo != allRepos {
					http.Error(w, err.Error(), http.StatusNotFound)
					return
				}
				errs = append(errs, n+": "+err.Error())
				continue
			}
			if a, away := r.away(); away { // built on another machine: its gate runs there
				r.awayAct(a, "/api/gate/mode", map[string]any{"mode": in.Mode, "at": in.At, "load": in.Load, "every": in.Every})
				forget(r)
				continue
			}
			if r.Cfg.Gate == "" {
				if in.Repo != allRepos {
					http.Error(w, `no gate: set "gate" in swairm.json first`, http.StatusBadRequest)
					return
				}
				continue
			}
			m, err := r.pickGateMode(in.Mode, in.At, in.Load, in.Every)
			if err != nil { // a bad mode or value is the same for every repository
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			when = m.String()
			r.event("GATE runs %s (%s)", when, how)
			forget(r)
		}
		if len(errs) > 0 {
			http.Error(w, strings.Join(errs, "; "), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "when": when})
	})
	// Health from the board: ignore a finding (doctor --ignore) and run the checks now (doctor), for one repository.
	mux.HandleFunc("POST /api/health/ignore", func(w http.ResponseWriter, req *http.Request) { boardHealthAct(w, req, "ignore") })
	mux.HandleFunc("POST /api/health/check", func(w http.ResponseWriter, req *http.Request) { boardHealthAct(w, req, "check") })
	settingsRoutes(mux)   // the Settings window: every setting, and saving some as swairm config does
	partRoutes(mux)       // the header's Bring home for a part (boardpart.go)
	rcRoutes(mux)         // the header's Phone control: Remote Control (boardrc.go)
	return awayProxy(mux) // a project built on another machine is answered by that machine (away.go)
}

// boardHealthAct is the two health buttons: the same as swairm doctor --ignore <id> and swairm doctor, as the owner
// (the board's page sends X-Swairm). Under All projects the id is "repo/id" and Check now checks every repository.
// The reply is one line; the board then reloads its state.
func boardHealthAct(w http.ResponseWriter, req *http.Request, act string) {
	if req.Header.Get("X-Swairm") != "1" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var in struct {
		Repo string `json:"repo"`
		ID   string `json:"id"`
	}
	if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Repo == "" || act == "ignore" && in.ID == "" {
		http.Error(w, "repo and id are required", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if act == "check" && in.Repo == allRepos {
		_, names, _ := repoByName("")
		n := 0
		for _, name := range names {
			if r, _, err := repoByName(name); err == nil {
				if a, away := r.away(); away { // built on another machine: checked there
					r.awayAct(a, "/api/health/check", map[string]any{})
					forget(r)
					continue
				}
				shown, _ := r.runHealth(false) // the owner is looking: nobody is told
				n += len(shown)
				forget(r)
			}
		}
		json.NewEncoder(w).Encode(map[string]string{"out": fmt.Sprintf("CHECKED %d finding(s) in %d project(s)", n, len(names))})
		return
	}
	r, id, err := boardTarget(in.Repo, in.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	var out string
	if act == "ignore" {
		var b strings.Builder
		doctorHealth(&Env{Out: &b, As: "human"}, r, []string{"--ignore", id})
		out = strings.TrimSpace(b.String())
	} else {
		shown, _ := r.runHealth(false) // the owner is looking: nobody is told
		out = fmt.Sprintf("CHECKED %d finding(s)", len(shown))
	}
	forget(r)
	json.NewEncoder(w).Encode(map[string]string{"out": out})
}

// boardHealth is the findings the owner does not ignore, and when the checks last ran.
func (r *Repo) boardHealth() ([]Finding, time.Time) {
	h := r.healthState()
	var shown []Finding
	for _, f := range h.Findings {
		if !slices.Contains(h.Ignored, f.ID) {
			shown = append(shown, f)
		}
	}
	return shown, h.Ran
}

// boardGate starts the gate job for the board's button and says what happened in one line.
func (r *Repo) boardGate() string {
	if r.Cfg.Gate == "" {
		return `NO GATE set in swairm.json`
	}
	if j, err := r.job("gate"); (err == nil && j.running()) || r.gateState().Running() {
		return "RUNNING gate already"
	}
	if _, err := r.startJob("gate", []string{selfPath(), "--as", "gate", "gate"}, r.Main, true, aloneWord(r.Cfg, r.Cfg.Gate), "gate", "", ""); err != nil {
		return "FAILED gate: " + err.Error()
	}
	r.event("GATE started (from the board)")
	return "STARTED gate"
}

func (r *Repo) boardState() boardState {
	st := boardState{Repo: r.Name(), Base: r.Cfg.Base, Gate: r.gateState(), GateOn: r.Cfg.Gate != "", Now: time.Now()}
	if st.GateOn {
		m := st.Gate.mode(r.cfgGateMode())
		st.GateMode, st.GateWhen = &m, m.String()
	}
	f, on := r.conductFlag()
	st.Conduct, st.Lanes, st.MaxCtx, st.StopCtx, st.TokWarn = on, f.Lanes, r.Cfg.MaxContext, r.Cfg.StopContext, r.Cfg.TokenWarn
	st.Jobs, st.Machine = r.boardJobs(), slotsNow(r)
	st.Guest, st.Machines, st.Init = r.guestOf(), boardMachines(), r.initShown()
	st.RC = rcBoard()
	st.Health, st.HealthRan = r.boardHealth()
	byTicket := map[string]boardAgent{}
	worked := map[string][]string{}
	runs := map[string][]agentRun{}
	tokens := map[string]int{}
	models := map[string]string{} // the model of each ticket's latest agent
	var ended []boardAgent
	all := r.allAgents()
	sort.SliceStable(all, func(i, j int) bool { return all[i].Started.Before(all[j].Started) })
	for _, a := range all {
		if a.Ticket != "" {
			worked[a.Ticket] = append(worked[a.Ticket], a.Name)
			runs[a.Ticket] = append(runs[a.Ticket], runOf(a, r.Cfg.StopContext))
			tokens[a.Ticket] += a.Tokens
			models[a.Ticket] = cmp.Or(a.Model, models[a.Ticket])
		}
		if !a.live() {
			if !a.Ended.IsZero() {
				ended = append(ended, boardAgent{Agent: a})
			}
			continue
		}
		ba := boardAgent{Agent: a}
		ba.Tool, ba.Doing, ba.Cmd, ba.DoingAt, ba.Since = doing(a.Log)
		st.Agents = append(st.Agents, ba)
		if a.Ticket != "" {
			byTicket[a.Ticket] = ba
		}
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].Ended.After(ended[j].Ended) })
	st.Recent = ended[:min(8, len(ended))]
	ts := r.all()
	if gs, first := r.focus(ts); len(gs) > 0 {
		for _, g := range gs {
			st.Focus = append(st.Focus, boardFocus{Terms: g.Terms, N: len(g.First)})
		}
		st.ForFocus = sortedKeys(first)
	}
	st.NextUp = r.nextUp(ts)
	if aw := r.awaitedSet(ts); len(aw) > 0 { // a ticket someone waits on goes first like a focused one, and shows so
		for _, id := range st.ForFocus {
			aw[id] = true
		}
		st.ForFocus = sortedKeys(aw)
	}
	idx := byID(ts)
	sortTickets(ts)
	waits := map[string]waitEdge{}
	for _, w := range r.waiting() {
		if _, ok := waits[w.Who]; !ok && w.On != "" {
			waits[w.Who] = w
		}
	}
	hs := r.holdersOf(ts)
	locks := r.locks(hs.live)
	sums := r.summaries()
	areas := loadConfig(r.Main).Areas // read each time: the daemon keeps a repository open for days
	wins := r.windows()
	away := r.partView()
	st.Agents = append(st.Agents, away.agents...)
	for _, t := range ts {
		bt := boardTicket{ID: t.ID, Title: t.Title, Milestone: t.Milestone, Epic: t.Epic, Labels: t.Labels, Areas: areasOf(t, areas), Type: t.Type, State: shown(t, idx),
			Priority: prio(t), Deps: t.Deps, Cost: t.Cost, LandedAt: t.LandedAt, Updated: t.Updated, Bounces: t.Bounces,
			Bounce: t.Bounce, Watch: bool(t.Watch), HoldWhy: t.HoldReason, Results: t.Results, FailRuns: len(checkFails(t)), Model: t.Model, Effort: t.EffortLevel, Attempts: t.Attempts}
		if bt.State == Building {
			h := r.heard(t.ID)
			bt.Heard, bt.Stale, bt.Cut = ago(h), h >= r.stale(), r.startCut(t.ID)
		}
		if a, ok := byTicket[t.ID]; ok {
			bt.Agent, bt.Context, bt.Tool, bt.Doing, bt.Cmd, bt.DoingAt, bt.DoingFrom, bt.CPU, bt.Mem, bt.Net, bt.CtxS, bt.TokS = a.Name, a.Context, a.Tool, a.Doing, a.Cmd, a.DoingAt, a.Since, a.CPU, a.Mem, a.Net, a.CtxS, a.TokS
		}
		bt.Agents, bt.Runs, bt.Tokens = worked[t.ID], runs[t.ID], tokens[t.ID]
		if t.State == Away {
			away.show(&bt, t)
		}
		bt.MaxContext = t.MaxContext.Tokens()
		if lim := r.Cfg.limits(t, wins[models[t.ID]]); lim.Max != r.Cfg.MaxContext || lim.Tokens != r.Cfg.TokenWarn || lim.Asked > 0 {
			bt.CtxMax, bt.CtxStop, bt.TokWarn, bt.CtxAsked = lim.Max, lim.Stop, lim.Tokens, lim.Asked
			if lim.Asked > 0 {
				bt.CtxWindow = lim.Window
			}
		}
		if t.State != Landed && t.State != Cancelled {
			bt.Summary = sums[summaryKey(t)]
		}
		bt.Started = t.Started
		bt.Dates = boardDates(t)
		if w, ok := waits[t.ID]; ok {
			bt.Waiting, bt.WaitSince = w.Cond+" ("+w.On+")", w.Since
		}
		if bt.State == "ready" {
			bt.FilesOf = r.filesBusy(t, hs, locks)
		}
		if v, ok := t.Extra["size"]; ok {
			json.Unmarshal(v, &bt.Size)
		}
		st.Cost += t.Cost
		st.Tickets = append(st.Tickets, bt)
	}
	st.Parts = away.parts
	st.Pace, st.PaceN = pace(ts)
	st.Epics = r.epics(ts)
	for _, q := range r.questions() {
		if q.Answer == "" {
			st.Questions = append(st.Questions, q)
		}
	}
	if b, err := os.ReadFile(r.p("events.log")); err == nil {
		l := lines(string(b))
		st.Events = l[max(0, len(l)-40):]
	}
	return st
}

// pace is the median minutes from claim to landing over the last 40 landed tickets that have both times.
func pace(ts []*Ticket) (float64, int) {
	var ds []float64
	var recent []*Ticket
	for _, t := range ts {
		if t.State == Landed && !t.Started.IsZero() && t.LandedAt.After(t.Started) {
			recent = append(recent, t)
		}
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].LandedAt.After(recent[j].LandedAt) })
	for _, t := range recent[:min(40, len(recent))] {
		if d := t.LandedAt.Sub(t.Started).Minutes(); d >= 1 && d <= 12*60 {
			ds = append(ds, d)
		}
	}
	if len(ds) == 0 {
		return 0, 0
	}
	sort.Float64s(ds)
	return ds[len(ds)/2], len(ds)
}

// boardAct is one button on the board: hold "why", release, cancel, reopen, watch, focus, priority N, accept,
// bounce "why", or msg "text" to whoever builds the ticket.
// The board edits a ticket with ticket set, as the owner, and one rule on top (decision 0035). How a ticket is filed
// takes effect at once in any state. What its builder works from is fixed once it has started: a running builder
// read it when it began and would not see a change, a reviewer checks the work against it as it was built, and
// finished work is history. Each refusal says what to do instead.
var (
	editAnytime     = map[string]bool{"title": true, "priority": true, "milestone": true, "epic": true, "type": true, "labels": true, "max_context": true}
	editBeforeStart = map[string]bool{"brief": true, "scope": true, "read": true, "deps": true, "model": true, "effort_level": true}
)

func (r *Repo) boardEdit(id string, set map[string]string) (string, int) {
	t, err := r.load(id)
	if err != nil {
		return err.Error(), 1
	}
	locked := map[string]string{
		Building:  "is being built: its builder works from the ticket as it was when it started. Put it on hold (its builder saves and stops), change it, then release it; or message the builder",
		InReview:  "is in review: its reviewer checks the work against the ticket as it was built. Bounce it with what is missing instead",
		Landed:    "has landed: write a new ticket for more work",
		Cancelled: "is cancelled: reopen it to change what it asks",
	}[t.State]
	keys := slices.Sorted(maps.Keys(set))
	var kvs []string
	for _, k := range keys {
		v := set[k]
		p := strings.Split(k, ".")
		plan := editBeforeStart[k] || len(p) == 3 && p[0] == "accept" && (p[2] == "run" || p[2] == "text")
		switch {
		case !editAnytime[k] && !plan:
			return "REFUSED " + k + " is not changed from the board", 2
		case plan && locked != "":
			return "REFUSED " + k + ": " + id + " " + locked, 2
		case k == "title" && strings.TrimSpace(v) == "":
			return "a ticket needs its title", 2
		case k == "priority" && v != "1" && v != "2" && v != "3":
			return "priority is 1, 2 or 3", 2
		}
		kvs = append(kvs, k+"="+v)
	}
	if len(kvs) == 0 {
		return "UNCHANGED " + id, 0
	}
	own := *r // the cached repository serves other requests: this one acts as the owner
	own.By = "owner"
	var buf strings.Builder
	code := ticketSet(&Env{Out: &buf, Cwd: r.Main, As: "human"}, &own, append([]string{id}, kvs...))
	return strings.TrimSpace(buf.String()), code
}

func (r *Repo) boardAct(id, act, text string) (string, int) {
	own := *r // the cached repository serves other requests: this one acts as the owner
	own.By, r = "owner", &own
	var buf strings.Builder
	e := &Env{Out: &buf, Cwd: r.Main, As: "human"}
	code := 2
	switch act {
	case "hold":
		code = ticketSet(e, r, []string{id, "state=hold", "reason=" + text})
	case "release", "reopen":
		code = ticketSet(e, r, []string{id, "state=open"})
	case "cancel":
		code = ticketSet(e, r, []string{id, "state=cancelled"})
	case "watch", "unwatch":
		code = ticketSet(e, r, []string{id, "watch=" + strconv.FormatBool(act == "watch")})
	case "focus": // a focus on this one ticket
		code = cmdFocus(e, r, "human", []string{"id:" + id})
	case "unfocus":
		code = cmdFocus(e, r, "human", []string{"off", "id:" + id})
	case "priority":
		if n, err := strconv.Atoi(text); err != nil || n < 1 || n > 3 {
			return "priority is 1, 2 or 3", 2
		}
		code = ticketSet(e, r, []string{id, "priority=" + text})
	case "accept":
		code = cmdReview(e, r, []string{id, "accept"})
	case "bounce":
		if text == "" {
			return "a bounce needs what is missing", 2
		}
		code = cmdReview(e, r, []string{id, "bounce", text})
	case "msg":
		if text == "" {
			return "a message needs its text", 2
		}
		t, err := r.load(id)
		if err != nil {
			return err.Error(), 1
		}
		if t.State == InReview { // nobody builds it now: its reviewer reads this
			if code = cmdMsg(e, r, "human", []string{"reviewer", "about " + id + ": " + text}); code == 0 {
				r.dateMsg(id, "human", "to its reviewer: "+text)
			}
		} else {
			code = cmdMsg(e, r, "human", []string{id, text})
		}
	default:
		return "unknown action " + act, 2
	}
	return strings.TrimSpace(buf.String()), code
}

// boardDates are a ticket's dates for its card's timeline; a ticket not saved since dates began shows those its
// times give. Notes are cut: the full ones are in the ticket's file.
func boardDates(t *Ticket) [][]any {
	d := t.Dates
	if len(d) == 0 {
		d = seedDates(t)
	}
	out := make([][]any, 0, len(d))
	for _, x := range d {
		e := []any{x.At.Unix(), x.What, oneLine(x.Note, 140), x.By}
		if x.Link != nil {
			e = append(e, x.Link)
		}
		out = append(out, e)
	}
	return out
}

// checkFails are the ticket's failed check runs, newest first. A ticket whose checks failed before runs were kept
// has its latest results as one run, with what its logs still hold.
func checkFails(t *Ticket) []CheckRun {
	out := slices.Clone(t.CheckFails)
	if len(out) == 0 {
		var failed []Result
		for _, x := range t.Results {
			if !x.Pass {
				failed = append(failed, Result{ID: x.ID, Exit: x.Exit, Secs: x.Secs, Log: x.Log})
			}
		}
		if len(failed) > 0 {
			out = []CheckRun{{At: t.Updated, Commit: t.ResultsFor, Failed: failed}}
		}
	}
	slices.Reverse(out)
	return out
}
