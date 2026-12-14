package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Claude plan's usage limit belongs to the account Claude Code is logged in with, and every repository on the
// machine that runs agents under that account waits for it (decision 0076). Claude Code's stream says so in a
// rate_limit_event: status "rejected" when a request was refused, with resetsAt in Unix seconds; "allowed_warning"
// near the limit, with the same reset time. The record is kept per account, so a switch to another login (or, later,
// agents run under several) waits only for the account that is spent.
type usageLimit struct {
	Until      time.Time `json:"until,omitzero"`  // launching waits till then: an agent was refused
	Kind       string    `json:"kind,omitempty"`  // which window, e.g. five_hour, seven_day
	Resets     time.Time `json:"resets,omitzero"` // when the window nearest its limit resets: a warning or the owner said
	ResetsKind string    `json:"resets_kind,omitempty"`
}

// limitMargin: wait a minute past the reset Claude Code gives, so the first launch is not refused again.
const limitMargin = time.Minute

func limitFile() string { return filepath.Join(machineHome(), "usage-limit.json") }

// claudeAccount is the id of the account Claude Code is logged in with (oauthAccount.accountUuid in .claude.json, in
// CLAUDE_CONFIG_DIR or the home folder); "" with no login, as with an API key.
var claudeAccount = func() string {
	f := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	if os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		home, _ := os.UserHomeDir()
		f = filepath.Join(home, ".claude.json")
	}
	var c struct {
		OAuth struct {
			ID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	_ = readJSON(f, &c)
	return c.OAuth.ID
}

// readLimits is every account's record, by account id.
func readLimits() map[string]usageLimit {
	m := map[string]usageLimit{}
	_ = decodeFile(limitFile(), &m) // not cached: another repository's supervisor writes it
	return m
}

func readLimit(acct string) usageLimit { return readLimits()[acct] }

// setLimit changes one account's record under the file's lock; fn says whether it changed.
func setLimit(acct string, fn func(l *usageLimit) bool) {
	f := limitFile()
	_ = os.MkdirAll(machineHome(), 0o755)
	_ = withLock(f+".lock", func() error {
		m := readLimits()
		l := m[acct]
		if !fn(&l) {
			return nil
		}
		m[acct] = l
		return writeJSON(f, m)
	})
}

// noteLimit records, for the account an agent ran under, a refusal (refused) or a warning's reset time. Times past
// are ignored, so re-reading an old log changes nothing; a later refusal wins.
func noteLimit(acct string, refused bool, at time.Time, kind string) {
	if !at.After(time.Now()) {
		return
	}
	at = at.Add(limitMargin)
	setLimit(acct, func(l *usageLimit) bool {
		switch {
		case refused && at.After(l.Until):
			l.Until, l.Kind = at, kind
		case !refused && !at.Equal(l.Resets):
			l.Resets, l.ResetsKind = at, kind
		default:
			return false
		}
		return true
	})
}

// limited is whether launching waits for the usage limit of the account new agents would run under; it says so
// once when it starts waiting and when it ends.
func (s *supervisor) limited() bool {
	l := readLimit(claudeAccount())
	if time.Now().Before(l.Until) {
		if !l.Until.Equal(s.limitSaid) {
			s.limitSaid = l.Until
			s.e.say("LIMITED usage limit (%s) reached: launching waits until %s", l.Kind, l.Until.Local().Format("Mon 15:04"))
			s.r.event("LIMITED usage limit (%s) reached: launching waits until %s", l.Kind, l.Until.Local().Format("Mon 15:04"))
		}
		return true
	}
	if !s.limitSaid.IsZero() {
		s.limitSaid, s.pauseUntil = time.Time{}, time.Time{}
		s.pauseFor = time.Duration(s.r.Cfg.PauseMinutes) * time.Minute
		s.e.say("RESUMED usage limit reset or another account: launching starts again")
		s.r.event("RESUMED usage limit reset or another account: launching starts again")
	}
	return false
}

// limitReached finds the reset time in an older Claude Code's result: "Claude AI usage limit reached|<unix>".
var limitReached = regexp.MustCompile(`usage limit reached\|(\d{9,})`)

func limitFromResult(res string) time.Time {
	if m := limitReached.FindStringSubmatch(res); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return time.Unix(n, 0)
		}
	}
	return time.Time{}
}

// A schedule puts tickets on hold until an event, then the daemon releases them: the usage limit's reset, a time,
// or another ticket landing.
type schedEntry struct {
	When  string    `json:"when"`        // reset, landed:<id>, or the time as given
	At    time.Time `json:"at,omitzero"` // when it is due, once known
	Terms []string  `json:"terms"`       // the selectors, as focus takes them
	IDs   []string  `json:"ids"`         // the tickets it put on hold
	Since time.Time `json:"since"`
	By    string    `json:"by,omitempty"`
	// Account: for reset, the account whose reset it waits for, the one logged in when it was made.
	Account string `json:"account,omitempty"`
}

const schedPrefix = "scheduled: "

func (r *Repo) schedFile() string { return r.p("schedule.json") }

// editSchedules changes the schedule list under its own lock (ticketSet takes others).
func (r *Repo) editSchedules(fn func([]schedEntry) []schedEntry) error {
	return withLock(r.schedFile()+".lock", func() error {
		es := fn(r.schedules())
		if len(es) == 0 {
			if err := os.Remove(r.schedFile()); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		return writeJSON(r.schedFile(), es)
	})
}

func (r *Repo) schedules() []schedEntry {
	var es []schedEntry
	_ = decodeFile(r.schedFile(), &es)
	return es
}

// parseWhen reads a schedule's event: reset, landed:<id>, a duration (2h), a clock time (03:00, the next one), or a
// date and time (2026-12-13T03:00).
func parseWhen(s string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(strings.TrimPrefix(s, "+")); err == nil && d > 0 {
		return now.Add(d), nil
	}
	if t, err := time.ParseInLocation("15:04", s, time.Local); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
		if !at.After(now) {
			at = at.AddDate(0, 0, 1)
		}
		return at, nil
	}
	for _, f := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("REFUSED %q: when is reset, landed:<ticket>, a duration (2h), a time (03:00) or 2026-12-13T03:00", s)
}

func (e schedEntry) says() string {
	at := ""
	if !e.At.IsZero() {
		at = " (" + e.At.Local().Format("Mon 15:04") + ")"
	}
	switch {
	case e.When == "reset":
		return "when the usage limit resets" + at
	case strings.HasPrefix(e.When, "landed:"):
		return "when " + strings.TrimPrefix(e.When, "landed:") + " lands"
	}
	return "at " + e.At.Local().Format("Mon 2 Jan 15:04")
}

func cmdSchedule(e *Env, r *Repo, who string, args []string) int {
	es := r.schedules()
	if len(args) == 0 {
		if len(es) == 0 {
			e.say("NONE nothing scheduled. Add: swairm schedule <reset|landed:<id>|03:00|2h|2026-12-24T09:00> <selectors>")
		}
		for _, x := range es {
			e.say("SCHEDULED %s start %s: %s", strings.Join(x.Terms, " "), x.says(), strings.Join(x.IDs, " "))
		}
		if l := readLimit(claudeAccount()); time.Now().Before(l.Until) {
			e.say("LIMITED usage limit (%s): launching waits until %s", l.Kind, l.Until.Local().Format("Mon 15:04"))
		} else if time.Now().Before(l.Resets) {
			e.say("RESETS usage (%s) resets %s", l.ResetsKind, l.Resets.Local().Format("Mon 15:04"))
		}
		return 0
	}
	if !ownerSession(who) && who != "conductor" {
		return e.fail(errors.New("REFUSED a schedule is the owner's or the conductor's to set"))
	}
	now := time.Now()
	switch args[0] {
	case "reset-at": // the owner says when the usage resets
		if len(args) != 2 {
			return e.usage("swairm schedule reset-at <03:00|2h|2026-12-13T03:00>")
		}
		at, err := parseWhen(args[1], now)
		if err != nil {
			return e.fail(err)
		}
		setLimit(claudeAccount(), func(l *usageLimit) bool {
			l.Resets, l.ResetsKind = at, "owner"
			if now.Before(l.Until) { // limited now: launching waits till the time the owner gave
				l.Until = at
			}
			return true
		})
		e.say("RESETS usage resets %s: schedules on reset start then", at.Local().Format("Mon 15:04"))
		return 0
	case "off", "none":
		if len(es) == 0 {
			e.say("NONE nothing was scheduled")
			return 0
		}
		var ids []string
		for _, x := range es {
			ids = append(ids, x.IDs...)
		}
		_ = r.editSchedules(func([]schedEntry) []schedEntry { return nil })
		r.event("SCHEDULE off (%s)", who)
		e.say("OFF schedules removed; their tickets stay on hold: %s (swairm ticket set <id> state=open)", strings.Join(ids, " "))
		return 0
	}
	if len(args) < 2 {
		return e.usage("swairm schedule <reset|landed:<id>|03:00|2h|2026-12-24T09:00> <selectors: epic: label: type: area: milestone: id:>")
	}
	x := schedEntry{When: args[0], Since: now, By: who}
	ts := r.all()
	switch {
	case x.When == "reset":
		x.Account = claudeAccount()
		l := readLimit(x.Account)
		if now.Before(l.Until) {
			x.At = l.Until
		} else if now.Before(l.Resets) {
			x.At = l.Resets
		}
	case strings.HasPrefix(x.When, "landed:"):
		id := strings.TrimPrefix(x.When, "landed:")
		if !slices.ContainsFunc(ts, func(t *Ticket) bool { return t.ID == id }) {
			return e.fail(fmt.Errorf("REFUSED no ticket %s", id))
		}
	default:
		at, err := parseWhen(x.When, now)
		if err != nil {
			return e.fail(err)
		}
		x.At = at
	}
	terms, err := r.parseFocus(ts, args[1:])
	if err != nil {
		return e.fail(err)
	}
	x.Terms = terms
	areas := loadConfig(r.Main).Areas
	quiet := &Env{Out: io.Discard, Cwd: e.Cwd, As: e.As, By: e.By}
	var left []string
	for _, t := range ts {
		if !focusMatch(t, terms, areas) {
			continue
		}
		// An open ticket is held; one building or held already is taken only when named by id (its builder is told
		// to stop, its hold reason becomes the schedule's), so a broad term never sweeps up a hold kept for a reason.
		named := slices.Contains(terms, "id:"+t.ID)
		switch {
		case t.State == Open || named && (t.State == Building || t.State == Hold):
			if ticketSet(quiet, r, []string{t.ID, "state=hold", "reason=" + schedPrefix + "starts " + x.says()}) == 0 {
				x.IDs = append(x.IDs, t.ID)
			}
		case t.State == Building || t.State == Hold:
			left = append(left, t.ID+" "+t.State+" (name it with id: to take it)")
		}
	}
	if len(x.IDs) == 0 {
		return e.fail(fmt.Errorf("NONE no open ticket matches %s", strings.Join(terms, " ")))
	}
	if err := r.editSchedules(func(es []schedEntry) []schedEntry { return append(es, x) }); err != nil {
		return e.fail(err)
	}
	r.event("SCHEDULE %s start %s (%s)", strings.Join(terms, " "), x.says(), who)
	e.say("SCHEDULED %d on hold, start %s: %s", len(x.IDs), x.says(), strings.Join(x.IDs, " "))
	if len(left) > 0 {
		e.say("LEFT as they are: %s", strings.Join(left, ", "))
	}
	return 0
}

// runSchedules releases the tickets of every schedule now due. The daemon calls it every 30 seconds.
func (r *Repo) runSchedules(now time.Time) {
	if !fileExists(r.schedFile()) {
		return
	}
	ls := readLimits()
	var due []schedEntry
	_ = r.editSchedules(func(es []schedEntry) []schedEntry {
		var keep []schedEntry
		for _, x := range es {
			if x.When == "reset" && x.At.IsZero() { // the reset time became known after it was scheduled
				l := ls[x.Account]
				if l.Until.After(x.Since) {
					x.At = l.Until
				} else if l.Resets.After(x.Since) {
					x.At = l.Resets
				}
			}
			ok := !x.At.IsZero() && !now.Before(x.At)
			if id, is := strings.CutPrefix(x.When, "landed:"); is {
				t, _ := r.load(id)
				ok = t == nil || t.State == Landed
			}
			if ok {
				due = append(due, x)
			} else {
				keep = append(keep, x)
			}
		}
		return keep
	})
	quiet := &Env{Out: io.Discard, As: "swairm", By: "swairm"}
	for _, x := range due {
		var started []string
		for _, id := range x.IDs {
			if t, _ := r.load(id); t != nil && t.State == Hold && strings.HasPrefix(t.HoldReason, schedPrefix) {
				if ticketSet(quiet, r, []string{id, "state=open"}) == 0 {
					started = append(started, id)
				}
			}
		}
		r.event("SCHEDULE due (%s): released %s", x.says(), strings.Join(started, " "))
	}
}
