package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A Claude plan's usage limit belongs to the account Claude Code is logged in with, and every repository on the
// machine that runs agents under that account waits for it (decision 0076). Claude Code's stream says so in a
// rate_limit_event: status "rejected" when a request was refused, with resetsAt in Unix seconds; "allowed_warning"
// near the limit, with the same reset time. The record is kept per account, so a switch to another login (or, later,
// agents run under several) waits only for the account that is spent. A wait also ends when the daemon's reading of
// the plan's usage shows it fell before its window's reset: a limit reset was used, or the limit raised (decision
// 0091, noteReading).
type usageLimit struct {
	Until      time.Time  `json:"until,omitzero"`  // launching waits till then: an agent was refused
	Kind       string     `json:"kind,omitempty"`  // which window, e.g. five_hour, seven_day
	Since      time.Time  `json:"since,omitzero"`  // when the refusal that set Until was seen
	Resets     time.Time  `json:"resets,omitzero"` // when the window nearest its limit resets: a warning or the owner said
	ResetsKind string     `json:"resets_kind,omitempty"`
	Early      time.Time  `json:"early_reset,omitzero"` // the reading that showed the usage fall before its window's reset
	Seen       *planQuota `json:"seen,omitempty"`       // the account's latest reading, which the next one is compared with
	Told       time.Time  `json:"told,omitzero"`        // the Until the owner was told of, so once for the machine (tellLimit)
}

// limitMargin: wait a minute past the reset Claude Code gives, so the first launch is not refused again.
const limitMargin = time.Minute

func limitFile() string { return filepath.Join(machineHome(), "usage-limit.json") }

// claudeAccount is the id of the account Claude Code is logged in with (oauthAccount.accountUuid in .claude.json, in
// CLAUDE_CONFIG_DIR or the home folder); "" with no login, as with an API key.
var claudeAccount = func() string { return claudeOAuth().ID }

// claudeIdentity is the login Claude Code works under: the account and the organisation it is signed in to there, as
// one account can be in several. "" with no login, or while the file cannot be read.
func claudeIdentity() string {
	o := claudeOAuth()
	if o.ID == "" {
		return ""
	}
	return o.ID + "/" + o.Org
}

// claudeOAuthAccount is what .claude.json says of the login (its oauthAccount).
type claudeOAuthAccount struct {
	ID  string `json:"accountUuid"`
	Org string `json:"organizationUuid"`
}

// claudeOAuth reads it, from CLAUDE_CONFIG_DIR or the home folder: nothing in it with no login, or while the file
// cannot be read.
func claudeOAuth() claudeOAuthAccount {
	f := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")
	if os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		home, _ := os.UserHomeDir()
		f = filepath.Join(home, ".claude.json")
	}
	var c struct {
		OAuth claudeOAuthAccount `json:"oauthAccount"`
	}
	_ = readJSON(f, &c)
	return c.OAuth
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
// are ignored, so re-reading an old log changes nothing; a later refusal wins. So is the refusal of an agent started
// before the limit was seen reset early: its log, read again by a new supervisor, tells of the limit before the reset.
func noteLimit(acct string, started time.Time, refused bool, at time.Time, kind string) {
	if !at.After(time.Now()) {
		return
	}
	at = at.Add(limitMargin)
	setLimit(acct, func(l *usageLimit) bool {
		switch {
		case refused && started.Before(l.Early):
			return false
		case refused && at.After(l.Until):
			l.Until, l.Kind, l.Since = at, kind, time.Now()
		case !refused && !at.Equal(l.Resets):
			l.Resets, l.ResetsKind = at, kind
		default:
			return false
		}
		return true
	})
}

// fallPoints: a window's usage must fall by this many points to count as reset early, more than the rounding
// between the reply's whole and precise figures.
const fallPoints = 1

// noteReading keeps the daemon's reading q of the plan's usage as account acct's latest. Within a window the usage
// only grows, so a window whose usage fell since the last reading, before that window's reset, was reset early (a
// limit reset the owner used) or its limit raised: the account's wait ends, limited says so, and its schedules on
// reset are due (runSchedules).
func noteReading(acct string, q planQuota) {
	setLimit(acct, func(l *usageLimit) bool {
		last := l.Seen
		l.Seen = &planQuota{Week: q.Week, Session: q.Session, At: q.At}
		if last != nil && fellEarly(*last, q) {
			l.Early = q.At
			if q.At.Before(l.Until) {
				l.Until = time.Time{}
			}
		}
		return true
	})
}

// fellEarly is whether a window's usage fell from reading a to reading b before a's reset of that window. A window
// b no longer has (the five-hour one between sessions) has no usage.
func fellEarly(a, b planQuota) bool {
	for _, w := range [][2]*quotaWindow{{a.Week, b.Week}, {a.Session, b.Session}} {
		was, now := w[0], w[1]
		if was == nil || !b.At.Before(was.Resets) {
			continue
		}
		used := 0.0
		if now != nil {
			used = now.Used
		}
		if used <= was.Used-fallPoints {
			return true
		}
	}
	return false
}

// limited is whether launching waits for the usage limit of the account new agents would run under; it says so
// once when it starts waiting and when it ends. The owner is told once for the machine (tellLimit), and the
// notification is taken away when launching starts again.
func (s *supervisor) limited() bool {
	acct := claudeAccount()
	l := readLimit(acct)
	if time.Now().Before(l.Until) {
		if !l.Until.Equal(s.limitSaid) {
			s.limitSaid = l.Until
			s.e.say("LIMITED usage limit (%s) reached: launching waits until %s", l.Kind, l.Until.Local().Format("Mon 15:04"))
			s.r.event("LIMITED usage limit (%s) reached: launching waits until %s", l.Kind, l.Until.Local().Format("Mon 15:04"))
			s.r.tellLimit(acct, l.Until)
		}
		return true
	}
	if !s.limitSaid.IsZero() {
		s.limitSaid, s.pauseUntil = time.Time{}, time.Time{}
		s.pauseFor = time.Duration(s.r.Cfg.PauseMinutes) * time.Minute
		why := "reset or another account"
		if l.Until.IsZero() && l.Early.After(l.Since) {
			why = "reset early (a limit reset was used)"
		}
		s.e.say("RESUMED usage limit %s: launching starts again", why)
		s.r.event("RESUMED usage limit %s: launching starts again", why)
		withdrawLimitNote()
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
	// Due: when it came due. It is kept after that for the tickets another machine builds, until they are released there.
	Due time.Time `json:"due,omitzero"`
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
			if !x.Due.IsZero() {
				e.say("DUE %s (%s): to release on the machine that builds them, once it answers: %s", strings.Join(x.Terms, " "), x.says(), strings.Join(x.IDs, " "))
				continue
			}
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
		case t.State == Away:
			left = append(left, t.ID+" away (built on "+t.On+")")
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

// runSchedules releases the tickets of every schedule now due. The daemon calls it every 30 seconds. A ticket that
// is away is released on the machine that builds it (releaseThere), and its schedule is kept, still due, until then.
func (r *Repo) runSchedules(now time.Time) {
	if !fileExists(r.schedFile()) {
		return
	}
	ls := readLimits()
	var due []schedEntry
	first := map[int]bool{} // by place in due: it came due on this pass
	_ = r.editSchedules(func(es []schedEntry) []schedEntry {
		for i := range es {
			x := &es[i]
			if x.When == "reset" && x.At.IsZero() { // the reset time became known after it was scheduled
				l := ls[x.Account]
				if l.Until.After(x.Since) {
					x.At = l.Until
				} else if l.Resets.After(x.Since) {
					x.At = l.Resets
				}
			}
			ok := !x.At.IsZero() && !now.Before(x.At)
			if x.When == "reset" && ls[x.Account].Early.After(x.Since) {
				ok = true // the limit was reset early (a limit reset used) or raised: its reset has come
			}
			if id, is := strings.CutPrefix(x.When, "landed:"); is {
				t, _ := r.load(id)
				ok = t == nil || t.State == Landed
			}
			if x.Due.IsZero() {
				if !ok {
					continue
				}
				x.Due, first[len(due)] = now, true
			}
			due = append(due, *x)
		}
		return es
	})
	quiet := &Env{Out: io.Discard, As: "swairm", By: "swairm"}
	there := map[string][]schedEntry{} // by machine: the schedules with only their tickets there
	for i, x := range due {
		var started, done, away []string
		on := map[string][]string{}
		for _, id := range x.IDs {
			t, _ := r.load(id)
			if t != nil && t.State == Hold && strings.HasPrefix(t.HoldReason, schedPrefix) {
				if ticketSet(quiet, r, []string{id, "state=open"}) == 0 {
					started = append(started, id)
				} else {
					t, _ = r.load(id) // it may have been sent away this moment
				}
			}
			// One that landed there waits only for its merge.
			if t == nil || t.State != Away || t.There != nil && t.There.State == Landed {
				done = append(done, id)
				continue
			}
			away = append(away, id+" on "+t.On)
			if m := r.outOn(t.On); m != "" { // not one still on its way there, or back
				on[m] = append(on[m], id)
			}
		}
		r.schedDone(x, done)
		if first[i] || len(started) > 0 {
			line := fmt.Sprintf("SCHEDULE due (%s): released %s", x.says(), cmp.Or(strings.Join(started, " "), "none"))
			if len(away) > 0 {
				line += "; to release where it is built: " + strings.Join(away, ", ")
			}
			r.event("%s", line)
		}
		for m, ids := range on {
			y := x
			y.IDs = ids
			there[m] = append(there[m], y)
		}
	}
	for m, xs := range there {
		key := r.Main + "\x00" + m
		if _, busy := releasing.LoadOrStore(key, true); busy {
			continue // it is still being asked since an earlier pass
		}
		own := *r // the caller goes on using r
		go func() {
			defer releasing.Delete(key)
			own.releaseThere(m, xs)
		}()
	}
}

// releasing has the project and machine of each releaseThere that runs.
var releasing sync.Map

// releaseFor is how long a machine may take over one command that releases a ticket there.
const releaseFor = time.Minute

func (x schedEntry) same(y schedEntry) bool { return x.When == y.When && x.Since.Equal(y.Since) }

// schedDone takes the tickets ids off the schedule x, which goes with its last one.
func (r *Repo) schedDone(x schedEntry, ids []string) {
	if len(ids) == 0 {
		return
	}
	_ = r.editSchedules(func(es []schedEntry) []schedEntry {
		for i := range es {
			if es[i].same(x) {
				es[i].IDs = slices.DeleteFunc(es[i].IDs, func(id string) bool { return slices.Contains(ids, id) })
			}
		}
		return slices.DeleteFunc(es, func(y schedEntry) bool { return y.same(x) && len(y.IDs) == 0 })
	})
}

// releaseThere releases the tickets of the due schedules xs on the machine that builds them, apart from the
// supervisor's pass, as that machine may be slow or off. What it does not get done a later pass tries again.
func (r *Repo) releaseThere(machine string, xs []schedEntry) {
	p, ok := peers()[machine]
	if !ok {
		return
	}
	for _, x := range xs {
		var started []string
		var err error
		for _, id := range x.IDs {
			if !slices.ContainsFunc(r.schedules(), x.same) || r.ticketOn(id) != machine {
				continue // switched off, or the ticket is on its way back
			}
			var held, done bool
			if held, done, err = r.releaseOn(p, id); err != nil {
				break
			}
			if held {
				started = append(started, id)
			}
			if done {
				r.schedDone(x, []string{id})
			}
		}
		if len(started) > 0 {
			r.event("SCHEDULE due (%s): released on %s %s", x.says(), machine, strings.Join(started, " "))
		}
		if err != nil {
			return
		}
	}
}

// releaseOn releases ticket id on the machine p if a schedule holds it there (held). It is done when nothing is left
// to release; an error is that p did not answer.
func (r *Repo) releaseOn(p Peer, id string) (held, done bool, err error) {
	run := func(args ...string) (out runReply, err error) {
		ctx, cancel := context.WithTimeout(context.Background(), releaseFor)
		defer cancel()
		return out, p.call(ctx, "/run", runAsk{Project: r.Name(), Args: append([]string{"ticket"}, args...), As: "swairm"}, &out)
	}
	out, err := run("show", id)
	if err != nil || out.Code != 0 {
		return false, false, err
	}
	var t Ticket
	if json.Unmarshal([]byte(out.Out), &t) != nil {
		return false, false, nil
	}
	if t.State != Hold || !strings.HasPrefix(t.HoldReason, schedPrefix) {
		return false, true, nil
	}
	out, err = run("set", id, "state=open")
	ok := err == nil && out.Code == 0
	return ok, ok, err
}
