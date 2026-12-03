package app

import (
	"bytes"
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

// The activity log (decision 0057): activity.csv in the state directory, one row for each thing that took time,
// written as it ends, so a person or a model can read later where a project's time went. A row is a span (start,
// end, seconds) of one kind:
//
//	agent     an agent's run: role, exit, tokens, cost, its last result line
//	job       a job's command, from when it ran to when it ended
//	slot      a job waiting for a heavy slot before it ran
//	wait      one swairm wait call: what it waited for; ended (something came) or timeout
//	check     one acceptance command of a ticket's checks run: pass or its exit
//	state     a ticket's time in one state: what (the state: open is ready) and result (the state it went to)
//	question  a question from when it was asked to its first answer
//	gate      a run of the full gate: green or red
//	reset     a spare worktree's worktree_reset
//	event     a line of the events log, at its time (no length)
var activityHeader = []string{"start", "end", "seconds", "kind", "ticket", "who", "what", "result", "tokens", "cost_usd", "note"}

type span struct {
	Start, End                            time.Time
	Kind, Ticket, Who, What, Result, Note string
	Tokens                                int
	Cost                                  float64
}

// activity appends one row. A row is one write to a file opened for appending, so writers in other processes do
// not interleave; the header is written by whoever creates the file.
func (r *Repo) activity(s span) {
	if s.End.IsZero() {
		s.End = time.Now()
	}
	if s.Start.IsZero() || s.Start.After(s.End) {
		s.Start = s.End
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	path := r.p("activity.csv")
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
		w.Write(activityHeader)
		w.Flush()
		f.Write(b.Bytes())
		f.Close()
		b.Reset()
	} else if !errors.Is(err, fs.ErrExist) {
		return
	}
	num := func(n float64, prec int) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatFloat(n, 'f', prec, 64)
	}
	w.Write([]string{s.Start.Format(time.RFC3339), s.End.Format(time.RFC3339), strconv.FormatFloat(s.End.Sub(s.Start).Seconds(), 'f', 1, 64),
		s.Kind, s.Ticket, s.Who, oneLine(s.What, 200), oneLine(s.Result, 200), num(float64(s.Tokens), 0), num(s.Cost, 4), oneLine(s.Note, 500)})
	w.Flush()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.Write(b.Bytes())
	f.Close()
}

// ticketOf is id when it names a ticket of this repository, else "": rows name a ticket only when there is one.
func (r *Repo) ticketOf(id string) string {
	if id != "" && idRe.MatchString(id) && r.ticketExists(id) {
		return id
	}
	return ""
}

// eventSpan is an events log line as a row: its first word is what happened, a ticket named second is its ticket.
func (r *Repo) eventSpan(line string) {
	what, rest, _ := strings.Cut(line, " ")
	second, _, _ := strings.Cut(rest, " ")
	r.activity(span{Kind: "event", What: what, Ticket: r.ticketOf(second), Note: rest})
}

// stateEntries are the dates that put a ticket in a state (datesAfter, seedDates).
var stateEntries = map[string]bool{"created": true, "started": true, "review": true, "landed": true, "hold": true,
	"cancelled": true, "bounced": true, "released": true, "reopened": true}

// stateSpan is the row for a ticket leaving a state: from when it entered it (its last state date) to now.
func (r *Repo) stateSpan(prev, t *Ticket, now time.Time) {
	from, dates := prev.Created, prev.Dates
	if len(dates) == 0 {
		dates = seedDates(prev)
	}
	for i := len(dates) - 1; i >= 0; i-- {
		if stateEntries[dates[i].What] {
			from = dates[i].At
			break
		}
	}
	note := ""
	if n := len(t.Dates); n > 0 && stateEntries[t.Dates[n-1].What] {
		note = t.Dates[n-1].Note
	}
	r.activity(span{Start: from, End: now, Kind: "state", Ticket: t.ID, Who: r.by(), What: prev.State, Result: t.State, Note: note})
}

// cmdActivity prints the activity log as CSV, with each row's repository first: this repository's, or with --all
// every repository on the machine. --since 30m|12h|7d keeps the rows that ended in that time.
func cmdActivity(e *Env, args []string) int {
	all, since, _, ok := logFlags(args, "")
	if !ok {
		return e.usage("activity [--since 12h|7d] [--all]   (CSV: one row per agent run, job, wait, check, ticket state, question)")
	}
	rows, err := logRows(e, "activity.csv", 1, all, since)
	if err != nil {
		return e.fail(err)
	}
	printLog(e, activityHeader, rows)
	return 0
}

// logFlags reads what a command that prints a log takes: --since 30m|12h|7d, --all, and own, a switch of its own
// ("" for none). ok is false for anything else.
func logFlags(args []string, own string) (all bool, since time.Time, on, ok bool) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--all":
			all = true
		case own != "" && args[i] == own:
			on = true
		case args[i] == "--since" && i+1 < len(args):
			d, err := parseSince(args[i+1])
			if err != nil {
				return
			}
			since = time.Now().Add(-d)
			i++
		default:
			return
		}
	}
	return all, since, on, true
}

// logRows reads the CSV log named file in the state directory of this repository, or with all of every repository
// on the machine: the rows whose time, in column at, is since or later, oldest first, each with its repository's
// name before its own columns.
func logRows(e *Env, file string, at int, all bool, since time.Time) ([][]string, error) {
	repos := map[string]string{}
	if all {
		repos = registeredRepos()
	} else {
		r, err := openRepo(e.Cwd)
		if err != nil {
			return nil, err
		}
		repos[r.Main] = r.Name()
	}
	type row struct {
		at   string
		cols []string
	}
	var rows []row
	for dir, name := range repos {
		r, err := openRepoQuiet(dir)
		if err != nil {
			continue
		}
		f, err := os.Open(r.p(file))
		if err != nil {
			continue
		}
		cr := csv.NewReader(f)
		cr.FieldsPerRecord = -1
		recs, _ := cr.ReadAll()
		f.Close()
		for i, rec := range recs {
			if i == 0 || len(rec) <= at { // the header
				continue
			}
			t, err := time.Parse(time.RFC3339, rec[at])
			if err != nil || (!since.IsZero() && t.Before(since)) {
				continue
			}
			rows = append(rows, row{t.UTC().Format(time.RFC3339), append([]string{name}, rec...)})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at < rows[j].at })
	out := make([][]string, len(rows))
	for i, x := range rows {
		out[i] = x.cols
	}
	return out, nil
}

// printLog prints rows as CSV under header, the repository first.
func printLog(e *Env, header []string, rows [][]string) {
	w := csv.NewWriter(e.Out)
	w.Write(append([]string{"repo"}, header...))
	w.WriteAll(rows)
}

// parseSince reads 30m, 12h or 7d.
func parseSince(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		d, err := strconv.Atoi(n)
		if err != nil || d < 0 {
			return 0, fmt.Errorf("bad duration %q", s)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}
