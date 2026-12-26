package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Ticket states. "ready" and "waiting" are shown for open tickets depending on their deps. An away ticket is built
// on another machine as one of a part of the project (part.go, decision 0097): here it is left alone.
const (
	Open      = "open"
	Building  = "building"
	InReview  = "review"
	Landed    = "landed"
	Hold      = "hold"
	Cancelled = "cancelled"
	Away      = "away"
)

type Check struct {
	ID   string `json:"id,omitempty"`
	Text string `json:"text"`
	Run  string `json:"run,omitempty"`
}

// MovedCheck is an acceptance line a builder moved from its ticket to a follow-up (ticket new --follow-up --takes):
// the follow-up must pass it, so nothing is dropped.
type MovedCheck struct {
	ID   string `json:"id"` // its id on the ticket it left
	Text string `json:"text"`
	To   string `json:"to"` // the follow-up that has it now
}

// nextCheckID is the id a new acceptance line of t gets: one past the highest aN it has or moved to a follow-up, so
// an id never names two lines.
func nextCheckID(t *Ticket) string {
	n := len(t.Accept)
	ids := make([]string, 0, len(t.Accept)+len(t.Moved))
	for _, c := range t.Accept {
		ids = append(ids, c.ID)
	}
	for _, m := range t.Moved {
		ids = append(ids, m.ID)
	}
	for _, id := range ids {
		if v, err := strconv.Atoi(strings.TrimPrefix(id, "a")); err == nil && strings.HasPrefix(id, "a") && v > n {
			n = v
		}
	}
	return "a" + strconv.Itoa(n+1)
}

// Checks accepts these forms: "text :: run", an object, or a list of either.
type Checks []Check

func (c *Checks) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if len(b) > 0 && b[0] == '[' {
		if err := json.Unmarshal(b, &raw); err != nil {
			return err
		}
	} else {
		raw = []json.RawMessage{b}
	}
	*c = nil
	for _, r := range raw {
		var s string
		if json.Unmarshal(r, &s) == nil {
			*c = append(*c, parseCheck(s))
			continue
		}
		var ch Check
		if err := json.Unmarshal(r, &ch); err != nil {
			return err
		}
		*c = append(*c, ch)
	}
	for i := range *c {
		if (*c)[i].ID == "" {
			(*c)[i].ID = "a" + strconv.Itoa(i+1)
		}
	}
	return nil
}

func parseCheck(s string) Check {
	if t, r, ok := strings.Cut(s, "::"); ok {
		return Check{Text: strings.TrimSpace(t), Run: strings.TrimSpace(r)}
	}
	return Check{Text: strings.TrimSpace(s)}
}

// Flag is true for true, a non-empty string or a non-empty list (the review forms).
type Flag bool

func (f *Flag) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch x := v.(type) {
	case bool:
		*f = Flag(x)
	case string:
		*f = Flag(x != "" && x != "false" && x != "no")
	case []any:
		*f = Flag(len(x) > 0)
	}
	return nil
}

type Result struct {
	ID   string  `json:"id"`
	Pass bool    `json:"pass"`
	Exit int     `json:"exit"`
	Secs float64 `json:"secs"`
	Log  string  `json:"log"`
	Tail string  `json:"tail,omitempty"` // a failed check's last lines, in CheckFails only: why it failed
}

// CheckRun is one run of a ticket's checks that failed: when, at which commit, and each check that failed with the
// end of its output. This compact record also covers older runs whose logs were overwritten on retry.
type CheckRun struct {
	At     time.Time `json:"at"`
	Commit string    `json:"commit,omitempty"`
	Failed []Result  `json:"failed"`
}

// checkRunsKept is how many failed runs a ticket keeps, the newest.
const checkRunsKept = 12

type Note struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Ticket is a document. The keys below are the ones swairm reads; any other key is the ticket's own: kept as
// written, set with ticket set or ticket new, shown by ticket show.
type Ticket struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Milestone string `json:"milestone,omitempty"`
	Epic      string `json:"epic,omitempty"`
	Type      string `json:"type,omitempty"`   // feature, bug, test, fix, docs ...
	Labels    List   `json:"labels,omitempty"` // cross-cutting tags: backend, ui, tests
	Priority  int    `json:"priority,omitempty"`
	Deps      List   `json:"deps,omitempty"`
	Scope     List   `json:"scope,omitempty"`
	Read      List   `json:"read,omitempty"`
	Accept    Checks `json:"accept,omitempty"`
	Brief     string `json:"brief,omitempty"`
	Review    Flag   `json:"review,omitempty"`
	Model     string `json:"model,omitempty"`
	// EffortLevel is how hard its agent thinks, passed to Claude Code as --effort (effortLevels). None: Claude
	// Code's default. Not Effort, the guess at how long it takes to build.
	EffortLevel string `json:"effort_level,omitempty"`
	Effort      Effort `json:"effort,omitempty"` // a guess at how long it takes to build ("20m", "2h"): a guide, never required
	Weight      string `json:"weight,omitempty"` // a guess at the load it puts on the machine: light, medium or heavy
	// MaxContext is its own context limit, for a ticket that must hold more at once than the repository's max_context
	// allows (limits.go). None: its type's (type_context), else the repository's.
	MaxContext Size `json:"max_context,omitempty"`
	// Undoes names the files where resolving a conflict may lose what the base changed: swairm done refuses that
	// anywhere else (conflict.go). Set in the plan, with ticket set, or by swairm done --undoes.
	Undoes List `json:"undoes,omitempty"`
	// GateRun marks the fix ticket a red gate filed: the run that filed it. The base's fix is the ticket whose mark
	// gate.json names (gate.go); an import that replaces the definition keeps it only if the new one has it.
	GateRun string `json:"gate_run,omitempty"`
	// Merges marks a merge ticket: the commit it merges into the base, the tip of a part's line (decision 0097).
	Merges string `json:"merges,omitempty"`

	Live

	Extra map[string]json.RawMessage `json:"-"` // the ticket's own keys
}

// Awaiting is what a ticket's last builder was still waiting for when it ended: swairm wait conditions (landed:,
// free:, answer:, job:), and when it ended.
type Awaiting struct {
	Conds []string  `json:"conds"`
	Since time.Time `json:"since"`
}

// There is an away ticket as this machine last saw it on the machine that builds it.
type There struct {
	State string    `json:"state"`
	Shown string    `json:"shown,omitempty"` // as it is shown there: ready or waiting for an open one
	Heard time.Time `json:"heard,omitzero"`  // when its builder was last heard from there
	At    time.Time `json:"at,omitzero"`     // when this machine last saw it
	Agent string    `json:"agent,omitempty"` // the agent on it
}

// Live is what has happened to a ticket, apart from its definition. An import that replaces the definition keeps
// all of it, so a field added here is kept without being named anywhere else.
type Live struct {
	Watch      Flag         `json:"watch,omitempty"`        // the owner's: every event about it is sent to them, whatever they ticked (sends)
	CheckFails []CheckRun   `json:"check_fails,omitempty"`  // each failed run of its checks, oldest first: the last checkRunsKept
	FollowUpOf string       `json:"follow_up_of,omitempty"` // the ticket whose builder filed it (ticket new --follow-up, hurry.go)
	Conflict   *Conflicted  `json:"conflict,omitempty"`     // a conflict swairm reported whose resolution is not checked yet (conflict.go)
	Moved      []MovedCheck `json:"moved,omitempty"`        // acceptance lines its builder moved to follow-ups
	State      string       `json:"state"`
	On         string       `json:"on,omitempty"`    // the machine that builds it, while it is away
	There      *There       `json:"there,omitempty"` // and how it is there
	Created    time.Time    `json:"created"`
	Started    time.Time    `json:"started,omitzero"`
	Updated    time.Time    `json:"updated,omitzero"`
	LandedAt   time.Time    `json:"landed_at,omitzero"`
	Commit     string       `json:"commit,omitempty"`
	Bounces    int          `json:"bounces,omitempty"`
	Bounce     string       `json:"bounce,omitempty"`
	HoldReason string       `json:"hold_reason,omitempty"` // why it is on hold: required to put one there, shown on the board
	ResultsFor string       `json:"results_for,omitempty"` // the commit the results were run on
	Results    []Result     `json:"results,omitempty"`
	Log        []Note       `json:"log,omitempty"`
	Refused    int          `json:"refused,omitempty"`    // swairm done refused in a row on the same failing checks
	RefusedOn  string       `json:"refused_on,omitempty"` // those checks
	Attempts   int          `json:"attempts,omitempty"`   // agent runs that ended without landing or submitting
	NotBefore  time.Time    `json:"not_before,omitzero"`  // conduct backs off a ticket whose agents keep stopping
	HandedOver time.Time    `json:"handed_over,omitzero"` // its builder ended at its context limit: it keeps its files and starts first until the next one starts (work.go's handedOver)
	HandOvers  int          `json:"hand_overs,omitempty"` // how often its builders handed over: each multiplies its limits by handover_grow (limits.go)
	Awaits     *Awaiting    `json:"awaits,omitempty"`     // its builder ended in or just after a swairm wait that had not ended: it starts again once that does (wait.go's awaitsOn)
	Cost       float64      `json:"cost_usd,omitempty"`   // what its agents cost, as headless runs report it
	Dates      []Dated      `json:"dates,omitempty"`      // what happened to it and when, oldest first (see datesAfter)

	dateWhy string // set by whoever changes its state: the note its date gets in place of the usual one
	quiet   bool   // the owner was told of this change directly (noteTold): saving it notifies nothing more
}

// Dated is one entry of a ticket's dates: what happened, when, a note where there is one to say, and who did it.
// Besides what saving a ticket shows (created, modified, started, review, bounced, landed, hold, released, reopened,
// cancelled, away, back, updated), the rest is added where it happens (note): messaged, asked, answered, stopped (swairm stopped
// its agent), resumed (a new builder took it over), stuck and investigated (the stuck-work watcher), focus.
type Dated struct {
	At   time.Time `json:"at"`
	What string    `json:"what"`
	Note string    `json:"note,omitempty"`
	By   string    `json:"by,omitempty"`   // an agent's name, "owner", or "swairm"
	Link *DateLink `json:"link,omitempty"` // what the event is about, for the board to open from the card's timeline
}

// DateLink is an object a date is about: its kind and, for that kind, which one. The board opens the kinds it
// knows from the card's timeline and shows the rest as plain dates. Kinds: "check", a failed run of the ticket's
// checks (Ref: the run's time in unix milliseconds, CheckRun.At).
type DateLink struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// actorName is who a command's changes are dated as: the agent running it, else the owner's session or the board
// as "owner", else the identity it runs as.
func actorName(who string) string {
	if a := os.Getenv("SWAIRM_AGENT"); a != "" {
		return a
	}
	if who == "main" || who == "human" {
		return "owner"
	}
	return who
}

func (r *Repo) by() string { return cmp.Or(r.By, "swairm") }

// note adds what happened to a ticket that saving it does not show: a stop, a resume, a message, a focus. An id
// that is no ticket (a role) is left alone.
func (r *Repo) note(id, what, note string) { r.noteBy(id, what, note, r.by()) }

func (r *Repo) noteBy(id, what, note, by string) {
	r.update(id, func(t *Ticket) error {
		t.Dates = append(t.Dates, Dated{At: time.Now().Truncate(time.Second), What: what, Note: oneLine(note, 300), By: by})
		return nil
	})
}

// noteTold is noteBy for an event the owner may have been told of directly, a question or an alert in the ticket's
// thread: when Herald told them (told), its date is not told a second time.
func (r *Repo) noteTold(id, what, note, by string, told bool) {
	r.update(id, func(t *Ticket) error {
		t.Dates = append(t.Dates, Dated{At: time.Now().Truncate(time.Second), What: what, Note: oneLine(note, 300), By: by})
		t.quiet = told
		return nil
	})
}

// seedDates is the dates of a ticket written before it had any, from the times it kept: created, started, landed.
func seedDates(t *Ticket) []Dated {
	var d []Dated
	for _, x := range []Dated{{At: t.Created, What: "created"}, {At: t.Started, What: "started"}, {At: t.LandedAt, What: "landed", Note: shortCommit(t.Commit)}} {
		if !x.At.IsZero() {
			x.At = x.At.Truncate(time.Second)
			d = append(d, x)
		}
	}
	return d
}

func shortCommit(c string) string { return c[:min(len(c), 8)] }

// datesAfter is a ticket's dates once it is saved over prev (nil for a new one): what changed between them is
// added as it is saved, so no command that changes a ticket can leave it out.
func datesAfter(prev, t *Ticket, now time.Time, by string) []Dated {
	d := t.Dates
	if prev != nil && len(prev.Dates) == 0 { // written before dates began: what its times give comes first
		d = append(seedDates(prev), d...)
	}
	add := func(what, note string) { d = append(d, Dated{At: now, What: what, Note: oneLine(note, 300), By: by}) }
	if prev == nil {
		if len(d) == 0 {
			d = append(d, Dated{At: cmp.Or(t.Created, now).Truncate(time.Second), What: "created", Note: "", By: by})
		}
		return d
	}
	why := func(note string) string { return cmp.Or(t.dateWhy, note) }
	if k := changedNotes(prev, t); len(k) > 0 {
		add("modified", strings.Join(k, ", "))
	}
	if bool(prev.Watch) != bool(t.Watch) {
		add("updated", map[bool]string{true: "watched: every event about it is sent to you", false: "no longer watched"}[bool(t.Watch)])
	}
	if prev.State != t.State {
		switch t.State {
		case Building:
			add("started", why(""))
		case InReview:
			add("review", why(""))
		case Landed:
			add("landed", shortCommit(t.Commit))
		case Hold:
			add("hold", t.HoldReason)
		case Cancelled:
			add("cancelled", why(""))
		case Away:
			add("away", why("built on "+t.On))
		case Open:
			switch prev.State {
			case InReview:
				add("bounced", t.Bounce)
			case Hold:
				add("released", why(""))
			case Away:
				add("back", why("from "+prev.On))
			default:
				add("reopened", why("was "+prev.State))
			}
		}
	}
	if n, m := len(t.CheckFails), len(prev.CheckFails); n > 0 && (m == 0 || !t.CheckFails[n-1].At.Equal(prev.CheckFails[m-1].At)) {
		run := t.CheckFails[n-1]
		add("checks failed", failedWhy(run.Failed))
		d[len(d)-1].Link = &DateLink{Kind: "check", Ref: strconv.FormatInt(run.At.UnixMilli(), 10)}
	}
	return d
}

// failedWhy is each failed check in one line: its id, its exit and the last line it printed.
func failedWhy(rs []Result) string {
	var bad []string
	for _, x := range rs {
		if !x.Pass {
			last := ""
			for _, l := range strings.Split(x.Tail, "\n") {
				if strings.TrimSpace(l) != "" {
					last = strings.TrimSpace(l)
				}
			}
			bad = append(bad, strings.TrimSuffix(fmt.Sprintf("%s exit %d: %s", x.ID, x.Exit, oneLine(last, 160)), ": "))
		}
	}
	return strings.Join(bad, "; ")
}

// changedNotes are the definition's keys (its own keys too) that differ between two versions of a ticket. A short
// plain value is shown as it was and as it is (`priority 2 -> 1`, `max_context none -> 300000`), so several changes
// of one key in a row can be told apart; a long text or a list is named only.
func changedNotes(a, b *Ticket) []string {
	def := func(t *Ticket) map[string]string {
		c := *t
		c.Live = Live{}
		raw, _ := json.Marshal(c)
		var m map[string]json.RawMessage
		json.Unmarshal(raw, &m)
		out := map[string]string{}
		for k, v := range m {
			if !liveKeys[k] {
				out[k] = string(v)
			}
		}
		return out
	}
	x, y := def(a), def(b)
	var ks []string
	for k := range x {
		if x[k] != y[k] {
			ks = append(ks, k)
		}
	}
	for k := range y {
		if _, ok := x[k]; !ok {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	short := func(v string) (string, bool) { // a value worth showing: none, a number, true or false, a short text
		switch {
		case v == "":
			return "none", true
		case len(v) > 60 || strings.HasPrefix(v, "[") || strings.HasPrefix(v, "{") || strings.Contains(v, `\n`):
			return "", false
		}
		return v, true
	}
	for i, k := range ks {
		if k == "brief" { // the board's every poll carries the dates, never a brief
			continue
		}
		if was, ok := short(x[k]); ok {
			if is, ok := short(y[k]); ok {
				ks[i] = k + " " + was + " -> " + is
			}
		}
	}
	return ks
}

var liveKeys = jsonKeys(reflect.TypeOf(Live{}), map[string]bool{})

type ticketAlias Ticket

// jsonKeys are the JSON keys of a struct's fields, those of an embedded struct included. A document's known keys
// are read from its fields this way, never listed by hand: a key left out would also be kept as one of the
// document's own, and its old value would come back whenever the field is cleared.
func jsonKeys(rt reflect.Type, m map[string]bool) map[string]bool {
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			jsonKeys(f.Type, m)
		} else if k, _, _ := strings.Cut(f.Tag.Get("json"), ","); k != "" && k != "-" {
			m[k] = true
		}
	}
	return m
}

var knownFields = jsonKeys(reflect.TypeOf(Ticket{}), map[string]bool{})

// ownKeys are the keys of a JSON object that swairm does not read: the document's own, kept as written.
func ownKeys(b []byte, known map[string]bool) map[string]json.RawMessage {
	var all map[string]json.RawMessage
	_ = json.Unmarshal(b, &all)
	own := map[string]json.RawMessage{}
	for k, v := range all {
		if !known[k] {
			own[k] = v
		}
	}
	return own
}

// withOwnKeys adds a document's own keys to its marshalled fields.
func withOwnKeys(b []byte, own map[string]json.RawMessage) ([]byte, error) {
	if len(own) == 0 {
		return b, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return b, err
	}
	for k, v := range own {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// ownValue is a value given on the command line for one of a document's own keys: JSON when it is JSON (a number,
// true, a list, an object), otherwise the text itself.
func ownValue(v string) json.RawMessage {
	if json.Valid([]byte(v)) {
		return json.RawMessage(v)
	}
	b, _ := json.Marshal(v)
	return b
}

// setOwn sets one of a document's own keys, or removes it when the value is empty.
func setOwn(own *map[string]json.RawMessage, k, v string) {
	if *own == nil {
		*own = map[string]json.RawMessage{}
	}
	if v == "" {
		delete(*own, k)
	} else {
		(*own)[k] = ownValue(v)
	}
}

// ownerSession: the owner's own session or the board, never an agent. Focus and watch settings are theirs alone.
func ownerSession(who string) bool {
	return (who == "main" || who == "human") && os.Getenv("SWAIRM_AGENT") == ""
}

func (t *Ticket) UnmarshalJSON(b []byte) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	var a ticketAlias
	clean, _ := json.Marshal(all)
	if err := json.Unmarshal(clean, &a); err != nil {
		return err
	}
	*t = Ticket(a)
	t.Extra = ownKeys(b, knownFields)
	return nil
}

func (t Ticket) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(ticketAlias(t))
	if err != nil {
		return b, err
	}
	return withOwnKeys(b, t.Extra)
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func (r *Repo) ticketFile(id string) string { return r.p("tickets", id+".json") }

func (r *Repo) load(id string) (*Ticket, error) {
	var t Ticket
	if err := readJSON(r.ticketFile(id), &t); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no ticket %s", id)
		}
		return nil, err
	}
	return &t, nil
}

func (r *Repo) save(t *Ticket) error {
	t.Updated = time.Now()
	if t.State != Hold && t.State != Away {
		t.HoldReason = "" // a reason only says why it is on hold now, or will be again once it is back
	}
	if t.State != Away {
		t.On, t.There = "", nil
	}
	prev, _ := r.load(t.ID)
	t.Dates = datesAfter(prev, t, t.Updated.Truncate(time.Second), r.by())
	if err := writeJSON(r.ticketFile(t.ID), t); err != nil {
		return err
	}
	if prev != nil && prev.State != t.State {
		r.stateSpan(prev, t, t.Updated)
	}
	had := 0 // the dates it was saved with: new ones are told (announce)
	if prev != nil {
		had = len(prev.Dates)
		if had == 0 {
			had = len(seedDates(prev))
		}
	}
	if !t.quiet {
		r.announce(t, t.Dates[min(had, len(t.Dates)):])
	}
	return nil
}

// update reads, changes and writes one ticket under its lock.
func (r *Repo) update(id string, fn func(t *Ticket) error) (*Ticket, error) {
	var out *Ticket
	err := withLock(r.p("tickets", id+".lock"), func() error {
		t, err := r.load(id)
		if err != nil {
			return err
		}
		if err := fn(t); err != nil {
			return err
		}
		out = t
		return r.save(t)
	})
	return out, err
}

func (r *Repo) all() []*Ticket {
	var ts []*Ticket
	for _, f := range listJSON(r.p("tickets")) {
		var t Ticket
		if readJSON(f, &t) == nil {
			ts = append(ts, &t)
		}
	}
	return ts
}

func byID(ts []*Ticket) map[string]*Ticket {
	m := map[string]*Ticket{}
	for _, t := range ts {
		m[t.ID] = t
	}
	return m
}

// shown is the state to display: open tickets are "ready" when every dep has landed, else "waiting".
func shown(t *Ticket, idx map[string]*Ticket) string {
	if t.State != Open {
		return t.State
	}
	for _, d := range t.Deps {
		if dt := idx[d]; dt == nil || dt.State != Landed {
			return "waiting"
		}
	}
	return "ready"
}

func prio(t *Ticket) int {
	if t.Priority <= 0 {
		return 2
	}
	return t.Priority
}

func sortTickets(ts []*Ticket) {
	sort.SliceStable(ts, func(i, j int) bool {
		if ts[i].Milestone != ts[j].Milestone {
			return ts[i].Milestone < ts[j].Milestone
		}
		return ts[i].ID < ts[j].ID
	})
}

// errTaken: a new ticket's id belongs to a ticket already.
var errTaken = errors.New("exists")

// addTicket stores a new ticket; it refuses an id that exists unless replace is set. A ticket without an id gets
// the next free t-N.
func (r *Repo) addTicket(t *Ticket, replace bool) error {
	if t.ID == "" {
		return r.addNumbered(t, "ticket", "t")
	}
	if !idRe.MatchString(t.ID) {
		return fmt.Errorf("bad ticket id %q (lowercase letters, digits, . _ -)", t.ID)
	}
	if t.Title == "" {
		return fmt.Errorf("%s: a title is required", t.ID)
	}
	return withLock(r.p("tickets", t.ID+".lock"), func() error {
		old, err := r.load(t.ID)
		if err == nil {
			if !replace {
				return fmt.Errorf("%s %w (use import --replace to overwrite its definition)", t.ID, errTaken)
			}
			// Keep what has happened to it; replace the definition. A new definition is a fresh start for conduct's
			// back-off and for the count of refused dones.
			t.Live = old.Live
			t.Attempts, t.NotBefore, t.Refused, t.RefusedOn = 0, time.Time{}, 0, ""
		}
		was := t.State
		if !validState(t.State) {
			t.State = Open
		}
		if t.State == Hold && t.HoldReason == "" {
			t.HoldReason = "imported on hold (" + was + ") without a reason"
		}
		if t.Created.IsZero() {
			t.Created = time.Now()
		}
		return r.save(t)
	})
}

// addNumbered stores a new ticket as <prefix>-N, N the next number of the kind's counter. The counter knows only
// the ids swairm numbered: an imported plan may hold t-12 or fix-3 already, so a taken number is skipped, never
// reused.
func (r *Repo) addNumbered(t *Ticket, kind, prefix string) error {
	for {
		n, err := r.next(kind)
		if err != nil {
			return err
		}
		t.ID = fmt.Sprintf("%s-%d", prefix, n)
		if err := r.addTicket(t, false); !errors.Is(err, errTaken) {
			return err
		}
	}
}

func validState(s string) bool {
	switch s {
	case Open, Building, InReview, Landed, Hold, Cancelled, Away:
		return true
	}
	return false
}

// plainJSON undoes the HTML escaping Go's encoder adds to <, > and & (\u003c, \u003e, \u0026). An agent reading a
// ticket met it in every check with && and every note with an arrow. The result is the same JSON.
func plainJSON(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' || i+1 >= len(b) {
			out = append(out, b[i])
			continue
		}
		if b[i+1] == 'u' && i+5 < len(b) {
			if c, ok := map[string]byte{"003c": '<', "003e": '>', "0026": '&'}[string(b[i+2:i+6])]; ok {
				out = append(out, c)
				i += 5
				continue
			}
		}
		out = append(out, b[i], b[i+1]) // any other escape is kept whole, an escaped backslash included
		i++
	}
	return out
}

// ticketUsage is each ticket command's usage line: shown on a wrong call and by `ticket <command> --help`. An agent
// about to write a ticket asks for help first; when that named no key it read existing tickets for their format.
var ticketUsage = map[string]string{
	"new":    `ticket new --title T [--id I] [--milestone M] [--epic E] [--type T] [--labels a,b] [--priority 1-3] [--deps a,b] [--scope 'glob,glob'] [--read f,g] [--undoes f,g] [--accept "text :: cmd"]... [--brief B] [--review] [--model M] [--effort-level low|medium|high|xhigh|max] [--max-context N] [--follow-up [--takes a3,a4]] [--<any other key> V]   (or: ticket new - < ticket.json; every key: swairm ticket schema)`,
	"import": `ticket import [--replace] <file.json|dir|->...   (- reads stdin; a file holds one ticket, a list, or a plan with "tasks"; every key: swairm ticket schema)`,
	"export": "ticket export <dir>   (writes one <id>.json per ticket, with live state)",
	"list":   "ticket list [--state ready|waiting|building|review|landed|hold|cancelled|away] [--milestone M] [--epic E] [--label L] [--type T] [--all]",
	"show":   "ticket show <id>",
	"set":    "ticket set <id> key=value...   keys: state (open|hold|cancelled|landed; to start it later: swairm schedule), reason (required with state=hold), title, priority, milestone, epic, type, labels (labels+=x, labels-=x), deps, scope, read, undoes, brief, review, model, max_context, attempts, accept.<id>.run, accept.<id>.text; any other key is kept as the ticket's own (key= removes it)",
	"schema": "ticket schema   (the JSON schema of a ticket file: every key, its type and what it means)",
}

func cmdTicket(e *Env, r *Repo, args []string) int {
	if len(args) == 0 {
		return e.usage("ticket new|import|list|show|set|export|search|schema")
	}
	sub, args := args[0], args[1:]
	switch sub {
	case "new":
		return ticketNew(e, r, args)
	case "import":
		return ticketImport(e, r, args)
	case "export":
		return ticketExport(e, r, args)
	case "list", "ls":
		return ticketList(e, r, args)
	case "search", "find":
		return ticketSearch(e, r, args)
	case "show":
		if len(args) != 1 {
			return e.usage(ticketUsage["show"])
		}
		t, err := r.load(args[0])
		if err != nil {
			return e.fail(err)
		}
		if os.Getenv("SWAIRM_AGENT") != "" {
			t.Dates = nil // an agent's tokens: its ticket's history is the owner's to read
		}
		b, _ := json.MarshalIndent(t, "", " ")
		e.say("%s", plainJSON(b))
		return 0
	case "set":
		return ticketSet(e, r, args)
	case "schema":
		e.say("%s", strings.TrimSpace(string(ticketsSchema)))
		return 0
	}
	return e.usage("ticket new|import|list|show|set|export|search|schema")
}

func ticketNew(e *Env, r *Repo, args []string) int {
	if len(args) == 1 && args[0] == "-" {
		return importReader(e, r, os.Stdin, "stdin", false)
	}
	t := &Ticket{}
	var own []string
	followUp := false
	var takes []string
	for i := 0; i < len(args); i++ {
		k := args[i]
		if !strings.HasPrefix(k, "--") || i+1 >= len(args) && k != "--review" && k != "--follow-up" {
			return e.usage(ticketUsage["new"])
		}
		if k == "--review" {
			t.Review = true
			continue
		}
		if k == "--follow-up" {
			followUp = true
			continue
		}
		v := args[i+1]
		i++
		switch k {
		case "--title":
			t.Title = v
		case "--id":
			t.ID = v
		case "--milestone":
			t.Milestone = v
		case "--epic":
			t.Epic = v
		case "--type":
			t.Type = v
		case "--labels", "--label":
			t.Labels = splitList(v)
		case "--priority":
			t.Priority, _ = strconv.Atoi(v)
		case "--deps":
			t.Deps = splitList(v)
		case "--scope":
			t.Scope = splitList(v)
		case "--read":
			t.Read = splitList(v)
		case "--undoes":
			t.Undoes = splitList(v)
		case "--takes":
			takes = slices.Compact(slices.Sorted(slices.Values(splitList(v))))
		case "--accept":
			t.Accept = append(t.Accept, parseCheck(v))
			t.Accept[len(t.Accept)-1].ID = "a" + strconv.Itoa(len(t.Accept))
		case "--brief":
			t.Brief = v
		case "--model":
			t.Model = v
		case "--effort-level", "--effort_level":
			t.EffortLevel = v
		case "--effort":
			t.Effort = Effort(v)
		case "--weight":
			t.Weight = v
		case "--max-context", "--max_context":
			t.MaxContext = Size(v)
		default: // any other flag is a key of the ticket's own
			name := strings.TrimPrefix(k, "--")
			if name == "" || knownFields[name] {
				return e.usage("ticket new: " + k + " is kept by swairm, not set here")
			}
			setOwn(&t.Extra, name, v)
			own = append(own, name)
		}
	}
	var parent *Ticket
	if followUp {
		var err error
		if parent, err = r.followUp(e.identity(r), t); err != nil {
			return e.fail(err)
		}
	}
	if len(takes) > 0 && parent == nil {
		return e.usage("ticket new: --takes moves acceptance lines from your ticket to a follow-up: only with --follow-up")
	}
	if err := takeChecks(parent, t, takes); err != nil {
		return e.fail(err)
	}
	if err := r.refuseGateChecks(t); err != nil {
		return e.fail(err)
	}
	before := r.vocab(r.all())
	v := before.clone()
	if err := r.tidy(t, &v); err != nil {
		return e.fail(err)
	}
	if err := r.addTicket(t, false); err != nil {
		return e.fail(err)
	}
	r.event("NEW %s %s", t.ID, t.Title)
	if len(takes) > 0 {
		r.moveChecks(parent.ID, t, takes)
	}
	switch {
	case parent == nil:
		e.say("NEW %s%s", t.ID, ownNote(own))
	default:
		if w := r.focusFollowUp(parent, t); w != "" {
			e.say("NEW %s follow-up of %s, FOCUSED: it starts first once %s lands (%s waits on it)%s", t.ID, parent.ID, parent.ID, w, ownNote(own))
		} else {
			e.say("NEW %s follow-up of %s: it starts once %s lands%s", t.ID, parent.ID, parent.ID, ownNote(own))
		}
	}
	if len(takes) > 0 {
		e.say("MOVED %s from %s to %s: %s lands without them, %s must pass them", strings.Join(takes, ","), parent.ID, t.ID, parent.ID, t.ID)
	}
	if n := r.limitNote(t); n != "" {
		e.say("%s", n)
	}
	e.vocabNotes(r, before, []*Ticket{t})
	noRunNote(e, t)
	e.autoConduct(r)
	return 0
}

// splitList reads "a,b" or a JSON list '["a","b"]'. Agents write either; read as plain text, a JSON list became
// paths with brackets and quotes in them that matched nothing.
func splitList(s string) []string {
	var out []string
	if s = strings.TrimSpace(s); strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		if json.Unmarshal([]byte(s), &out) == nil {
			return out
		}
		s = s[1 : len(s)-1]
	}
	for _, p := range strings.Split(s, ",") {
		if p = strings.Trim(strings.TrimSpace(p), `"'`); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// noRunNote says which acceptance lines have no command: they go to a reviewer, which is easy to miss when a
// line reads like a check ("make check passes").
func noRunNote(e *Env, ts ...*Ticket) {
	var lines []string
	for _, t := range ts {
		for i, c := range t.Accept {
			if c.Run == "" {
				id := c.ID
				if id == "" {
					id = "a" + strconv.Itoa(i+1)
				}
				lines = append(lines, t.ID+" "+id)
			}
		}
	}
	if len(lines) > 0 {
		e.say("NOTE no run, so a reviewer checks it: %s. To make one a check: swairm ticket set <id> accept.<line>.run=\"cmd\"", strings.Join(lines, ", "))
	}
}

func ticketImport(e *Env, r *Repo, args []string) int {
	replace := false
	var paths []string
	for _, a := range args {
		if a == "--replace" {
			replace = true
		} else {
			paths = append(paths, a)
		}
	}
	if len(paths) == 0 {
		return e.usage(ticketUsage["import"])
	}
	var files []string
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			fs, _ := filepath.Glob(filepath.Join(p, "*.json"))
			files = append(files, fs...)
		} else {
			files = append(files, p)
		}
	}
	rc := 0
	for _, f := range files {
		if f == "-" {
			if importReader(e, r, e.in(), "stdin", replace) != 0 {
				rc = 1
			}
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			e.say("ERROR %v", err)
			rc = 1
			continue
		}
		if importReader(e, r, fh, f, replace) != 0 {
			rc = 1
		}
		fh.Close()
	}
	return rc
}

func importReader(e *Env, r *Repo, rd interface{ Read([]byte) (int, error) }, name string, replace bool) int {
	badFile := func(err error) int {
		return e.fail(fmt.Errorf("%s: %v (a ticket file's keys: swairm ticket schema)", name, err))
	}
	var raw json.RawMessage
	if err := json.NewDecoder(rd).Decode(&raw); err != nil {
		return badFile(err)
	}
	var ts []*Ticket
	switch {
	case len(raw) > 0 && raw[0] == '[':
		if err := json.Unmarshal(raw, &ts); err != nil {
			return badFile(err)
		}
	default:
		var plan struct {
			Milestone string    `json:"milestone"`
			Tasks     []*Ticket `json:"tasks"`
		}
		if json.Unmarshal(raw, &plan) == nil && plan.Tasks != nil {
			for _, t := range plan.Tasks {
				if t.Milestone == "" {
					t.Milestone = plan.Milestone
				}
			}
			ts = plan.Tasks
		} else {
			var t Ticket
			if err := json.Unmarshal(raw, &t); err != nil {
				return badFile(err)
			}
			ts = []*Ticket{&t}
		}
	}
	added, bad := 0, 0
	var ok []*Ticket
	before := r.vocab(r.all())
	v := before.clone()
	owner := ownerSession(e.identity(r))
	for _, t := range ts {
		if bool(t.Watch) && !owner {
			t.Watch = false
			e.say("NOTE %s: watch is the owner's to set, left off", t.ID)
		}
		if t.State == Away { // no machine builds it for this repository: only a part that is sent makes a ticket away
			t.State = Open
		}
		if err := r.refuseGateChecks(t); err != nil {
			e.say("SKIP %v", err)
			bad++
			continue
		}
		if err := r.tidy(t, &v); err != nil {
			e.say("SKIP %s: %v", t.ID, err)
			bad++
			continue
		}
		if err := r.addTicket(t, replace); err != nil {
			e.say("SKIP %v", err)
			bad++
			continue
		}
		added++
		ok = append(ok, t)
	}
	e.say("IMPORTED %d from %s%s", added, filepath.Base(name), map[bool]string{true: fmt.Sprintf(" (%d skipped)", bad)}[bad > 0])
	for _, t := range ok {
		if n := r.limitNote(t); n != "" {
			e.say("%s (%s)", n, t.ID)
		}
	}
	e.vocabNotes(r, before, ok)
	noRunNote(e, ok...)
	if added > 0 {
		e.autoConduct(r)
	}
	if bad > 0 {
		return 1
	}
	return 0
}

func ticketExport(e *Env, r *Repo, args []string) int {
	if len(args) != 1 {
		return e.usage(ticketUsage["export"])
	}
	if err := os.MkdirAll(args[0], 0o755); err != nil {
		return e.fail(err)
	}
	n := 0
	for _, t := range r.all() {
		if err := writeJSON(filepath.Join(args[0], t.ID+".json"), t); err != nil {
			return e.fail(err)
		}
		n++
	}
	e.say("EXPORTED %d to %s", n, args[0])
	return 0
}

func ticketList(e *Env, r *Repo, args []string) int {
	var state, ms, epic, label, typ string
	showAll := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--all":
			showAll = true
		case "--state":
			if i+1 < len(args) {
				state = args[i+1]
				i++
			}
		case "--milestone", "-m", "--epic", "--label", "--type":
			if i+1 >= len(args) {
				return e.usage("ticket list: " + args[i] + " needs a value")
			}
			switch v := args[i+1]; args[i] {
			case "--epic":
				epic = v
			case "--label":
				label = slug(v)
			case "--type":
				typ = slug(v)
			default:
				ms = v
			}
			i++
		default:
			return e.usage(ticketUsage["list"])
		}
	}
	ts := r.all()
	idx := byID(ts)
	sortTickets(ts)
	n := 0
	for _, t := range ts {
		s := shown(t, idx)
		if state != "" && s != state || ms != "" && t.Milestone != ms || epic != "" && !strings.EqualFold(t.Epic, epic) ||
			typ != "" && t.Type != typ || label != "" && !slices.Contains(t.Labels, label) && !slices.Contains(areasOf(t, r.Cfg.Areas), label) {
			continue
		}
		if state == "" && !showAll && (s == Landed || s == Cancelled) {
			continue
		}
		extra := ""
		if s == Building {
			extra = " (heard " + ago(r.heard(t.ID)) + " ago)"
		}
		if s == "waiting" {
			extra = " (deps " + strings.Join(t.Deps, ",") + ")"
		}
		if s == Hold && t.HoldReason != "" {
			extra = " (" + t.HoldReason + ")"
		}
		if s == Away {
			extra = " (on " + t.On + t.there() + ")"
		}
		e.say("%-10s %-8s p%d %-4s %s%s", t.ID, s, prio(t), t.Milestone, t.Title, extra)
		n++
	}
	if n == 0 {
		e.say("NONE")
	}
	return 0
}

// there says how an away ticket is on its machine, as last seen: ": building, heard 3m ago". "" when it is not
// known yet.
func (t *Ticket) there() string {
	x := t.There
	if x == nil {
		return ""
	}
	s := ": " + cmp.Or(x.Shown, x.State)
	if x.State == Building && !x.Heard.IsZero() {
		s += ", heard " + ago(time.Since(x.Heard)) + " ago"
	}
	return s
}

func ticketSet(e *Env, r *Repo, args []string) int {
	if len(args) < 2 {
		return e.usage(ticketUsage["set"])
	}
	id := args[0]
	force := false
	var kvs []string
	for _, a := range args[1:] {
		if a == "--force" {
			force = true
		} else {
			kvs = append(kvs, a)
		}
	}
	args = append([]string{id}, kvs...)
	var changed, own []string
	wasState := ""
	hs := r.holders()
	who := e.identity(r)
	before := r.vocab(r.all())
	voc := before.clone()
	after, err := r.update(id, func(t *Ticket) error {
		reason, setHold := "", false
		wasState = t.State
		for _, kv := range args[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("expected key=value, got %q", kv)
			}
			switch k {
			case "state":
				if v == "ready" {
					v = Open
				}
				if !validState(v) {
					return fmt.Errorf("unknown state %q", v)
				}
				if t.State == Away {
					return fmt.Errorf("REFUSED %s is built on %s: its state is kept there until it is back", t.ID, t.On)
				}
				if v == Away {
					return errors.New("REFUSED away is not set by hand: a ticket is away while another machine builds it")
				}
				if t.Merges != "" && v != t.State { // the tickets of a part are landed with its merge ticket (parthome.go)
					if v == Landed && !r.isAncestor(t.Merges, "refs/heads/"+r.Cfg.Base) {
						return fmt.Errorf("REFUSED %s merges %s, which %s does not hold: swairm done lands it, with the line in it", t.ID, short(t.Merges), r.Cfg.Base)
					}
					if i := slices.IndexFunc(r.parts(), func(p partMark) bool { return p.Merge == t.ID }); v == Cancelled && i >= 0 {
						return fmt.Errorf("REFUSED %s merges the part built on %s, whose tickets wait for it: put it on hold instead (state=hold reason=...)", t.ID, r.parts()[i].On)
					}
				}
				setHold = v == Hold && t.State != Hold || v == Hold && t.HoldReason == ""
				t.State, t.HandedOver = v, time.Time{}
				if v == Open { // a fresh start: no back-off left from earlier agents
					t.Attempts, t.NotBefore = 0, time.Time{}
				}
				if v == Landed && t.LandedAt.IsZero() {
					t.LandedAt = time.Now()
				}
			case "reason", "hold_reason":
				reason = strings.TrimSpace(v)
			case "title":
				t.Title = v
			case "priority":
				t.Priority, _ = strconv.Atoi(v)
			case "milestone":
				t.Milestone = v
			case "epic":
				t.Epic = v
			case "type":
				t.Type = v
			case "labels":
				t.Labels = splitList(v)
			case "labels+":
				t.Labels = append(t.Labels, splitList(v)...)
			case "labels-":
				drop := slugs(splitList(v))
				t.Labels = slices.DeleteFunc(slugs(t.Labels), func(l string) bool { return slices.Contains(drop, l) })
			case "deps":
				t.Deps = splitList(v)
			case "read":
				t.Read = splitList(v)
			case "undoes":
				t.Undoes = splitList(v)
			case "scope":
				had := map[string]bool{}
				for _, s := range t.Scope {
					had[s] = true
				}
				for _, s := range splitList(v) {
					if o := r.ownsInside(s, t.ID, hs); live(t) && !had[s] && !force && o != "" {
						return fmt.Errorf("OVERLAP %s is being built by %s: two builders would edit it. Let %s finish first (deps=%s on a follow-up ticket), or ask %s to make the change (swairm msg %s). --force adds it anyway", s, o, o, o, o, o)
					}
				}
				t.Scope = splitList(v)
			case "brief":
				t.Brief = v
			case "review":
				t.Review = Flag(v == "true" || v == "yes" || v == "1")
			case "watch":
				// The owner's notifications: every event about the ticket is sent to them, whatever they ticked.
				if !ownerSession(who) {
					return errors.New("REFUSED watch is the owner's to set, from the board or their own session")
				}
				t.Watch = Flag(v == "true" || v == "yes" || v == "1")
			case "model":
				t.Model = v
			case "effort_level":
				t.EffortLevel = v
			case "effort":
				t.Effort = Effort(v)
			case "weight":
				t.Weight = v
			case "max_context":
				// Read by the supervisor every few seconds, so it reaches a running builder. Never by the ticket's own builder.
				if who == t.ID {
					return fmt.Errorf("a builder does not change its own context limit: swairm ask conductor \"...\"")
				}
				t.MaxContext = Size(v)
			case "attempts":
				t.Attempts, _ = strconv.Atoi(v)
				t.NotBefore = time.Time{}
			default:
				// accept.a3.run="cmd" or accept.a3.text="words": one acceptance line is corrected in place, on the
				// record. An empty run hands the line to a reviewer. Never by the ticket's own builder.
				p := strings.Split(k, ".")
				if p[0] != "accept" {
					// Any other key is the ticket's own: kept as written, an empty value removes it.
					if k == "" || knownFields[k] {
						return fmt.Errorf("REFUSED %s is kept by swairm, not set by hand", k)
					}
					setOwn(&t.Extra, k, v)
					own = append(own, k)
					continue
				}
				if len(p) != 3 || (p[2] != "run" && p[2] != "text") {
					return errors.New("unknown key " + k + " (an acceptance line: accept.<id>.run or accept.<id>.text)")
				}
				if who == t.ID {
					return fmt.Errorf("a builder does not change its own acceptance: swairm ask conductor \"...\"")
				}
				var c *Check
				for i := range t.Accept {
					if t.Accept[i].ID == p[1] {
						c = &t.Accept[i]
					}
				}
				if p[2] == "text" && v == "" {
					return errors.New("an acceptance line needs its text")
				}
				if p[2] == "run" && r.isGate(v) && t.Merges == "" {
					return r.refuseGateChecks(&Ticket{ID: t.ID, Accept: Checks{{ID: p[1], Run: v}}})
				}
				was := "(new line)"
				if c == nil { // a new line, only as the next id (a typo must not add one); its text is the command
					if next := nextCheckID(t); p[1] != next || v == "" {
						return fmt.Errorf("no acceptance line %s on %s (add one: accept.%s.run=\"cmd\")", p[1], t.ID, next)
					}
					t.Accept = append(t.Accept, Check{ID: p[1], Text: v})
					c = &t.Accept[len(t.Accept)-1]
				} else if p[2] == "run" {
					was = c.Run
				} else {
					was = c.Text
				}
				if p[2] == "run" {
					c.Run = v
				} else {
					c.Text = v
				}
				t.Results, t.ResultsFor = nil, "" // checks run again with the new line
				t.Log = append(t.Log, Note{At: time.Now(), Text: fmt.Sprintf("%s changed accept %s %s, was: %s", who, p[1], p[2], was)})
				changed = append(changed, t.ID+" "+p[1])
			}
		}
		if setHold && t.State == Hold && reason == "" {
			return fmt.Errorf("HOLD needs a reason, shown on the board: swairm ticket set %s state=hold reason=\"why\"", t.ID)
		}
		if reason != "" && t.State != Hold {
			return fmt.Errorf("reason= is the hold reason: only with state=hold")
		}
		if reason != "" {
			t.HoldReason = reason
			t.Log = append(t.Log, Note{At: time.Now(), Text: who + " put it on hold: " + reason})
		}
		return r.tidy(t, &voc)
	})
	if err != nil {
		return e.fail(err)
	}
	e.vocabNotes(r, before, []*Ticket{after})
	if strings.Contains(strings.Join(args[1:], " "), "state=") {
		r.releaseLocks(id)
	}
	for _, c := range changed {
		r.event("ACCEPT %s changed by %s", c, who)
	}
	if (wasState == Hold || wasState == Cancelled) && after.State == Open {
		if b := r.liveBuilder(id, ""); b != "" {
			// its builder was told to stop but still runs: it builds on, and no second builder starts beside it
			if u, err := r.update(id, func(t *Ticket) error {
				t.State = Building
				t.dateWhy = b + " still runs: it builds on"
				return nil
			}); err == nil {
				after = u
			}
			r.send(who, id, fmt.Sprintf("RESUMED %s was released by %s: the STOP no longer holds. Build it on from where you saved.", id, who))
		} else {
			ms, _ := r.unread(id)
			for _, m := range ms {
				if strings.HasPrefix(m.Text, "STOP "+id+" ") {
					r.send(who, id, fmt.Sprintf("RESUMED %s was released by %s: the STOP above no longer holds. Build it.", id, who))
					break
				}
			}
		}
	}
	if wasState == Building && (after.State == Hold || after.State == Cancelled) {
		why := ""
		if after.HoldReason != "" {
			why = ": " + after.HoldReason
		}
		r.send(who, id, fmt.Sprintf("STOP %s was put %s by %s%s. swairm save \"where you got to\", then end.", id, map[string]string{Hold: "on hold", Cancelled: "cancelled"}[after.State], who, why))
		r.event("%s %s by %s%s", strings.ToUpper(after.State), id, who, why)
	}
	if len(changed) > 0 {
		if t, err := r.load(id); err == nil && live(t) {
			r.send(who, id, "ACCEPTANCE CHANGED on your ticket: run swairm ticket show "+id+" and check against it; swairm done runs the checks again")
		}
	}
	e.say("SET %s %s%s", id, strings.Join(args[1:], " "), ownNote(own))
	if n := r.limitNote(after); n != "" && slices.ContainsFunc(args[1:], func(kv string) bool { return strings.HasPrefix(kv, "max_context=") }) {
		e.say("%s", n)
	}
	return 0
}

// ownNote names the keys a command took as the ticket's own, so a mistyped key of swairm's is seen at once.
func ownNote(own []string) string {
	if len(own) == 0 {
		return ""
	}
	return " (the ticket's own: " + strings.Join(own, ", ") + ")"
}

// ownNames are a document's own keys in order.
func ownNames(own map[string]json.RawMessage) []string {
	ks := make([]string, 0, len(own))
	for k := range own {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
