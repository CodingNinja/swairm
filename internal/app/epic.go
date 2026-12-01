package app

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Epic is a feature that tickets belong to ("web-app"). Its record holds the name people read; a ticket that
// names an epic with no record creates one, and an epic only tickets name (the kit's "E9") is listed all the same.
// It is a document like a ticket: any key swairm does not read is the epic's own and is kept as written.
type Epic struct {
	ID      string    `json:"id"`
	Title   string    `json:"title,omitempty"`
	Brief   string    `json:"brief,omitempty"`
	Created time.Time `json:"created,omitzero"`
	// BriefBy is "ai" when the on-device model wrote the brief from the epic's title and its tickets' titles, and
	// BriefFrom is what it wrote it from (featureText's key): a change rewrites it. A brief a person gives clears both.
	BriefBy   string `json:"brief_by,omitempty"`
	BriefFrom string `json:"brief_from,omitempty"`

	Extra map[string]json.RawMessage `json:"-"` // the epic's own keys
}

type epicAlias Epic

var epicFields = jsonKeys(reflect.TypeOf(Epic{}), map[string]bool{})

func (ep *Epic) UnmarshalJSON(b []byte) error {
	var a epicAlias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	*ep = Epic(a)
	ep.Extra = ownKeys(b, epicFields)
	return nil
}

func (ep Epic) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(epicAlias(ep))
	if err != nil {
		return b, err
	}
	return withOwnKeys(b, ep.Extra)
}

// List is a list of words that also reads "a,b" (agents write either).
type List []string

func (l *List) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*l = splitList(s)
		return nil
	}
	var xs []string
	if err := json.Unmarshal(b, &xs); err != nil {
		return err
	}
	*l = xs
	return nil
}

var slugBad = regexp.MustCompile(`[^a-z0-9._-]+`)

// slug makes a label or type out of what was written: "Web App" -> "web-app".
func slug(s string) string {
	return strings.Trim(slugBad.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-.")
}

func slugs(xs []string) List {
	var out List
	seen := map[string]bool{}
	for _, x := range xs {
		if s := slug(x); s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (r *Repo) epicFile(id string) string { return r.p("epics", id+".json") }

func (r *Repo) epicRecords() []Epic {
	var es []Epic
	for _, f := range listJSON(r.p("epics")) {
		var e Epic
		if readJSON(f, &e) == nil && e.ID != "" {
			es = append(es, e)
		}
	}
	return es
}

// epics is every epic: the records, then those only tickets name, in the order tickets first use them.
func (r *Repo) epics(ts []*Ticket) []Epic {
	es := r.epicRecords()
	sort.Slice(es, func(i, j int) bool { return es[i].Created.Before(es[j].Created) })
	have := map[string]bool{}
	for _, e := range es {
		have[strings.ToLower(e.ID)] = true
	}
	for _, t := range ts {
		if k := strings.ToLower(t.Epic); t.Epic != "" && !have[k] {
			have[k] = true
			es = append(es, Epic{ID: t.Epic})
		}
	}
	return es
}

// vocab is what a repository's tickets already use, so a new word can be pointed out before it splits a group
// ("ui" and "frontend").
type vocab struct {
	epics  map[string]string // lower-case id -> id
	labels map[string]int
	types  map[string]int
}

func (r *Repo) vocab(ts []*Ticket) vocab {
	v := vocab{epics: map[string]string{}, labels: map[string]int{}, types: map[string]int{}}
	for _, e := range r.epics(ts) {
		v.epics[strings.ToLower(e.ID)] = e.ID
	}
	for _, t := range ts {
		for _, l := range t.Labels {
			v.labels[l]++
		}
		if t.Type != "" {
			v.types[t.Type]++
		}
	}
	return v
}

// epicID resolves an epic as written to the one in use ("WEB-APP", "Web App" for web-app), or to the id and title
// a new one gets: a lower-case id, with what was written as its title when that differs.
func epicID(raw string, v *vocab) (id, title string, isNew bool, err error) {
	raw = strings.TrimSpace(raw)
	if have, ok := v.epics[strings.ToLower(raw)]; ok {
		return have, "", false, nil
	}
	if have, ok := v.epics[slug(raw)]; ok {
		return have, "", false, nil
	}
	if id = slug(raw); id == "" {
		return "", "", false, fmt.Errorf("epic %q has no letters or digits", raw)
	}
	if id != raw {
		title = raw
	}
	return id, title, true, nil
}

// ensureEpic writes an epic's record when it has none.
func (r *Repo) ensureEpic(id, title, brief string, v *vocab) error {
	v.epics[strings.ToLower(id)] = id
	if _, err := os.Stat(r.epicFile(id)); err == nil {
		return nil
	}
	return withLock(r.p("epics", id+".lock"), func() error {
		if _, err := os.Stat(r.epicFile(id)); err == nil {
			return nil
		}
		return writeJSON(r.epicFile(id), Epic{ID: id, Title: title, Brief: brief, Created: time.Now()})
	})
}

// tidy normalises a ticket's epic, type and labels and makes sure its epic has a record. An epic named with other
// capitals (e9 for E9, WEB-APP for web-app) is the existing one. A ticket cannot make a new epic: a feature needs a
// description, so it is made first with epic new.
func (r *Repo) tidy(t *Ticket, v *vocab) error {
	if err := tidySizing(t); err != nil {
		return err
	}
	t.Type = slug(t.Type)
	t.Labels = slugs(t.Labels)
	raw := strings.TrimSpace(t.Epic)
	if raw == "" {
		t.Epic = ""
		return nil
	}
	id, _, isNew, err := epicID(raw, v)
	if err != nil {
		return err
	}
	if isNew {
		return fmt.Errorf("REFUSED epic %q is a new feature, which needs a description. Make it first: swairm epic new %q --brief \"what it is for\"%s", raw, raw, inUse(keys(v.epics)))
	}
	t.Epic = id
	return r.ensureEpic(id, "", "", v)
}

// vocabNotes tells the agent that wrote tickets which labels and types are new, once each, with the ones
// already in use: reusing one keeps the board's groups whole.
func (e *Env) vocabNotes(r *Repo, before vocab, ts []*Ticket) {
	var labels, types []string
	seen := map[string]bool{}
	for _, t := range ts {
		for _, l := range t.Labels {
			if before.labels[l] == 0 && !seen["l:"+l] {
				seen["l:"+l] = true
				labels = append(labels, l)
			}
		}
		if t.Type != "" && before.types[t.Type] == 0 && !seen["t:"+t.Type] {
			seen["t:"+t.Type] = true
			types = append(types, t.Type)
		}
	}
	if len(labels) > 0 {
		e.say("NEW LABEL %s%s. Reuse one that means the same: swairm ticket set <id> labels=...", strings.Join(labels, ", "), inUse(byCount(before.labels)))
	}
	if len(types) > 0 {
		e.say("NEW TYPE %s%s", strings.Join(types, ", "), inUse(byCount(before.types)))
	}
}

func keys(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func byCount(m map[string]int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return m[out[i]] > m[out[j]] || m[out[i]] == m[out[j]] && out[i] < out[j] })
	return out
}

func inUse(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	more := ""
	if len(xs) > 15 {
		more = fmt.Sprintf(" +%d", len(xs)-15)
		xs = xs[:15]
	}
	return " (in use: " + strings.Join(xs, ", ") + more + ")"
}

// areasOf names the swairm.json areas a ticket's scope touches ("ui": ["web/ui/**"]), so tickets are grouped by
// where their code lives with nobody labelling them.
func areasOf(t *Ticket, areas map[string][]string) []string {
	var out []string
	for name, globs := range areas {
	scan:
		for _, g := range globs {
			for _, s := range t.Scope {
				if scopesOverlap(g, s) {
					out = append(out, name)
					break scan
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func cmdEpic(e *Env, r *Repo, args []string) int {
	const use = `epic new <id or "Name"> --brief B [--title T] | list | set <id> title=... brief=... | merge <from> <into>`
	if len(args) == 0 {
		return e.usage(use)
	}
	switch args[0] {
	case "list", "ls":
		ts := r.all()
		done, total := map[string]int{}, map[string]int{}
		for _, t := range ts {
			if t.Epic != "" && t.State != Cancelled {
				total[t.Epic]++
				if t.State == Landed {
					done[t.Epic]++
				}
			}
		}
		es := r.epics(ts)
		for _, ep := range es {
			e.say("%-14s %-7s landed  %s", ep.ID, fmt.Sprintf("%d/%d", done[ep.ID], total[ep.ID]), ep.Title)
		}
		v := r.vocab(ts)
		if len(es) == 0 {
			e.say("NONE")
		}
		if xs := byCount(v.labels); len(xs) > 0 {
			e.say("LABELS %s", strings.Join(xs, ", "))
		}
		if xs := byCount(v.types); len(xs) > 0 {
			e.say("TYPES %s", strings.Join(xs, ", "))
		}
		return 0
	case "new":
		if len(args) < 2 {
			return e.usage(use)
		}
		var title, brief string
		for i := 2; i < len(args); i++ {
			if i+1 >= len(args) {
				return e.usage(use)
			}
			switch args[i] {
			case "--title":
				title = strings.TrimSpace(args[i+1])
			case "--brief":
				brief = strings.TrimSpace(args[i+1])
			default:
				return e.usage(use)
			}
			i++
		}
		ts := r.all()
		v := r.vocab(ts)
		id, named, isNew, err := epicID(args[1], &v)
		if err != nil {
			return e.fail(err)
		}
		if isNew && brief == "" {
			return e.fail(fmt.Errorf("REFUSED a feature needs a description: swairm epic new %q --brief \"what it is for\"", args[1]))
		}
		if !isNew {
			if err := r.ensureEpic(id, "", "", &v); err != nil {
				return e.fail(err)
			}
			if title != "" || brief != "" {
				if err := r.setEpic(id, ts, "title="+title, "brief="+brief); err != nil {
					return e.fail(err)
				}
				e.say("EPIC %s exists, updated", id)
			} else {
				e.say("EPIC %s exists", id)
			}
			return 0
		}
		if title == "" {
			title = named
		}
		if err := r.ensureEpic(id, title, brief, &v); err != nil {
			return e.fail(err)
		}
		e.say("NEW EPIC %s", id)
		return 0
	case "merge":
		if len(args) != 3 {
			return e.usage(use)
		}
		n, into, err := r.mergeEpic(args[1], args[2])
		if err != nil {
			return e.fail(err)
		}
		r.event("EPIC %s merged into %s (%d tickets)", args[1], into, n)
		e.say("MERGED %s into %s: %d tickets", args[1], into, n)
		return 0
	case "set":
		if len(args) < 3 {
			return e.usage(use)
		}
		if err := r.setEpic(args[1], r.all(), args[2:]...); err != nil {
			return e.fail(err)
		}
		e.say("SET %s", strings.Join(args[1:], " "))
		return 0
	}
	return e.usage(use)
}

// setEpic changes an epic's title or brief; an epic only tickets name gets its record here. Empty values are
// skipped (epic new passes both).
func (r *Repo) setEpic(id string, ts []*Ticket, kvs ...string) error {
	var ep *Epic
	for _, x := range r.epics(ts) {
		if strings.EqualFold(x.ID, id) {
			ep = &x
			break
		}
	}
	if ep == nil {
		return fmt.Errorf("no epic %s (swairm epic new %s --brief \"...\")", id, id)
	}
	return withLock(r.p("epics", ep.ID+".lock"), func() error {
		var cur Epic
		if readJSON(r.epicFile(ep.ID), &cur) != nil {
			cur = Epic{ID: ep.ID, Created: time.Now()}
		}
		for _, kv := range kvs {
			k, val, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("expected key=value, got %q", kv)
			}
			switch k {
			case "title":
				if val != "" {
					cur.Title = val
				}
			case "brief":
				if val != "" {
					cur.Brief, cur.BriefBy, cur.BriefFrom = val, "", ""
				}
			default: // any other key is the epic's own; an empty value removes it
				if k == "" || epicFields[k] {
					return fmt.Errorf("REFUSED %s is kept by swairm, not set by hand", k)
				}
				setOwn(&cur.Extra, k, val)
			}
		}
		return writeJSON(r.epicFile(ep.ID), cur)
	})
}

func (v vocab) clone() vocab {
	c := vocab{epics: map[string]string{}, labels: v.labels, types: v.types}
	for k, x := range v.epics {
		c.epics[k] = x
	}
	return c
}

// mergeEpic moves every ticket of one epic to another and drops the first's record: one feature planned under two
// ids. The kept epic takes the other's title or brief when it has none (a brief a person wrote).
func (r *Repo) mergeEpic(from, into string) (int, string, error) {
	ts := r.all()
	var f, i *Epic
	for _, x := range r.epics(ts) {
		if strings.EqualFold(x.ID, from) {
			f = &x
		} else if strings.EqualFold(x.ID, into) {
			i = &x
		}
	}
	if f == nil || i == nil {
		return 0, "", fmt.Errorf("both epics must exist (swairm epic list): %s, %s", from, into)
	}
	n := 0
	for _, t := range ts {
		if t.Epic != f.ID {
			continue
		}
		if _, err := r.update(t.ID, func(t *Ticket) error { t.Epic = i.ID; return nil }); err != nil {
			return n, i.ID, err
		}
		n++
	}
	// An AI brief is not carried over: the kept epic's is written again from its tickets.
	fBrief := map[bool]string{true: f.Brief}[f.BriefBy != "ai"]
	if f.Title != "" && i.Title == "" || fBrief != "" && i.Brief == "" {
		if err := r.setEpic(i.ID, ts, "title="+map[bool]string{true: f.Title}[i.Title == ""], "brief="+map[bool]string{true: fBrief}[i.Brief == ""]); err != nil {
			return n, i.ID, err
		}
	}
	os.Remove(r.epicFile(f.ID))
	os.Remove(r.p("epics", f.ID+".lock"))
	return n, i.ID, nil
}
