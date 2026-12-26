package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The board at home of a part that another machine builds (decision 0097): its tickets as they are there, the
// agents that run there, how the part is, and what is asked about one of them answered by that machine.

// boardPart is one part of the project on the board. Line and Base are nil when they cannot be told.
type boardPart struct {
	Repo  string         `json:"repo,omitempty"` // under All, whose part it is
	On    string         `json:"on"`
	State string         `json:"state"`
	Since time.Time      `json:"since,omitzero"`
	N     int            `json:"n"`
	Count map[string]int `json:"count,omitempty"` // its tickets by their state there; Away: not seen there yet
	Line  *int           `json:"line,omitempty"`  // commits on its line that the base does not have
	Base  *int           `json:"base,omitempty"`  // and commits on the base that its line does not have
	Seen  time.Time      `json:"seen,omitzero"`   // when its machine last answered
	Err   string         `json:"err,omitempty"`   // why it does not answer now
	Idle  time.Time      `json:"idle,omitzero"`
	Merge string         `json:"merge,omitempty"` // its merge ticket, once it is home
}

// machinePart is a part in the header's entry of the machine that builds it.
type machinePart struct {
	Project string    `json:"project"`
	State   string    `json:"state"`
	N       int       `json:"n"`
	Merge   string    `json:"merge,omitempty"`
	Seen    time.Time `json:"seen,omitzero"`
	Err     string    `json:"err,omitempty"`
}

// partsOn are the parts of this machine's projects that the machine builds, by project.
func partsOn(machine string) []machinePart {
	var out []machinePart
	for _, r := range withParts() {
		if p, ok := r.part(machine); ok {
			out = append(out, machinePart{Project: r.Name(), State: p.State, N: len(p.Tickets), Merge: p.Merge, Seen: p.Seen, Err: p.Err})
		}
	}
	slices.SortFunc(out, func(a, b machinePart) int { return strings.Compare(a.Project, b.Project) })
	return out
}

// withParts are the registered projects that have parts.
func withParts() []*Repo {
	var out []*Repo
	for dir, n := range registeredRepos() {
		if !fileExists(filepath.Join(dir, ".git", "swarm", "parts.json")) {
			continue
		}
		if r, _, err := repoByName(n); err == nil && len(r.parts()) > 0 {
			out = append(out, r)
		}
	}
	return out
}

// agentThere is the name the board gives an agent on another machine: agents are numbered on each machine, so one
// here can have the same name.
func agentThere(name, machine string) string { return name + "@" + machine }

// partView is the project's parts while a board state is built.
type partView struct {
	parts  []boardPart
	agents []boardAgent
	stale  time.Duration
}

func (r *Repo) partView() *partView {
	v := &partView{stale: r.stale()}
	for _, p := range r.parts() {
		bp := boardPart{On: p.On, State: p.State, Since: p.Since, N: len(p.Tickets), Count: map[string]int{},
			Seen: p.Seen, Err: p.Err, Idle: p.Idle, Merge: p.Merge}
		if tip := cmp.Or(p.Tip, p.Fork); tip != "" {
			base, line, ok := strings.Cut(mustGit(r.Main, "rev-list", "--left-right", "--count", "refs/heads/"+r.Cfg.Base+"..."+tip), "\t")
			b, berr := strconv.Atoi(base)
			l, lerr := strconv.Atoi(line)
			if ok && berr == nil && lerr == nil {
				bp.Base, bp.Line = &b, &l
			}
		}
		v.parts = append(v.parts, bp)
		if p.State != partOut {
			continue
		}
		var as []Agent
		_ = readJSON(r.partAgents(p.On), &as)
		for _, a := range as {
			a.Name, a.Log = agentThere(a.Name, p.On), "" // the log is a path on that machine
			v.agents = append(v.agents, boardAgent{Agent: a, On: p.On})
		}
	}
	return v
}

// show makes bt the card of a ticket another machine builds: its state there beside the one here, and the agent on
// it there. It is not landed here, whatever it is there. How long its builder has been quiet is told as of the last
// answer, so a machine that is off does not make every builder look stuck.
func (v *partView) show(bt *boardTicket, t *Ticket) {
	bt.On, bt.LandedAt = t.On, time.Time{}
	if t.There != nil {
		bt.There = cmp.Or(t.There.Shown, t.There.State)
	}
	now, off := time.Now(), false
	if i := slices.IndexFunc(v.parts, func(p boardPart) bool { return p.On == t.On }); i >= 0 {
		p := &v.parts[i]
		p.Count[cmp.Or(bt.There, Away)]++
		if off = p.Err != ""; off {
			now = p.Seen
		}
	}
	if bt.There == Building && !t.There.Heard.IsZero() {
		h := max(0, now.Sub(t.There.Heard))
		bt.Heard, bt.Stale = ago(h), !off && h >= v.stale
	}
	for _, a := range v.agents {
		if a.On != t.On || a.Ticket != t.ID {
			continue
		}
		bt.Agent, bt.Context, bt.CPU, bt.Mem, bt.Net, bt.CtxS, bt.TokS = a.Name, a.Context, a.CPU, a.Mem, a.Net, a.CtxS, a.TokS
		bt.Agents = append(slices.Clone(bt.Agents), a.Name)
		bt.Runs = append(slices.Clone(bt.Runs), agentRun{Name: a.Name, Started: a.Started, Context: a.Context, Tokens: a.Tokens, How: "live"})
		bt.Tokens += a.Tokens
	}
}

// ---- requests ----

// partAsk is a board request about a ticket or an agent of a part that is not built here.
type partAsk struct {
	r        *Repo
	on       string // the machine that has it
	key, val string // the request's key that names it, and its name there
}

// partTarget is the machine a board request goes to when the ticket or agent it names is on another one. get reads
// the request's keys. A ticket is that machine's while the part is out, an agent that ran there for good.
func partTarget(path string, get func(string) string) (partAsk, bool) {
	a := partAsk{key: "id"}
	switch path {
	case "/api/ticket", "/api/ticket/act", "/api/ticket/edit":
	case "/api/agent", "/api/agent/log", "/api/agent/image", "/api/agent/check-log":
		a.key = "name"
	default:
		return a, false
	}
	r, name, err := boardTarget(get("repo"), get(a.key))
	if err != nil {
		return a, false
	}
	a.r, a.val = r, name
	if a.key == "id" {
		a.on = r.ticketOn(name)
		return a, a.on != ""
	}
	i := strings.LastIndex(name, "@")
	if i < 0 {
		return a, false
	}
	a.val, a.on = name[:i], name[i+1:]
	_, ok := r.part(a.on)
	return a, ok
}

// refreshPart takes the part's tickets as they are on its machine now, after something was done to one there: the
// board shows it at once. What it cannot get, the next round of followParts brings.
func (r *Repo) refreshPart(machine string) {
	m, ok := r.part(machine)
	p, paired := peers()[machine]
	if !ok || !paired || m.State != partOut {
		return
	}
	ask := pullAsk{Project: r.Name(), After: m.After}
	if !m.At.IsZero() {
		ask.Since = m.At.Add(-partOverlap)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var got pullReply
	if p.call(ctx, "/pull", ask, &got) == nil && !got.At.IsZero() {
		now := time.Now()
		_ = r.takeThere(m, got.Tickets, now, now.Sub(got.At))
	}
}

// servePart answers a request about something of a part with what its machine's board says. While that machine does
// not answer, a ticket's sheet is the copy here, and everything else says so.
func servePart(w http.ResponseWriter, req *http.Request, next http.Handler, a partAsk, q url.Values, body []byte) {
	sheet := req.URL.Path == "/api/ticket"
	ctx := req.Context()
	if sheet {
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		ctx = c
	}
	var send io.Reader
	if req.Method == http.MethodPost {
		send = bytes.NewReader(body)
	}
	var resp *http.Response
	p, ok := peers()[a.on]
	err := fmt.Errorf("it is not paired with this machine any more")
	if ok {
		resp, err = p.do(ctx, req.Method, "/board"+req.URL.Path+"?"+q.Encode(), send, req.Header.Get("Content-Type"))
	}
	if err == nil {
		defer resp.Body.Close()
	}
	switch {
	case sheet && (err != nil || resp.StatusCode != http.StatusOK):
		next.ServeHTTP(w, req)
		return
	case err != nil:
		http.Error(w, fmt.Sprintf("%s, which has %s, does not answer: %v", a.on, a.val, err), http.StatusBadGateway)
		return
	}
	if req.Method == http.MethodPost {
		a.r.refreshPart(a.on)
		forget(a.r)
	}
	passOn(w, resp)
}

// homing are the parts being brought home from the board: "project machine".
var homing sync.Map

// partRoutes is the header's Bring home: swairm send here <machine>, as the owner. It runs on when the page is
// closed, and what it prints is the reply.
func partRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/machine/home", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo    string `json:"repo"`
			Machine string `json:"machine"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Repo == "" || in.Machine == "" {
			http.Error(w, "repo and machine are required", http.StatusBadRequest)
			return
		}
		r, _, err := repoByName(in.Repo)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if r.outOn(in.Machine) == "" {
			http.Error(w, in.Machine+" builds no part of "+in.Repo, http.StatusConflict)
			return
		}
		key := in.Repo + " " + in.Machine
		if _, busy := homing.LoadOrStore(key, true); busy {
			http.Error(w, "the part of "+in.Repo+" on "+in.Machine+" is on its way home already", http.StatusConflict)
			return
		}
		defer homing.Delete(key)
		ctx, cancel := context.WithTimeout(context.Background(), runFor)
		defer cancel()
		c := exec.CommandContext(ctx, selfPath(), "send", "here", in.Machine)
		c.Dir, c.Env, c.WaitDelay = r.Main, append(daemonEnv(), "SWAIRM_AS=human"), 5*time.Second
		b, err := c.CombinedOutput()
		forget(r)
		out := strings.TrimSpace(string(b))
		if err != nil {
			http.Error(w, cmp.Or(out, err.Error()), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
}
