package app

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

// The board's "All projects" entry: one board over every registered repository. Its tickets, agents and epics
// carry their repository's name ("repo/id"), so a click on one reaches the right repository, and lanes set on it
// go to every repository.

const allRepos = "*"

// boardTarget is the repository a board request means and the ticket or agent name inside it: under All, the
// key is "repo/name".
func boardTarget(repo, key string) (*Repo, string, error) {
	if repo == allRepos {
		repo, key, _ = strings.Cut(key, "/")
	}
	r, _, err := repoByName(repo)
	return r, key, err
}

// forget drops a repository's cached board state, and All's, after a change made on the board.
func forget(r *Repo) {
	stateCache.Delete(r.Main)
	stateCache.Delete(allRepos)
}

type stateEntry struct {
	mu       sync.Mutex
	st       boardState
	body     []byte
	at       time.Time
	building bool
}

func (c *stateEntry) set(st boardState) {
	c.st, c.at = st, time.Now()
	c.body, _ = json.Marshal(st)
}

// cachedState is the board state under key, built by build. The first ask waits for a build; later ones get the
// last state built while, past stateTTL, the next one is made in the background.
func cachedState(key string, build func() boardState) (boardState, []byte) {
	v, _ := stateCache.LoadOrStore(key, &stateEntry{})
	c := v.(*stateEntry)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.body == nil { // first ask, or a change made on the board
		c.set(build())
		return c.st, c.body
	}
	if time.Since(c.at) >= stateTTL && !c.building {
		c.building = true
		go func() {
			st := build()
			c.mu.Lock()
			c.set(st)
			c.building = false
			c.mu.Unlock()
		}()
	}
	return c.st, c.body
}

func (r *Repo) cachedBoard(names []string) (boardState, []byte) {
	return cachedState(r.Main, func() boardState {
		if a, ok := r.away(); ok { // built on another machine: that machine's state of it (away.go)
			return r.awayBoard(a, names)
		}
		st := r.boardState()
		st.Repos = names
		return st
	})
}

// allBoard merges every repository's state into one.
func allBoard(names []string) []byte {
	_, b := cachedState(allRepos, func() boardState {
		st := boardState{Repo: allRepos, Repos: names, Base: "base", Machine: machineNow(), Machines: boardMachines(), RC: rcBoard(), Now: time.Now()}
		var events []string
		paceSum := 0.0
		for _, n := range names {
			r, _, err := repoByName(n)
			if err != nil {
				continue
			}
			s, _ := r.cachedBoard(names)
			mergeInto(&st, s, n, &events, &paceSum)
		}
		if st.PaceN > 0 {
			st.Pace = paceSum / float64(st.PaceN)
		}
		sort.Slice(st.Recent, func(i, j int) bool { return st.Recent[i].Ended.After(st.Recent[j].Ended) })
		st.Recent = st.Recent[:min(8, len(st.Recent))]
		sort.Strings(events) // RFC 3339 times first: oldest first, as one repository's
		st.Events = events[max(0, len(events)-40):]
		return st
	})
	return b
}

func mergeInto(st *boardState, s boardState, n string, events *[]string, paceSum *float64) {
	p := func(id string) string {
		if id == "" {
			return ""
		}
		return n + "/" + id
	}
	ps := func(ids []string) []string {
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = p(id)
		}
		return out
	}
	st.Of++
	if s.Conduct {
		st.Conduct, st.Lanes, st.On = true, max(st.Lanes, s.Lanes), st.On+1
	}
	if s.GateOn && s.GateMode != nil { // the projects' common gate mode, or "mixed"
		switch m := *s.GateMode; {
		case !st.GateOn:
			st.GateOn, st.GateMode, st.GateWhen = true, &m, s.GateWhen
		case st.GateWhen != s.GateWhen:
			st.GateMode = &GateMode{Mode: "mixed", At: defaultGateAt, Load: defaultGateLoad, Every: defaultGateEvery}
			st.GateWhen = "differs by project"
		}
	}
	st.MaxCtx, st.StopCtx, st.TokWarn = max(st.MaxCtx, s.MaxCtx), max(st.StopCtx, s.StopCtx), max(st.TokWarn, s.TokWarn)
	st.Cost += s.Cost
	st.PaceN += s.PaceN
	*paceSum += s.Pace * float64(s.PaceN)
	for _, a := range s.Agents {
		a.Name, a.Ticket = p(a.Name), p(a.Ticket)
		st.Agents = append(st.Agents, a)
	}
	for _, a := range s.Recent {
		a.Name, a.Ticket = p(a.Name), p(a.Ticket)
		st.Recent = append(st.Recent, a)
	}
	for _, f := range s.Focus {
		f.Repo = n
		st.Focus = append(st.Focus, f)
	}
	st.ForFocus = append(st.ForFocus, ps(s.ForFocus)...)
	st.NextUp = append(st.NextUp, ps(s.NextUp)...)
	for _, t := range s.Tickets {
		t.ID, t.Deps, t.Epic, t.FilesOf, t.Agent, t.Agents = p(t.ID), ps(t.Deps), p(t.Epic), p(t.FilesOf), p(t.Agent), ps(t.Agents)
		t.Milestone = strings.TrimSuffix(n+" · "+t.Milestone, " · ")
		runs := make([]agentRun, len(t.Runs))
		for i, run := range t.Runs {
			run.Name = p(run.Name)
			runs[i] = run
		}
		t.Runs = runs
		st.Tickets = append(st.Tickets, t)
	}
	for _, x := range s.Parts {
		x.Repo, x.Merge = n, p(x.Merge)
		st.Parts = append(st.Parts, x)
	}
	for _, e := range s.Epics {
		e.ID = p(e.ID)
		st.Epics = append(st.Epics, e)
	}
	for _, q := range s.Questions {
		q.Repo = n
		st.Questions = append(st.Questions, q)
	}
	for _, l := range s.Events {
		at, text, _ := strings.Cut(l, " ")
		*events = append(*events, at+" "+n+" · "+text)
	}
	for _, f := range s.Health { // a finding keeps its id: Repo says whose it is
		f.Repo = n
		st.Health = append(st.Health, f)
	}
	if !s.HealthRan.IsZero() && (st.HealthRan.IsZero() || s.HealthRan.Before(st.HealthRan)) {
		st.HealthRan = s.HealthRan // the oldest run: every project was checked since
	}
	for _, j := range s.Jobs { // a job keeps its own name and owner: Repo says whose they are
		j.Repo = n
		st.Jobs = append(st.Jobs, j)
	}
}

// project is one repository's line in the board's project menu.
type project struct {
	Name      string   `json:"name"`
	Conduct   bool     `json:"conduct"`
	Lanes     int      `json:"lanes"`
	Building  int      `json:"building"`
	Review    int      `json:"review"`
	Ready     int      `json:"ready"`
	Landed    int      `json:"landed"`
	Total     int      `json:"total"`
	Questions int      `json:"questions"`
	Gate      string   `json:"gate,omitempty"`
	Machine   string   `json:"machine,omitempty"` // the machine that builds it, when it is not this one
	Parts     []string `json:"parts,omitempty"`   // the machines that build a part of it
}

func projects(names []string) []project {
	var out []project
	for _, n := range names {
		r, _, err := repoByName(n)
		if err != nil {
			continue
		}
		s, _ := r.cachedBoard(names)
		pr := project{Name: n, Conduct: s.Conduct, Lanes: s.Lanes, Total: len(s.Tickets), Questions: len(s.Questions), Machine: s.Away}
		if s.GateOn {
			pr.Gate = s.Gate.State
		}
		for _, t := range s.Tickets {
			state := t.State
			if state == Away && t.There != Landed { // landed there waits for its merge: it counts in the total only
				state = t.There
			}
			switch state {
			case Building:
				pr.Building++
			case InReview:
				pr.Review++
			case "ready":
				pr.Ready++
			case Landed:
				pr.Landed++
			}
		}
		for _, p := range s.Parts {
			if p.State != partHome {
				pr.Parts = append(pr.Parts, p.On)
			}
		}
		out = append(out, pr)
	}
	return out
}
