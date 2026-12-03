package app

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The token log (decision 0064): tokens.csv in the state directory, to find later which work was expensive. Each
// time the daemon reads the Claude plan's usage (quota.go, every quotaEvery) it writes one row for each of the
// repository's running agents: the time, the plan's numbers, how many agents run and which tickets are building,
// and the run as it then is (its tokens, turns, context and minutes so far) with what its ticket is. A run that
// ends gets one last row, written as it ends, with how it ended. So a ticket's five builders are five runs, each
// with its rows, and each run's last row is its total.
//
// The columns of a reading (week_pct to building_ids) are empty on a run's last row, and the plan's two are empty
// when the plan was not read (no login, a failed read). The ticket's columns are the ticket as it is when the row
// is written. Whoever creates the file writes a row for every run that ended before it, from the agents' records.
var tokenHeader = []string{"time", "state", "ticket", "role", "agent", "run", "model", "started", "minutes", "tokens", "turns",
	"context", "cost_usd", "result", "note", "week_pct", "session_pct", "agents", "building", "building_ids",
	"title", "epic", "type", "labels", "effort", "weight", "ticket_state", "bounces"}

// tokenAgent is where a row names its run: --runs keeps each run's last row.
const tokenAgent = 4

// logTokens writes every repository's rows for the reading of the plan's usage just taken.
func logTokens(now time.Time) {
	week, session := "", ""
	if q := quotaView(); q != nil && q.Err == "" {
		pct := func(w *quotaWindow) string {
			if w == nil {
				return ""
			}
			return strconv.FormatFloat(w.Used, 'f', -1, 64)
		}
		week, session = pct(q.Week), pct(q.Session)
	}
	for dir := range registeredRepos() {
		if r, err := openRepoQuiet(dir); err == nil {
			r.tokenReading(now, week, session)
		}
	}
}

// tokenReading writes a row for each of the repository's running agents. A repository that never ran an agent has
// no log.
func (r *Repo) tokenReading(now time.Time, week, session string) {
	all := r.allAgents()
	if len(all) == 0 {
		return
	}
	var live []Agent
	for _, a := range all {
		if a.live() {
			live = append(live, a)
		}
	}
	var building []string
	for _, t := range r.all() {
		if t.State == Building {
			building = append(building, t.ID)
		}
	}
	r.tokenLog(now, all, live, []string{week, session, strconv.Itoa(len(live)), strconv.Itoa(len(building)), strings.Join(building, " ")})
}

// tokenEnded writes the last row of a run that has ended and is recorded so.
func (r *Repo) tokenEnded(a *Agent) {
	r.tokenLog(a.Ended, r.allAgents(), []Agent{*a}, nil)
}

// tokenLog appends a row for each of runs, with the reading's columns when it is one. all is every agent the
// repository has recorded, oldest first. The rows are one write to a file opened for appending, so a reading and
// an ending run do not interleave.
func (r *Repo) tokenLog(now time.Time, all, runs []Agent, reading []string) {
	path := r.p("tokens.csv")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, 0o644)
	fresh := err == nil
	if errors.Is(err, fs.ErrExist) {
		f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	}
	if err != nil {
		return
	}
	defer f.Close()
	nth, n := map[string]int{}, map[string]int{} // which run of its role on its ticket each agent is
	for _, a := range all {
		if id := cmp.Or(a.Ticket, a.About); id != "" {
			n[a.Role+" "+id]++
			nth[a.Name] = n[a.Role+" "+id]
		}
	}
	num := func(v int) string {
		if v == 0 {
			return ""
		}
		return strconv.Itoa(v)
	}
	tickets := map[string]*Ticket{}
	row := func(a Agent, reading []string) []string {
		at, state, result, cost := now, "running", "", ""
		if !a.Ended.IsZero() {
			at, state, result = a.Ended, "ended", fmt.Sprintf("exit %d", a.Exit)
			if a.Stopped {
				result += ", stopped by swairm"
			}
		}
		if a.Cost > 0 {
			cost = strconv.FormatFloat(a.Cost, 'f', 4, 64)
		}
		id := cmp.Or(a.Ticket, a.About)
		t, ok := tickets[id]
		if !ok && r.ticketOf(id) != "" {
			t, _ = r.load(id)
		}
		if tickets[id] = t; t == nil {
			t = &Ticket{}
		}
		if reading == nil {
			reading = make([]string, 5)
		}
		out := []string{at.Format(time.RFC3339), state, id, a.Role, a.Name, num(nth[a.Name]), a.Model, a.Started.Format(time.RFC3339),
			strconv.FormatFloat(max(0, at.Sub(a.Started).Minutes()), 'f', 1, 64), num(a.Tokens), num(a.Turns), num(a.Context), cost,
			result, oneLine(a.Result, 200)}
		out = append(out, reading...)
		return append(out, oneLine(t.Title, 80), t.Epic, t.Type, strings.Join(t.Labels, " "), string(t.Effort), t.Weight, t.State, num(t.Bounces))
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	if fresh {
		w.Write(tokenHeader)
		var ended []Agent
		for _, a := range all {
			if !a.Ended.IsZero() {
				ended = append(ended, a)
			}
		}
		sort.SliceStable(ended, func(i, j int) bool { return ended[i].Ended.Before(ended[j].Ended) })
		for _, a := range ended {
			w.Write(row(a, nil))
		}
	}
	for _, a := range runs {
		if fresh && !a.Ended.IsZero() {
			continue // among the ended runs just written
		}
		w.Write(row(a, reading))
	}
	w.Flush()
	f.Write(b.Bytes())
}

// cmdTokens prints the token log as CSV, with each row's repository first: this repository's, or with --all every
// repository's on the machine. --since 30m|12h|7d keeps the rows of that time; --runs keeps each run's last row,
// one row per run.
func cmdTokens(e *Env, args []string) int {
	all, since, runs, ok := logFlags(args, "--runs")
	if !ok {
		return e.usage("tokens [--since 12h|7d] [--all] [--runs]   (CSV: each agent run at each reading of the plan's usage and as it ended; --runs: one row per run)")
	}
	rows, err := logRows(e, "tokens.csv", 0, all, since)
	if err != nil {
		return e.fail(err)
	}
	if runs {
		last := map[string]int{}
		key := func(x []string) string { return x[0] + "/" + x[min(1+tokenAgent, len(x)-1)] }
		for i, x := range rows {
			last[key(x)] = i
		}
		kept := rows[:0]
		for i, x := range rows {
			if last[key(x)] == i {
				kept = append(kept, x)
			}
		}
		rows = kept
	}
	printLog(e, tokenHeader, rows)
	return 0
}
