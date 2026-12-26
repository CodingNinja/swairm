package app

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---- file ownership ----

type fileLock struct {
	Path   string    `json:"path"`
	Ticket string    `json:"ticket"`
	At     time.Time `json:"at"`
}

func (r *Repo) lockFile(path string) string {
	return r.p("locks", fmt.Sprintf("%x.json", sha1.Sum([]byte(path))))
}

func live(t *Ticket) bool { return t != nil && (t.State == Building || t.State == InReview) }

// handOverHold: how long a ticket whose builder handed over keeps its files while no builder has taken it up
// (the agents are off, or it cannot start).
const handOverHold = 30 * time.Minute

// handedOver: its builder ended at its context limit and the next one has not started. That is the same work going
// on, not a failed try: until the next builder starts, the ticket keeps its files and starts before anything else
// (decision 0070). Once a ticket one command from landing went back to ready with a four-minute back-off and its
// files free: another ticket took one of them ten seconds later, three more followed, and it sat ready for an hour.
func handedOver(t *Ticket) bool {
	return t != nil && t.State == Open && !t.HandedOver.IsZero() && time.Since(t.HandedOver) < handOverHold
}

// holding: the ticket's scope and locks keep other tickets off its files. A merge ticket's never do: it changes what
// a whole line changed (merge.go).
func holding(t *Ticket) bool { return (live(t) || handedOver(t)) && t.Merges == "" }

var (
	globMu    sync.Mutex
	globCache = map[string]*regexp.Regexp{}
)

// match reports whether path matches a scope entry: a glob (** crosses directories) or a plain path/dir.
func match(pattern, path string) bool {
	pattern = strings.TrimPrefix(pattern, "./")
	if !strings.ContainsAny(pattern, "*?[") {
		p := strings.TrimSuffix(pattern, "/")
		return path == p || strings.HasPrefix(path, p+"/")
	}
	globMu.Lock()
	defer globMu.Unlock()
	re, ok := globCache[pattern]
	if !ok {
		var b strings.Builder
		b.WriteString("^")
		for i := 0; i < len(pattern); i++ {
			c := pattern[i]
			switch {
			case c == '*' && i+1 < len(pattern) && pattern[i+1] == '*':
				b.WriteString(".*")
				i++
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					b.WriteString("/?")
					i++
				}
			case c == '*':
				b.WriteString("[^/]*")
			case c == '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(string(c)))
			}
		}
		b.WriteString("$")
		re = regexp.MustCompile(b.String())
		globCache[pattern] = re
	}
	return re.MatchString(path)
}

// owner returns the live ticket (other than except) that owns path, by lock or by scope.
func (r *Repo) owner(path, except string) string { return r.ownerIn(path, except, r.holders()) }

// holders is who holds files: the live tickets and those handed over (holding), and for each the unfinished tickets it waits on. A live ticket's
// scope and locks give way to a ticket it waits on: one of its deps or theirs, or one its builder waits for (wait
// landed: or ticket:). That one lands first in any case, and the waiter takes its change when it rebases. Without
// this a building ticket that needed another landed kept it from starting when their scopes shared a file: each
// waited on the other, and six lanes sat behind the pair for hours.
type holders struct {
	live  []*Ticket
	after map[string]map[string]bool // live ticket: the tickets it waits on
}

// holds says whether holder's files keep asker off them. Two tickets that each wait on the other both hold: a ring
// is a deadlock to report, not a licence for both to edit the file.
func (h holders) holds(holder, asker string) bool {
	return holder != asker && (!h.after[holder][asker] || h.after[asker][holder])
}

func (r *Repo) holders() holders { return r.holdersOf(r.all()) }

func (r *Repo) holdersOf(ts []*Ticket) holders {
	h := holders{after: map[string]map[string]bool{}}
	on := map[string][]string{}
	for _, w := range r.countingWaits() {
		for _, c := range w.Conds {
			if k, v, _ := strings.Cut(c, ":"); k == "landed" || k == "ticket" {
				on[w.Who] = append(on[w.Who], v)
			}
		}
	}
	for _, t := range ts {
		if !holding(t) {
			continue
		}
		h.live = append(h.live, t)
		seeds := append(append([]string{}, t.Deps...), on[t.ID]...)
		if len(seeds) == 0 {
			continue
		}
		after := closure(ts, func(x *Ticket) bool { return x.ID != t.ID && contains(seeds, x.ID) })
		delete(after, t.ID)
		if len(after) > 0 {
			h.after[t.ID] = after
		}
	}
	return h
}

func (r *Repo) ownerIn(path, except string, h holders) string {
	if r.neverLocked(path) { // shared, ignored or generated
		return ""
	}
	for _, k := range append([]string{path}, ancestors(path)...) { // the file's own lock, then directory locks
		var l fileLock
		if readJSON(r.lockFile(k), &l) == nil && h.holds(l.Ticket, except) {
			if t, _ := r.load(l.Ticket); holding(t) {
				return l.Ticket
			}
		}
	}
	// Scope: a live ticket owns the files its scope names, unless the asking ticket's scope names them too.
	// Then the first to save takes the file (its lock, above) and the other waits: never both, never a deadlock.
	var mine bool
	for _, t := range h.live {
		if t.ID == except {
			for _, s := range t.Scope {
				mine = mine || match(s, path)
			}
		}
	}
	if mine {
		return ""
	}
	for _, t := range h.live {
		if !h.holds(t.ID, except) {
			continue
		}
		for _, s := range t.Scope {
			if match(s, path) {
				return t.ID
			}
		}
	}
	return ""
}

// claimFiles takes locks on paths for id, or returns the paths another live ticket owns.
func (r *Repo) claimFiles(id string, paths []string) (busy map[string]string) {
	withLock(r.p("files.lock"), func() error { busy = r.claimFilesLocked(id, paths); return nil })
	return busy
}

func (r *Repo) claimFilesLocked(id string, paths []string) (busy map[string]string) {
	busy = map[string]string{}
	h := r.holders()
	for _, p := range paths {
		if o := r.ownerIn(p, id, h); o != "" {
			busy[p] = o
		}
	}
	if len(busy) > 0 {
		return busy
	}
	keep := map[string]bool{}
	for _, p := range r.lockTargets(id, paths, h) {
		keep[p] = true
		var l fileLock
		if readJSON(r.lockFile(p), &l) != nil || l.Ticket != id {
			_ = writeJSON(r.lockFile(p), fileLock{Path: p, Ticket: id, At: time.Now()})
		}
	}
	// A file it no longer changes (the change was undone) is given back: that is how a builder gives way.
	for _, f := range listJSON(r.p("locks")) {
		var l fileLock
		if readJSON(f, &l) == nil && l.Ticket == id && !keep[l.Path] {
			os.Remove(f)
		}
	}
	return nil
}

// takeFile locks one free path for a live ticket: a builder that waited for a file gets it, not the next waiter.
func (r *Repo) takeFile(id, path string) bool {
	got := false
	withLock(r.p("files.lock"), func() error {
		if t, _ := r.load(id); live(t) && holding(t) && !r.neverLocked(path) && r.owner(path, id) == "" {
			got = writeJSON(r.lockFile(path), fileLock{Path: path, Ticket: id, At: time.Now()}) == nil
		}
		return nil
	})
	return got
}

// dirLockAt (swairm.json's dir_lock_at): a ticket that changes this many files in one directory locks the directory ("dir/") instead of each
// file, unless another live ticket already owns something in it. The repository root is never locked whole.
const dirLockAt = 6

func (r *Repo) lockTargets(id string, paths []string, h holders) []string {
	byDir := map[string][]string{}
	var dirs []string
	for _, p := range paths {
		if r.neverLocked(p) {
			continue
		}
		d := filepath.ToSlash(filepath.Dir(p))
		if byDir[d] == nil {
			dirs = append(dirs, d)
		}
		byDir[d] = append(byDir[d], p)
	}
	var out []string
	for _, d := range dirs {
		if ps := byDir[d]; len(ps) >= r.Cfg.DirLockAt && d != "." && !r.neverLocked(d+"/") && r.ownsInside(d+"/", id, h) == "" {
			out = append(out, d+"/")
		} else {
			out = append(out, ps...)
		}
	}
	return out
}

func (r *Repo) shared(p string) bool {
	for _, g := range r.Cfg.Shared {
		if match(g, p) {
			return true
		}
	}
	return false
}

// ancestors lists a path's directories as lock keys, deepest first: a/b/c.go gives a/b/, a/.
func ancestors(p string) []string {
	var out []string
	for d := filepath.ToSlash(filepath.Dir(p)); d != "." && d != "/" && d != ""; d = filepath.ToSlash(filepath.Dir(d)) {
		out = append(out, d+"/")
	}
	return out
}

// locks lists the file and directory locks of live tickets.
func (r *Repo) locks(liveTs []*Ticket) []fileLock {
	alive := map[string]bool{}
	for _, t := range liveTs {
		alive[t.ID] = true
	}
	var out []fileLock
	for _, f := range listJSON(r.p("locks")) {
		var l fileLock
		if readJSON(f, &l) == nil && alive[l.Ticket] {
			out = append(out, l)
		}
	}
	return out
}

// ownsInside returns a live ticket that holds files against id and whose scope or locks overlap entry (a path,
// directory or glob). An entry or scope that names only files swairm never locks claims nothing (neverLocked).
func (r *Repo) ownsInside(entry, id string, h holders) string {
	return r.ownsIn(entry, id, h, r.locks(h.live))
}

func (r *Repo) ownsIn(entry, id string, h holders, locks []fileLock) string {
	if r.neverLocked(entry) {
		return ""
	}
	for _, t := range h.live {
		if !h.holds(t.ID, id) {
			continue
		}
		for _, s := range t.Scope {
			if scopesOverlap(entry, s) && !r.neverLocked(s) {
				return t.ID
			}
		}
	}
	for _, l := range locks {
		if h.holds(l.Ticket, id) && scopesOverlap(entry, l.Path) && !r.neverLocked(l.Path) {
			return l.Ticket
		}
	}
	return ""
}

// filesBusy returns the live ticket that owns files in t's scope: t waits for it rather than colliding at save. A
// live ticket that waits on t does not count (holders). locks is r.locks(h.live), read once by the caller: reading
// it per ticket made the board take seconds.
func (r *Repo) filesBusy(t *Ticket, h holders, locks []fileLock) string {
	o, _ := r.filesBusyOn(t, h, locks)
	return o
}

// filesBusyOn is filesBusy with the entry of t's scope that the other ticket owns.
func (r *Repo) filesBusyOn(t *Ticket, h holders, locks []fileLock) (owner, entry string) {
	if t.Merges != "" {
		return "", ""
	}
	for _, s := range t.Scope {
		if o := r.ownsIn(s, t.ID, h, locks); o != "" {
			return o, s
		}
	}
	return "", ""
}

// scopesOverlap reports whether two scope entries (paths, directories or globs) may name a common file. It compares
// them a directory at a time and errs towards overlap: a segment with a wildcard meets a plain one it matches, two
// with wildcards meet unless the text before or after their wildcards differs, "**" meets anything from there on,
// and an entry that ends first may name a directory holding the other. So "src/*.py" and "src/x/a.ts" do not
// overlap, while "src/*" and "src/x/a.ts" do.
func scopesOverlap(a, b string) bool {
	as, bs := scopeSegs(a), scopeSegs(b)
	for i := 0; i < len(as) && i < len(bs); i++ {
		if strings.Contains(as[i], "**") || strings.Contains(bs[i], "**") {
			return true
		}
		if !segsMeet(as[i], bs[i]) {
			return false
		}
	}
	return true
}

func scopeSegs(s string) []string {
	return strings.Split(strings.TrimSuffix(strings.TrimPrefix(s, "./"), "/"), "/")
}

func cutWild(s string) (string, bool) {
	s = strings.TrimPrefix(s, "./")
	if i := strings.IndexAny(s, "*?["); i >= 0 {
		return s[:i], true
	}
	return s, false
}

// segsMeet: two path segments, either a glob, may name the same file or directory.
func segsMeet(x, y string) bool {
	wx, wy := strings.ContainsAny(x, "*?["), strings.ContainsAny(y, "*?[")
	switch {
	case !wx && !wy:
		return x == y
	case !wx:
		x, y = y, x
		fallthrough
	case !wy:
		ok, err := path.Match(x, y)
		return ok || err != nil
	case strings.ContainsAny(x+y, "["):
		return true
	}
	px, py := x[:strings.IndexAny(x, "*?")], y[:strings.IndexAny(y, "*?")]
	sx, sy := x[strings.LastIndexAny(x, "*?")+1:], y[strings.LastIndexAny(y, "*?")+1:]
	return (strings.HasPrefix(px, py) || strings.HasPrefix(py, px)) && (strings.HasSuffix(sx, sy) || strings.HasSuffix(sy, sx))
}

func (r *Repo) releaseLocks(id string) {
	for _, f := range listJSON(r.p("locks")) {
		var l fileLock
		if readJSON(f, &l) == nil && l.Ticket == id {
			os.Remove(f)
		}
	}
}

// ports gives each ticket its own block of ten ports, the same every time.
func ports(id string) int {
	h := fnv.New32a()
	h.Write([]byte(id))
	return 41000 + int(h.Sum32()%2000)*10
}

// branchOf is the branch a ticket is built on: its worktree's (kit worktrees use other names), else swarm/<id>.
func (r *Repo) branchOf(id string) string {
	if b := mustGit(r.WorktreePath(id), "symbolic-ref", "--quiet", "--short", "HEAD"); b != "" {
		return b
	}
	return r.Branch(id)
}

// ---- start ----

func cmdStart(e *Env, r *Repo, args []string) int {
	force, next := false, false
	id := ""
	for _, a := range args {
		switch a {
		case "--force":
			force = true
		case "--next":
			next = true
		default:
			id = a
		}
	}
	if id == "" && !next {
		return e.usage("start <id> | --next   (--force takes over a ticket whose builder was heard from recently)")
	}
	if next {
		var err error
		if id, err = r.claimNext(e.lent, e.leave); err != nil {
			e.say("%v", err)
			return 2
		}
	}
	t, err := r.load(id)
	if err != nil {
		return e.fail(err)
	}
	mode := "STARTED"
	switch {
	case t.State == Landed:
		e.say("ALREADY LANDED %s (%s)", id, short(t.Commit))
		return 0
	case t.State == Cancelled || t.State == Hold:
		e.say("REFUSED %s is %s", id, t.State)
		return 1
	case t.State == Away: // --force does not take it either: two machines would build it
		e.say("AWAY %s is built on %s", id, t.On)
		return 1
	case t.State == InReview && !force:
		e.say("BUSY %s is in review: nothing to build", id)
		return 3
	}
	idx := byID(r.all())
	if !next && t.State == Open && shown(t, idx) == "waiting" && !force {
		e.say("WAITING %s needs %s landed first (or start it with --force)", id, strings.Join(t.Deps, ","))
		return 1
	}
	if !next && t.State == Open && !force {
		if on := r.awaitsOn(t); on != "" {
			e.say("WAITING %s: its last builder ended waiting on %s. It starts by itself once that holds, or --force.", id, on)
			return 1
		}
		h := r.holders()
		if o := r.filesBusy(t, h, r.locks(h.live)); o != "" {
			e.say("BUSY %s: %s is building files in its scope. It starts by itself once they are free (swairm wait landed:%s), or --force.", id, o, o)
			return 3
		}
	}
	why := resumeWhy(r, t)
	t, err = r.update(id, func(t *Ticket) error {
		if t.State == Away { // sent away since it was read
			return fmt.Errorf("AWAY %s is built on %s", id, t.On)
		}
		if t.State == Building && r.heard(id) < r.stale() && !force && !next {
			return errBusy
		}
		if t.State == Building && !next { // claimNext dates its own takeovers
			t.Dates = append(t.Dates, Dated{At: time.Now().Truncate(time.Second), What: "resumed", Note: why, By: r.by()})
		}
		if t.Bounce != "" {
			mode = "BOUNCED"
		}
		t.State, t.HandedOver, t.Awaits = Building, time.Time{}, nil
		if t.Started.IsZero() {
			t.Started = time.Now()
		}
		r.touch(id)
		r.markStart(id)
		return nil
	})
	if errors.Is(err, errBusy) {
		e.say("BUSY %s: its builder was heard from %s ago. Pick another ticket (or --force if it is really gone).", id, ago(r.heard(id)))
		return 3
	}
	if err != nil {
		return e.fail(err)
	}
	wt := r.WorktreePath(id)
	if _, err := os.Stat(wt); err == nil {
		if mode == "STARTED" {
			mode = "RESUMING"
		}
	} else {
		if gerr := r.addWorktree(id); gerr != nil {
			r.unclaim(id)
			r.unmarkStart(id)
			return e.fail(gerr)
		}
	}
	if t.Merges != "" {
		if err := r.beginMerge(t); err != nil {
			r.unmarkStart(id)
			return e.fail(err)
		}
		t, _ = r.load(id)
	}
	if !e.holdStart {
		r.unmarkStart(id)
	}
	r.event("START %s %s", id, mode)
	r.card(e, t, mode, idx)
	return 0
}

var errBusy = errors.New("busy")

// unclaim gives a ticket whose builder could not be started back: only a building one, it may have gone away since.
func (r *Repo) unclaim(id string) {
	r.update(id, func(t *Ticket) error {
		if t.State == Building {
			t.State = Open
		}
		return nil
	})
}

// resumeWhy says why a building ticket is taken over: its start was cut off, or how long its builder was quiet.
func resumeWhy(r *Repo, t *Ticket) string {
	switch h := r.heard(t.ID); {
	case r.startCut(t.ID):
		return "its start was cut off by a restart"
	case h >= 1000*time.Hour:
		return "nobody was on it"
	default:
		return "its builder was last heard from " + ago(h) + " ago"
	}
}

// claimNext picks the first ready ticket and marks it building, atomically. lent: only a ticket a waiting
// builder lends its lane to (lentTo).
func (r *Repo) claimNext(lent bool, leave map[string]bool) (string, error) {
	var id string
	err := withLock(r.p("claim.lock"), func() error {
		ts := r.all()
		idx := byID(ts)
		var best *Ticket
		waiting, building, onFiles, awaiting := 0, 0, 0, 0
		h := r.holdersOf(ts)
		locks := r.locks(h.live)
		o := r.startOrder(ts)
		var to map[string]bool
		if lent {
			to, _ = r.lentTo(ts)
		}
		for _, t := range ts {
			if time.Now().Before(t.NotBefore) {
				continue
			}
			if lent && !to[t.ID] || leave[t.ID] {
				continue
			}
			switch shown(t, idx) {
			case "ready":
				if r.liveBuilder(t.ID, "") != "" { // a builder still runs on it (released from hold): never a second
					building++
					continue
				}
				if r.awaitsOn(t) != "" {
					awaiting++
					continue
				}
				if r.filesBusy(t, h, locks) != "" {
					onFiles++
					continue
				}
				if best == nil || o.before(t, best) {
					best = t
				}
			case "waiting":
				waiting++
			case Building:
				if r.heard(t.ID) >= r.stale() && (best == nil || o.before(t, best)) {
					best = t // its builder went quiet: taken over before new work of the same rank
				}
				building++
			}
		}
		if best == nil && lent {
			return fmt.Errorf("NONE ready that a waiting builder lends its lane to")
		}
		if best == nil {
			more := ""
			if awaiting > 0 {
				more = fmt.Sprintf(", %d on what their last builder waited for", awaiting)
			}
			return fmt.Errorf("NONE ready (%d waiting on deps, %d on files a building ticket owns%s, %d building)", waiting, onFiles, more, building)
		}
		id = best.ID
		why := resumeWhy(r, best)
		_, err := r.update(id, func(t *Ticket) error {
			if t.State == Away { // sent away since it was picked
				return fmt.Errorf("AWAY %s is built on %s", id, t.On)
			}
			if t.State == Building { // its builder went quiet or its start was cut off: a new one takes over
				t.Dates = append(t.Dates, Dated{At: time.Now().Truncate(time.Second), What: "resumed", Note: why, By: r.by()})
			}
			t.State, t.HandedOver, t.Awaits = Building, time.Time{}, nil
			r.touch(id)
			r.markStart(id)
			return nil
		})
		return err
	})
	return id, err
}

// startOrder is the order tickets start in (decision 0033). First a ticket whose builder handed over at its context
// limit: its work is going on and it holds its files (handedOver). Then by rank: a fix for a red base (milestone "fix", filed by
// the gate), a merge ticket, a ticket someone waits on (wait.go's awaitedSet) and its deps, the owner's focus (focus.go) and its deps,
// then the rest. Within a rank a ticket whose builder went quiet is
// taken over before new work starts. All ranks but the last are work to get through as fast as possible, so the
// ticket at the head of the longest chain of unfinished tickets waiting on it goes first, then priority; the rest go
// by priority, then by that chain. Last, id. Once both a gate's fix and a ticket a builder held a lane waiting for
// sat behind 44 other priority-1 tickets that sort first by id.
type startOrder struct {
	awaited, focused map[string]bool
	depth            map[string]int
}

func (r *Repo) startOrder(ts []*Ticket) startOrder {
	return startOrder{r.awaitedSet(ts), r.endFocusIfDone(ts), chainDepth(ts)}
}

const restRank = 4

func (o startOrder) rank(t *Ticket) int {
	switch {
	case t.Milestone == "fix":
		return 0
	case t.Merges != "":
		return 1
	case o.awaited[t.ID]:
		return 2
	case o.focused[t.ID]:
		return 3
	}
	return restRank
}

// before says whether a starts before b.
func (o startOrder) before(a, b *Ticket) bool {
	if ha, hb := handedOver(a), handedOver(b); ha != hb {
		return ha
	}
	if ra, rb := o.rank(a), o.rank(b); ra != rb {
		return ra < rb
	}
	if ra, rb := a.State == Building, b.State == Building; ra != rb {
		return ra
	}
	pa, pb, da, db := prio(a), prio(b), o.depth[a.ID], o.depth[b.ID]
	if o.rank(a) == restRank {
		pa, pb, da, db = -da, -db, -pa, -pb // the rest: priority first, then the longer chain
	}
	if da != db {
		return da > db
	}
	if pa != pb {
		return pa < pb
	}
	return a.ID < b.ID
}

// chainDepth is, for each unfinished ticket, the length of the longest chain of unfinished tickets that wait on it,
// itself included: the work that cannot start until it lands. A ticket on hold does not count as waiting.
func chainDepth(ts []*Ticket) map[string]int {
	open := map[string]bool{}
	for _, t := range ts {
		if t.State != Landed && t.State != Cancelled && t.State != Hold {
			open[t.ID] = true
		}
	}
	down := map[string][]string{}
	for _, t := range ts {
		if open[t.ID] {
			for _, d := range t.Deps {
				down[d] = append(down[d], t.ID)
			}
		}
	}
	out := map[string]int{}
	var depth func(id string) int
	depth = func(id string) int {
		if n, ok := out[id]; ok {
			return n
		}
		out[id] = 1 // a ring of deps stops here
		n := 0
		for _, c := range down[id] {
			n = max(n, depth(c))
		}
		out[id] = 1 + n
		return 1 + n
	}
	for id := range open {
		depth(id)
	}
	return out
}

// nextUp is the ready tickets in the order they start, as the board shows them.
func (r *Repo) nextUp(ts []*Ticket) []string {
	o := startOrder{r.awaitedSet(ts), func() map[string]bool { _, f := r.focus(ts); return f }(), chainDepth(ts)}
	idx := byID(ts)
	var ready []*Ticket
	for _, t := range ts {
		if shown(t, idx) == "ready" {
			ready = append(ready, t)
		}
	}
	sort.SliceStable(ready, func(i, j int) bool { return o.before(ready[i], ready[j]) })
	var out []string
	for _, t := range ready {
		out = append(out, t.ID)
	}
	return out
}

func short(sha string) string {
	if len(sha) > 9 {
		return sha[:9]
	}
	return sha
}

// card is everything a builder needs, and nothing else.
func (r *Repo) card(e *Env, t *Ticket, mode string, idx map[string]*Ticket) {
	wt := r.WorktreePath(t.ID)
	e.say("%s %s: %s", mode, t.ID, t.Title)
	if t.Bounce != "" {
		e.say("BOUNCED (%d): %s", t.Bounces, t.Bounce)
	}
	e.say("worktree %s  branch %s  base %s  ports %d-%d", wt, r.branchOf(t.ID), r.Cfg.Base, ports(t.ID), ports(t.ID)+9)
	if t.Model != "" {
		e.say("model %s", t.Model)
	}
	if t.Brief != "" {
		e.say("brief: %s", t.Brief)
	}
	if t.Merges != "" {
		for _, l := range r.mergeCard(t) {
			e.say("%s", l)
		}
	}
	if ks := ownNames(t.Extra); len(ks) > 0 {
		e.say("also on the ticket: %s (swairm ticket show %s)", strings.Join(ks, ", "), t.ID)
	}
	if r.Cfg.BriefCommon != "" {
		e.say("everyone: %s", r.Cfg.BriefCommon)
	}
	if r.Cfg.Know != "" {
		e.say("finding things: %s", r.Cfg.Know)
	}
	if len(t.Scope) > 0 {
		e.say("scope (yours): %s", strings.Join(t.Scope, " "))
	}
	if len(t.Read) > 0 {
		e.say("read: %s", strings.Join(t.Read, " "))
	}
	hurried := r.hurriedFor(t.ID)
	for _, d := range t.Deps {
		if dt := idx[d]; dt != nil && len(dt.Log) > 0 && !slices.Contains(hurried, d) {
			e.say("dep %s: %s", d, dt.Log[len(dt.Log)-1].Text)
		}
	}
	for _, b := range hurried {
		for _, l := range r.handOff(b, t.ID, idx) {
			e.say("%s", l)
		}
	}
	if len(t.Accept) > 0 {
		e.say("accept (all must hold):")
		for _, c := range t.Accept {
			if c.Run != "" {
				e.say("  %s %s  $ %s", c.ID, c.Text, c.Run)
			} else {
				e.say("  %s %s  (checked by a reviewer)", c.ID, c.Text)
			}
		}
	}
	if mode != "STARTED" {
		if n := len(t.Log); n > 0 {
			e.say("log so far:")
			for _, l := range t.Log[max(0, n-5):] {
				e.say("  %s %s", l.At.Format("01-02 15:04"), l.Text)
			}
		}
		if c := mustGit(wt, "log", "--oneline", r.Cfg.Base+"..HEAD"); c != "" {
			e.say("commits:\n%s", firstLines(c, 8))
		}
	}
	ms, open := r.handover(t)
	if len(ms) > 0 {
		e.say("sent to %s and not yet acted on (yours now: act on these first):", t.ID)
		for _, m := range ms {
			e.say("  %s", fmtMsg(m))
		}
	}
	for _, q := range open {
		if q.Default != "" {
			e.say("asked, no answer yet: Q%d to %s: %s. Go on with its default (%s); the answer comes as a message.", q.N, q.To, oneLine(q.Text, 200), oneLine(q.Default, 120))
		} else {
			e.say("asked, no answer yet: Q%d to %s: %s -> swairm wait answer:%d", q.N, q.To, oneLine(q.Text, 200), q.N)
		}
	}
	e.say("next: cd %s · build · swairm save \"what I did\" · swairm done", wt)
}

// ---- save ----

func (r *Repo) needTicket(e *Env) (*Ticket, bool) {
	if r.Ticket == "" {
		e.say("ERROR run this in your ticket's worktree (.worktrees/<id>)")
		return nil, false
	}
	t, err := r.load(r.Ticket)
	if err != nil {
		e.fail(err)
		return nil, false
	}
	return t, true
}

func cmdSave(e *Env, r *Repo, args []string) int {
	t, ok := r.needTicket(e)
	if !ok {
		return 1
	}
	note := strings.Join(args, " ")
	if _, ok := r.commit(e, t, note); !ok {
		return 1
	}
	wt := r.WorktreePath(t.ID)
	if mustGit(wt, "merge-base", "HEAD", r.Cfg.Base) != rev(wt, r.Cfg.Base) {
		if c, err := r.ontoBase(t, wt, r.Cfg.Base); len(c) > 0 {
			r.noteConflict(t.ID, wt, c)
			e.say("CONFLICT ahead: %s changed on %s. Fix it while it is small: %s%s", strings.Join(c, " "), r.Cfg.Base, r.conflictFix(t), r.changedBy(wt, c))
		} else if err != nil {
			e.say("WARN %s: %v", r.Cfg.Base, err)
		}
	}
	if m := withMarkers(wt, t); len(m) > 0 {
		e.say("WARN conflict markers are still in: %s", strings.Join(m, " "))
	}
	e.say("SAVED %s %s", t.ID, short(rev(wt, "HEAD")))
	return 0
}

// commit stages everything, checks file ownership (a merge ticket owns none), commits and logs the note.
func (r *Repo) commit(e *Env, t *Ticket, note string) (bool, bool) {
	wt := r.WorktreePath(t.ID)
	if _, err := git(wt, "add", "-A"); err != nil {
		e.fail(err)
		return false, false
	}
	staged := lines(mustGit(wt, "diff", "--cached", "--name-only"))
	claim := func(staged []string) map[string]string {
		if t.Merges != "" {
			return nil
		}
		return r.claimFiles(t.ID, append(lines(mustGit(wt, "diff", "--name-only", r.Cfg.Base+"...HEAD")), staged...))
	}
	if busy := claim(staged); len(busy) > 0 {
		for p, o := range busy {
			e.say("BUSY %s is owned by %s (it has been told). Undo your change to it, or say what you need (swairm msg %s \"...\") and swairm wait free:%s.", p, o, o, p)
			mark := r.p("seen", fmt.Sprintf("busy-%x", sha1.Sum([]byte(t.ID+"|"+o+"|"+p))))
			if !fileExists(mark) {
				os.MkdirAll(r.p("seen"), 0o755)
				os.WriteFile(mark, nil, 0o644)
				r.tell("swairm", o, fmt.Sprintf("%s needs %s, which you own, and cannot save until you land or give it back. If you do not need it, undo your change to it and swairm save.", t.ID, p))
			}
		}
		return false, false
	}
	committed := false
	if len(staged) > 0 || t.Merges != "" && merging(wt) { // a merge resolved to what the branch had changes no file
		msg := note
		if msg == "" {
			msg = "save"
		}
		if _, err := git(wt, "commit", "--quiet", "-m", t.ID+": "+msg); err != nil {
			e.fail(err)
			return false, false
		}
		committed = true
		// Locks follow what the branch changes now: a change undone in this commit gives its file back.
		claim(nil)
	}
	if note != "" || committed { // a save without a note still counts as heard: the ticket's time of last change moves
		r.update(t.ID, func(t *Ticket) error {
			if note != "" {
				t.Log = append(t.Log, Note{At: time.Now(), Text: note})
			}
			return nil
		})
	}
	return committed, true
}

// ---- done ----

func cmdDone(e *Env, r *Repo, args []string) int {
	forMin := waitMin()
	var rest, undoes []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--for" && i+1 < len(args) {
			fmt.Sscan(args[i+1], &forMin)
			i++
			continue
		}
		if args[i] == "--undoes" && i+1 < len(args) {
			undoes = append(undoes, splitList(args[i+1])...)
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	t, ok := r.needTicket(e)
	if !ok {
		return 1
	}
	if t.State == Landed {
		e.say("ALREADY LANDED %s", t.ID)
		return 0
	}
	if t.State != Building {
		e.say("REFUSED %s is %s, not building", t.ID, t.State)
		return 1
	}
	if len(undoes) > 0 { // the builder says its resolution means to lose the base's change there: on the record
		r.update(t.ID, func(t *Ticket) error {
			for _, u := range undoes {
				if !slices.Contains(t.Undoes, u) {
					t.Undoes = append(t.Undoes, u)
				}
			}
			return nil
		})
		r.note(t.ID, "undoes", "its builder means to lose "+r.Cfg.Base+"'s change in "+strings.Join(undoes, " "))
	}
	summary := strings.Join(rest, " ")
	if _, ok := r.commit(e, t, summary); !ok {
		return 1
	}
	wt := r.WorktreePath(t.ID)
	if c, err := r.ontoBase(t, wt, r.Cfg.Base); len(c) > 0 {
		r.event("CONFLICTED %s %s", t.ID, strings.Join(c, " ")) // the shared-files health check counts these
		r.noteConflict(t.ID, wt, c)
		e.say("CONFLICT with %s in: %s%s\nfix: %s, then swairm done", r.Cfg.Base, strings.Join(c, " "), r.changedBy(wt, c), r.conflictFix(t))
		return 1
	} else if err != nil {
		return e.fail(err)
	}
	if why := lineMissing(t, wt); why != "" {
		e.say("%s", why)
		return 1
	}
	head := rev(wt, "HEAD")
	t, _ = r.load(t.ID)
	if msg := r.checkResolution(t, wt); msg != "" {
		e.say("%s", msg) // before the checks: they would test the wrong code
		return 1
	}
	if n, ok := r.stillPasses(wt, t, head); ok {
		e.say("CHECKS PASSED at %s; %s has changed %d other file(s) since, none of this ticket's, so they count (the gate tests the combination)", short(t.ResultsFor), r.Cfg.Base, n)
	} else if t.ResultsFor != head || len(t.Results) != countRun(t) {
		name := "check-" + t.ID
		self := selfPath()
		if d := droppedOptions(); len(d) > 0 {
			e.say(droppedNote, strings.Join(d, ", "), "checks")
		}
		j, err := r.startJob(name, []string{self, "--as", t.ID, "_checks", t.ID, head}, wt, checksHeavy(r.Cfg, t.Accept), checksAlone(r.Cfg, t.Accept), t.ID, "", "")
		if err != nil {
			return e.fail(err)
		}
		if !r.waitJob(j.Name, time.Duration(forMin*float64(time.Minute)), t.ID) {
			r.sayUnread(e, t.ID)
			e.say("RUNNING checks for %s (job:%s). Wait: swairm wait job:%s, then swairm done again.", t.ID, name, name)
			return 0
		}
		t, _ = r.load(t.ID)
		if t.ResultsFor != head {
			j, _ := r.job(name)
			e.say("ERROR checks did not finish (job:%s exit %d): %s", name, j.Exit, lastLines(readFile(j.Log), 10))
			return 1
		}
	}
	failed := printResults(e, t)
	if failed > 0 {
		// The same checks refused twice: the cause is often outside the ticket (a red base, a check that needs
		// another ticket's fix). two fix tickets each failed on the other's tests for three hours and
		// nobody was told. The conductor hears at once; the builder is told to ask, not to retry.
		var ids []string
		for _, x := range t.Results {
			if !x.Pass {
				ids = append(ids, x.ID)
			}
		}
		on := strings.Join(ids, ",")
		t, _ = r.update(t.ID, func(t *Ticket) error {
			if t.RefusedOn != on {
				t.Refused, t.RefusedOn = 0, on
			}
			t.Refused++
			return nil
		})
		if t.Refused == 2 {
			r.send("swairm", "conductor", fmt.Sprintf("STUCK %s: swairm done refused twice on %s (logs in %s). If the failure is not this ticket's (red base, another ticket's fix), change the check (swairm ticket set %s accept.<line>.run=...) or order the tickets (deps).", t.ID, on, r.p("runs", t.ID), t.ID))
			r.event("STUCK %s %s", t.ID, on)
			r.note(t.ID, "stuck", "swairm done refused twice on "+on+"; the conductor is told")
		}
		if t.Refused >= 2 {
			e.say("NOT DONE %s: %s failed again (%d times). If it is not yours to fix: swairm ask conductor \"...\" and wait for the answer; do not retry.", t.ID, on, t.Refused)
			return 1
		}
		e.say("NOT DONE %s: %d check(s) fail. Fix them, then swairm done again.", t.ID, failed)
		return 1
	}
	if t.Refused > 0 {
		t, _ = r.update(t.ID, func(t *Ticket) error { t.Refused, t.RefusedOn = 0, ""; return nil })
	}
	if needsReview(t) {
		r.update(t.ID, func(t *Ticket) error { t.State = InReview; return nil })
		r.send(t.ID, "reviewer", fmt.Sprintf("REVIEW %s: %s", t.ID, t.Title))
		r.event("REVIEW %s", t.ID)
		e.say("SUBMITTED %s for review. You are done.", t.ID)
		return 0
	}
	code, _ := r.landAndSay(e, t.ID)
	return code
}

// stillPasses says whether checks that all passed at an earlier commit still count after a rebase: everything
// that differs between that commit and head came from the base, in files the ticket changes neither now nor then.
// Without it a ticket with long checks never lands while others keep landing: one fix passed three
// times in two hours and every unrelated landing sent it back to the end of the heavy-slot queue. What the
// combination breaks, the gate catches. The files the line of a merge ticket changes count as its own, also where
// it resolved them to what the base has. Returns how many files the base changed under it.
func (r *Repo) stillPasses(wt string, t *Ticket, head string) (int, bool) {
	if t.ResultsFor == "" || t.ResultsFor == head || len(t.Results) != countRun(t) || len(t.Results) == 0 {
		return 0, false
	}
	for _, x := range t.Results {
		if !x.Pass {
			return 0, false
		}
	}
	moved, err := git(wt, "diff", "--name-only", t.ResultsFor, head)
	if err != nil { // the tested commit is gone
		return 0, false
	}
	then, err := git(wt, "diff", "--name-only", r.Cfg.Base+"..."+t.ResultsFor)
	if err != nil {
		return 0, false
	}
	mine := map[string]bool{}
	for _, f := range append(lines(then), lines(mustGit(wt, "diff", "--name-only", r.Cfg.Base+"...HEAD"))...) {
		mine[f] = true
	}
	if t.Merges != "" {
		for _, f := range lines(mustGit(wt, "diff", "--name-only", r.forkOf(wt, t.Merges), t.Merges)) {
			mine[f] = true
		}
	}
	ms := lines(moved)
	for _, f := range ms {
		if mine[f] {
			return 0, false
		}
	}
	return len(ms), true
}

func countRun(t *Ticket) int {
	n := 0
	for _, c := range t.Accept {
		if c.Run != "" {
			n++
		}
	}
	return n
}

func needsReview(t *Ticket) bool { return bool(t.Review) || countRun(t) < len(t.Accept) }

func printResults(e *Env, t *Ticket) (failed int) {
	res := map[string]Result{}
	for _, x := range t.Results {
		res[x.ID] = x
	}
	for _, c := range t.Accept {
		x, ok := res[c.ID]
		switch {
		case c.Run == "":
			e.say("%s MANUAL %s", c.ID, c.Text)
		case !ok:
			e.say("%s NOT RUN %s", c.ID, c.Text)
			failed++
		case x.Pass:
			e.say("%s PASS %.1fs %s", c.ID, x.Secs, c.Text)
		default:
			failed++
			e.say("%s FAIL exit %d %.1fs %s  $ %s\n%s\n(log %s)", c.ID, x.Exit, x.Secs, c.Text, c.Run, lastLines(readFile(x.Log), 15), x.Log)
		}
	}
	return failed
}

// A failed run keeps the end of each failed check's log on the ticket (CheckFails), so the board can show
// why it failed from the ticket alone. The complete output stays in the attempt's own directory.
const checkTailLines, checkTailBytes = 30, 2500

// tailOf is s's last n lines, at most max bytes of them, cut at a character.
func tailOf(s string, n, max int) string {
	s = lastLines(s, n)
	if len(s) > max {
		cut := len(s) - max
		for cut < len(s) && s[cut]&0xC0 == 0x80 {
			cut++
		}
		s = "…" + s[cut:]
	}
	return s
}

func readFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// cmdChecks is the job that runs a ticket's checks at one commit and records the results.
func cmdChecks(e *Env, r *Repo, args []string) int {
	if len(args) != 2 {
		return 2
	}
	t, err := r.load(args[0])
	if err != nil {
		return e.fail(err)
	}
	wt := r.WorktreePath(t.ID)
	dir := r.p("runs", t.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return e.fail(err)
	}
	dir, err = os.MkdirTemp(dir, "attempt-")
	if err != nil {
		return e.fail(err)
	}
	run := newCheckLogRun(t, args[1], dir)
	record := filepath.Join(dir, "run.json")
	if err := writeJSON(record, run); err != nil {
		return e.fail(err)
	}
	var results, failed []Result
	for i, c := range t.Accept {
		if c.Run == "" {
			continue
		}
		log := filepath.Join(dir, run.Checks[i].Log)
		start := time.Now()
		run.Checks[i].State, run.Checks[i].Started = "running", start.UnixMilli()
		if err := writeJSON(record, run); err != nil {
			return e.fail(err)
		}
		e.say("CHECK %s %s\n$ %s", c.ID, c.Text, c.Run)
		code := runShell(c.Run, wt, log, append(r.cfgEnv(), checkEnv(t)...))
		run.Checks[i].State, run.Checks[i].Ended, run.Checks[i].Exit = "passed", time.Now().UnixMilli(), code
		if code != 0 {
			run.Checks[i].State = "failed"
		}
		if err := writeJSON(record, run); err != nil {
			return e.fail(err)
		}
		res := Result{ID: c.ID, Pass: code == 0, Exit: code, Secs: time.Since(start).Seconds(), Log: log}
		how := "pass"
		if code != 0 {
			how = fmt.Sprintf("exit %d", code)
		}
		r.activity(span{Start: start, Kind: "check", Ticket: t.ID, Who: t.ID, What: c.ID, Result: how, Note: c.Run})
		results = append(results, res)
		if code != 0 {
			res.Tail = tailOf(readFile(log), checkTailLines, checkTailBytes)
			failed = append(failed, res)
		}
		e.say("%s exit %d", c.ID, code)
	}
	_, err = r.update(t.ID, func(t *Ticket) error {
		t.Results, t.ResultsFor = results, args[1]
		if len(failed) > 0 {
			t.CheckFails = append(t.CheckFails, CheckRun{At: time.Now(), Commit: args[1], Failed: failed})
			t.CheckFails = t.CheckFails[max(0, len(t.CheckFails)-checkRunsKept):]
		}
		return nil
	})
	if err != nil {
		return e.fail(err)
	}
	return 0
}

// cfgEnv is the repository's own environment for checks and jobs ("env" in swairm.json), in a fixed order.
func (r *Repo) cfgEnv() []string {
	var out []string
	for k, v := range r.Cfg.Env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func checkEnv(t *Ticket) []string {
	return []string{"SWAIRM_TICKET=" + t.ID, fmt.Sprintf("PORT=%d", ports(t.ID)), fmt.Sprintf("SWAIRM_PORTS=%d-%d", ports(t.ID), ports(t.ID)+9)}
}

// ---- landing ----

type conflictErr struct{ files []string }

func (c conflictErr) Error() string { return "conflict in " + strings.Join(c.files, " ") }

// changedBy names who changed files on the base since the ticket's branch left it, as a second line for a
// CONFLICT: each ticket by id and title (from its Agent-Task trailer or its "<id>: " subject), any other commit by
// hash and subject, so the builder can read why the other side changed before it resolves.
func (r *Repo) changedBy(wt string, files []string) string {
	return r.changedIn(wt, "HEAD.."+r.Cfg.Base, files)
}

// changedIn is changedBy for the commits of a range.
func (r *Repo) changedIn(wt, rng string, files []string) string {
	who, ids := r.whoChanged(wt, rng, files)
	if len(who) == 0 {
		return ""
	}
	s := "\nchanged there by: " + strings.Join(who, ", ")
	if len(ids) > 0 {
		s += "; why: swairm ticket show " + ids[0]
	}
	return s
}

// whoChanged names who changed files in the commits of a range, at most five, newest first, and the tickets' ids.
func (r *Repo) whoChanged(wt, rng string, files []string) (who, ids []string) {
	for i, c := range r.commitsIn(wt, rng, files...) {
		if i == 5 {
			who = append(who, "...")
			break
		}
		if t, err := r.load(c.id); c.id != "" && err == nil {
			who, ids = append(who, fmt.Sprintf("%s %q", c.id, t.Title)), append(ids, c.id)
		} else {
			who = append(who, fmt.Sprintf("%s %q", c.hash, c.subject))
		}
	}
	return who, ids
}

// commitBy is a commit and the ticket it names, "" when none.
type commitBy struct{ hash, subject, id string }

// commitsIn is the commits of a range that change files (none given: all of them), newest first, one per ticket. The
// ticket is the one in the commit's Agent-Task trailer or its "<id>: " subject.
func (r *Repo) commitsIn(wt, rng string, files ...string) []commitBy {
	out := mustGit(wt, append([]string{"log", "--format=%h%x00%s%x00%(trailers:key=Agent-Task,valueonly,separator=%x20)", rng, "--"}, files...)...)
	seen := map[string]bool{}
	var cs []commitBy
	for _, l := range lines(out) {
		f := strings.SplitN(l, "\x00", 3)
		if len(f) < 3 {
			continue
		}
		id := strings.TrimSpace(f[2])
		if p, _, ok := strings.Cut(f[1], ": "); id == "" && ok && idRe.MatchString(p) && r.ticketExists(p) {
			id = p
		}
		key := id
		if key == "" {
			key = f[0]
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		cs = append(cs, commitBy{f[0], f[1], id})
	}
	return cs
}

// landTries is how many times a landing is built again because the base moved while it was built.
const landTries = 5

// land rebases the ticket onto the base, lands it the way merge_strategy says (one squashed commit by default)
// and moves the base forward. One at a time. Each try reads the base once, as a commit, and builds what lands on
// that commit: reading the branch by name again after the rebase once found a commit made outside swairm a moment
// before, and the squash put the ticket's tree on top of it, undoing that commit. The base moves only from the
// commit the landing was built on; if it moved meanwhile, the landing is built again on the new base.
func (r *Repo) land(id string) (string, error) {
	t, err := r.load(id)
	if err != nil {
		return "", err
	}
	wt := r.WorktreePath(id)
	if _, err := os.Stat(wt); err != nil {
		if err := r.addWorktree(id); err != nil {
			return "", err
		}
	}
	base := r.Cfg.Base
	var commit string
	err = withLock(r.p("land.lock"), func() error {
		for try := 1; ; try++ {
			old := rev(r.Main, "refs/heads/"+base)
			if old == "" {
				return fmt.Errorf("the base branch %s does not exist", base)
			}
			c, err := r.landingCommit(t, wt, old)
			if err != nil {
				return err
			}
			if commit = c; c == old {
				return nil
			}
			err = r.moveBase(old, c)
			if err == nil || rev(r.Main, "refs/heads/"+base) == old {
				return err
			}
			if try == landTries {
				return fmt.Errorf("%s moved %d times while %s landed: nothing landed, run swairm done again", base, landTries, id)
			}
		}
	})
	if err != nil {
		return "", err
	}
	done, uerr := r.update(id, func(t *Ticket) error {
		t.State, t.Commit, t.LandedAt, t.Bounce = Landed, commit, time.Now(), ""
		t.quiet = t.Merges != "" // merged tells the owner
		return nil
	})
	r.releaseLocks(id)
	os.Remove(r.p("alive", id))
	r.event("LANDED %s %s", id, short(commit))
	r.afterLanding(id)
	if t.Merges != "" && uerr == nil {
		r.merged(done)
	}
	return commit, nil
}

// landingCommit builds what lands on old, the base's tip: the ticket rebased onto it, then squashed or merged as
// merge_strategy says. It returns old when the ticket changes nothing. A commit that would change a path the
// ticket's own commits do not is refused: landing it would undo a change on the base.
func (r *Repo) landingCommit(t *Ticket, wt, old string) (string, error) {
	if t.Merges != "" {
		return r.mergeLanding(t, wt, old)
	}
	own, err := git(wt, "diff", "--name-only", "--no-renames", old+"...HEAD")
	if err != nil {
		return "", err
	}
	if c, err := rebase(wt, old); len(c) > 0 {
		return "", conflictErr{c}
	} else if err != nil {
		return "", err
	}
	n := mustGit(wt, "rev-list", "--count", old+"..HEAD")
	if n == "0" {
		return old, nil
	}
	msg := landMessage(t)
	title, _, _ := strings.Cut(msg, "\n")
	commit := ""
	switch r.Cfg.MergeStrategy {
	case "rebase": // the ticket's own commits, as they are
	case "merge": // a merge commit over the rebased commits: the base's first parents are one commit per ticket
		if commit, err = git(wt, "commit-tree", "HEAD^{tree}", "-p", old, "-p", "HEAD", "-m", msg); err != nil {
			return "", err
		}
	default: // squash
		if n != "1" || mustGit(wt, "log", "-1", "--format=%s") != title {
			if _, err := git(wt, "reset", "--soft", old); err != nil {
				return "", err
			}
			if _, err := git(wt, "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
				return "", err
			}
		}
	}
	if commit == "" {
		commit = rev(wt, "HEAD")
	}
	extra, err := beyondOwn(wt, old, commit, lines(own))
	if err != nil {
		return "", err
	}
	if len(extra) > 0 {
		r.event("REFUSED landing %s: it would change %s, which its own commits do not", t.ID, strings.Join(extra, " "))
		return "", fmt.Errorf("nothing landed: %s's landing would also change %s, which its own commits do not change, so it would undo that change on %s. Run swairm done again; if it says this again, tell the conductor (swairm ask conductor \"...\")", t.ID, fewIDs(extra), r.Cfg.Base)
	}
	return commit, nil
}

// landMessage is the message of the commit a ticket lands as: its id and title, its last note and its trailer.
func landMessage(t *Ticket) string {
	msg := t.ID + ": " + t.Title + "\n\n"
	if l := len(t.Log); l > 0 {
		msg += t.Log[l-1].Text + "\n\n"
	}
	return msg + "Agent-Task: " + t.ID
}

// beyondOwn names the paths commit changes against base that are not in own, the paths the ticket's own commits
// change.
func beyondOwn(dir, base, commit string, own []string) ([]string, error) {
	out, err := git(dir, "diff", "--name-only", "--no-renames", base, commit)
	if err != nil {
		return nil, err
	}
	var extra []string
	for _, p := range lines(out) {
		if !slices.Contains(own, p) {
			extra = append(extra, p)
		}
	}
	return extra, nil
}

// moveBase moves the base from old to commit, and only from old: a fast-forward in the main checkout when it has
// the base checked out, else a compare-and-swap of the branch.
func (r *Repo) moveBase(old, commit string) error {
	base := r.Cfg.Base
	if mustGit(r.Main, "symbolic-ref", "--quiet", "--short", "HEAD") == base {
		if rev(r.Main, "refs/heads/"+base) != old {
			return fmt.Errorf("%s moved while landing", base)
		}
		if _, err := git(r.Main, "merge", "--ff-only", "--quiet", commit); err != nil {
			return fmt.Errorf("could not move %s in the main checkout (%s): %v. Commit or stash the main checkout's changes, then land again", base, r.Main, err)
		}
		return nil
	}
	_, err := git(r.Main, "update-ref", "refs/heads/"+base, commit, old)
	return err
}

// landAndSay lands the ticket and says how it went; when it did not land, why, for a review to bounce with.
func (r *Repo) landAndSay(e *Env, id string) (int, string) {
	commit, err := r.land(id)
	var ce conflictErr
	switch {
	case errors.As(err, &ce):
		r.event("CONFLICTED %s %s", id, strings.Join(ce.files, " ")) // the shared-files health check counts these
		r.noteConflict(id, r.WorktreePath(id), ce.files)
		t, _ := r.load(id)
		fix := r.conflictFix(t)
		e.say("CONFLICT with %s in: %s (it moved while landing)%s\nfix: %s, then swairm done", r.Cfg.Base, strings.Join(ce.files, " "), r.changedBy(r.WorktreePath(id), ce.files), fix)
		return 1, "landing hit a conflict with the base: " + fix + ", then swairm done"
	case err != nil:
		return e.fail(err), "landing failed: " + err.Error()
	}
	e.say("LANDED %s %s", id, short(commit))
	return 0, ""
}

// ---- review ----

func cmdReview(e *Env, r *Repo, args []string) int {
	if len(args) == 0 {
		n := 0
		ts := r.all()
		for _, t := range ts {
			if t.State == InReview && waitsMerge(t, byID(ts)) == "" {
				e.say("%s %s", t.ID, t.Title)
				n++
			}
		}
		if n == 0 {
			e.say("NONE in review")
		}
		return 0
	}
	id := args[0]
	t, err := r.load(id)
	if err != nil {
		return e.fail(err)
	}
	if t.State != InReview {
		e.say("REFUSED %s is %s, not in review", id, t.State)
		return 1
	}
	if len(args) == 1 {
		e.say("REVIEW %s: %s", id, t.Title)
		if t.Brief != "" {
			e.say("brief: %s", t.Brief)
		}
		printResults(e, t)
		if l := len(t.Log); l > 0 {
			e.say("builder's summary: %s", t.Log[l-1].Text)
		}
		if len(t.Undoes) > 0 {
			e.say("UNDOES: its conflict resolution means to lose %s's change in: %s", r.Cfg.Base, strings.Join(t.Undoes, " "))
		}
		for _, m := range t.Moved {
			e.say("MOVED %s to follow-up %s: %s", m.ID, m.To, m.Text)
		}
		br := r.branchOf(id)
		e.say("%s", mustGit(r.Main, "diff", "--stat", r.Cfg.Base+"..."+br))
		e.say("diff: git diff %s...%s -- <path>\nverdict: swairm review %s accept | swairm review %s bounce \"exactly what is missing\"", r.Cfg.Base, br, id, id)
		return 0
	}
	switch args[1] {
	case "accept":
		if m := waitsMerge(t, byID(r.all())); m != "" {
			e.say("WAITING %s was built on a line that %s merges: accept it once that has landed (swairm wait landed:%s)", id, m, m)
			return 1
		}
		code, why := r.landAndSay(e, id)
		if code != 0 {
			r.bounce(id, why)
		}
		return code
	case "bounce":
		why := strings.Join(args[2:], " ")
		if why == "" {
			return e.usage(`review <id> bounce "exactly what is missing"`)
		}
		n := r.bounce(id, why)
		e.say("BOUNCED %s (%d)", id, n)
		return 0
	}
	return e.usage(`review <id> [accept | bounce "why"]`)
}

// waitsMerge is the merge ticket that has to land before t, which is in review: t came home with a part (parthome.go)
// and its branch is built on the part's line. "" when there is none.
func waitsMerge(t *Ticket, idx map[string]*Ticket) string {
	for _, d := range t.Deps {
		if m := idx[d]; m != nil && m.Merges != "" && m.State != Landed {
			return d
		}
	}
	return ""
}

// bounce sends a ticket back to be built again; the third bounce puts it on hold for the conductor.
func (r *Repo) bounce(id, why string) int {
	t, _ := r.update(id, func(t *Ticket) error {
		t.Bounces++
		t.Bounce = why
		t.State = Open
		if t.Bounces >= 3 {
			t.State = Hold
			t.HoldReason = fmt.Sprintf("bounced %d times: split or rewrite it. Last: %s", t.Bounces, why)
		}
		return nil
	})
	r.releaseLocks(id)
	r.event("BOUNCE %s %s", id, why)
	if t != nil && t.State == Hold {
		r.send("reviewer", "conductor", fmt.Sprintf("HOLD %s bounced %d times: split it or rewrite it. Last: %s", id, t.Bounces, why))
	} else {
		r.send("reviewer", id, "BOUNCED: "+why)
	}
	if t == nil {
		return 0
	}
	return t.Bounces
}
