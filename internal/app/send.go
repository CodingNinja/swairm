package app

import (
	"archive/tar"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Moving a project to another machine (decision 0090). A project is built on one machine at a time: its tickets,
// messages, questions, locks and the branches of its unfinished tickets go to the other machine, which builds it
// with its own daemon, worktrees, jobs and heavy slots; this machine keeps a checkout that follows the base
// (away.go). `swairm send <machine>` moves it there, `swairm send here` brings it back.
//
// A move has four steps, and a project is never live on two machines:
//
//	pack     the sender stops the project's agents and jobs, saves what its builders had not committed, and packs
//	         the state and the commits the receiver lacks. The project is "moving": nothing starts on the sender.
//	stage    the receiver unpacks beside its live state and moves its base forward. Nothing is live there yet.
//	release  the sender marks the project away. Only a project still "moving" under this move can be released.
//	start    the receiver puts the staged state in place and turns the agents on.
//
// A move that stops before release is given up: the sender builds the project again (moveFor at the latest) and
// the receiver drops what it staged. One that stops after release is finished by the receiver's daemon, which asks
// the sender whether the move was released (settleIncoming).

const (
	moveFor = 15 * time.Minute // a move not released by then is given up: the sender builds the project again
	stopFor = 3 * time.Minute  // how long a move waits for the project's agents to end
)

// moveDirs and moveFiles are the parts of a project's state that move with it. What is left belongs to the
// machine: jobs, check logs, agents' stream logs, heartbeats, waits, locks on files of the state itself.
var (
	moveDirs  = []string{"tickets", "epics", "msgs", "questions", "seen", "seq", "locks", "alerts", "agents"}
	moveFiles = []string{"focus.json", "schedule.json", "gate.json", "health.json", "events.log", "activity.csv",
		"tokens.csv", "windows.json", "summaries.json"}
)

// movingMark: the project is being moved to another machine; nothing starts here meanwhile.
type movingMark struct {
	Move    string    `json:"move"`
	To      string    `json:"to"`
	At      time.Time `json:"at"`
	Conduct bool      `json:"conduct,omitempty"` // its agents were on here, with Lanes builder lanes
	Lanes   int       `json:"lanes,omitempty"`
	Tip     string    `json:"tip,omitempty"` // for a part that goes home: its line's tip as packed
}

// moving is the move the project is in, if it has not been given up for taking too long.
func (r *Repo) moving() (movingMark, bool) {
	var m movingMark
	if readJSON(r.p("moving.json"), &m) != nil || m.Move == "" || time.Since(m.At) > moveFor {
		return m, false
	}
	return m, true
}

// moveMeta describes a project on its way: the first thing in the pack.
type moveMeta struct {
	Move    string            `json:"move"`
	Proto   int               `json:"proto"`
	Version string            `json:"version"`
	From    string            `json:"from"`
	Name    string            `json:"name"`
	Root    string            `json:"root"` // the repository's first commit: two checkouts that have it are the same project
	Rel     string            `json:"rel"`  // its folder below the sender's home, "" when it is not below it
	Base    string            `json:"base"`
	Refs    map[string]string `json:"refs"`    // branch -> commit: the base and each unfinished ticket's branch
	Bundle  bool              `json:"bundle"`  // commits follow, as a git bundle
	Conduct bool              `json:"conduct"` // its agents were on
	Lanes   int               `json:"lanes"`
	Guest   bool              `json:"guest"` // the receiver builds it for the sender, who is told what its agents need
	Tickets int               `json:"tickets"`
	// GitName, GitEmail: who commits in the sender's checkout, as git is told there. A receiver whose git knows
	// no author takes them for this project, so its builders can commit.
	GitName  string    `json:"git_name,omitempty"`
	GitEmail string    `json:"git_email,omitempty"`
	Part     *partMeta `json:"part,omitempty"` // only a part of the project is sent, to be built on a line of its own (partsend.go)
	Home     bool      `json:"home,omitempty"` // that part was built on the sender and comes back (parthome.go)
	// Tag is the newest tag the base is built on, nil when there is none. It travels here and not in the bundle:
	// there is no bundle when the receiver has every commit.
	Tag *movedTag `json:"tag,omitempty"`
}

// movedTag is a tag that moves with the project. Its commit is one of the base's.
type movedTag struct {
	Name    string   `json:"name"`
	SHA     string   `json:"sha"`               // what refs/tags/<name> points at
	Objects [][]byte `json:"objects,omitempty"` // the tag objects from SHA down to the commit, none for a lightweight tag
}

// incoming is a project staged on this machine, not live yet.
type incoming struct {
	Move string    `json:"move"`
	Dir  string    `json:"dir"`
	From string    `json:"from"`
	At   time.Time `json:"at"`
	Meta moveMeta  `json:"meta"`
}

func incomingDir() string { return filepath.Join(machinesDir(), "incoming") }

func newMoveID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (r *Repo) hasCommit(sha string) bool {
	if sha == "" {
		return false
	}
	_, err := git(r.Main, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

func (r *Repo) isAncestor(a, b string) bool {
	_, err := git(r.Main, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// root is the repository's first commit (the first by name when its history has several).
func (r *Repo) root() string {
	roots := lines(mustGit(r.Main, "rev-list", "--max-parents=0", "refs/heads/"+r.Cfg.Base))
	sort.Strings(roots)
	if len(roots) == 0 {
		return ""
	}
	return roots[0]
}

// tips are the commits this checkout's branches and kept references point at: what another machine need not send.
func (r *Repo) tips() []string {
	out := lines(mustGit(r.Main, "for-each-ref", "--format=%(objectname)", "refs/heads", "refs/swairm"))
	sort.Strings(out)
	out = slices.Compact(out)
	return out[:min(len(out), 400)]
}

// homeRel is dir below the user's home, "" when it is not below it.
func homeRel(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(clean(home), clean(dir))
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// unfinished counts the tickets still to be built or reviewed.
func (r *Repo) unfinished() int {
	n := 0
	for _, t := range r.all() {
		if t.State != Landed && t.State != Cancelled {
			n++
		}
	}
	return n
}

// ---- the sender ----

// stopWork ends everything the swarm runs for the project here and leaves each unfinished ticket ready to be taken
// up from its branch: agents and the jobs they started are stopped, and what a worktree holds uncommitted is committed (a builder's work in
// progress, or what an earlier one left). A ticket that was being built goes back to ready as one handed over, so
// it keeps its files and starts first where it goes.
func (r *Repo) stopWork(to string) error {
	// The supervisor sees the move at its next pass, starts nothing more, and ends once no agent is left and no
	// worktree_reset runs: the lock it holds is free then.
	for deadline := time.Now().Add(stopFor); ; time.Sleep(300 * time.Millisecond) {
		live := r.runningAgents()
		for _, a := range live {
			stopJobProcess(a.Pid)
		}
		if len(live) == 0 {
			if l, ok := tryLock(r.p("conduct.lock")); ok {
				l.Close()
				break
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("its agents did not end in %s (a worktree_reset may still run): try again in a minute", ago(stopFor))
		}
	}
	for _, f := range listJSON(r.p("jobs")) {
		var j Job
		if readJSON(f, &j) == nil && j.running() && !ownersJob(j) {
			r.stopJob(j)
		}
	}
	for _, t := range r.all() {
		if t.State != Building && t.State != Open && t.State != Hold { // a ticket in review is what its builder submitted
			continue
		}
		if err := r.keepWork(t.ID, "the project moved to "+to); err != nil {
			return err
		}
		if t.State != Building {
			continue
		}
		r.update(t.ID, func(t *Ticket) error {
			t.State, t.HandedOver, t.NotBefore = Open, time.Now(), time.Time{}
			t.dateWhy = "the project moved to " + to + ": its builder was stopped and its work is on its branch"
			return nil
		})
		os.Remove(r.p("alive", t.ID))
		r.unmarkStart(t.ID)
	}
	return nil
}

// keepWork commits what the ticket's worktree holds uncommitted on its branch; when says when that was.
func (r *Repo) keepWork(id, when string) error {
	wt := r.WorktreePath(id)
	if !fileExists(filepath.Join(wt, ".git")) {
		return nil
	}
	if mustGit(wt, "symbolic-ref", "--quiet", "--short", "HEAD") == "" {
		git(wt, "rebase", "--abort") // a rebase left half done: back on the branch as it was before it
	}
	git(wt, "add", "-A")
	if mustGit(wt, "diff", "--cached", "--name-only") == "" {
		return nil
	}
	if _, err := git(wt, "commit", "--quiet", "--no-verify", "-m", id+": work in progress, saved as "+when); err != nil {
		return fmt.Errorf("%s: its uncommitted work could not be saved: %v", id, err)
	}
	return nil
}

// ownersJob: a job the owner's own session started in this checkout. It is theirs, not the swarm's: it runs on
// when the project moves, as a new one may be started in an away checkout (awayRoute).
func ownersJob(j Job) bool { return j.Owner == "" || j.Owner == "main" || j.Owner == "human" }

// pack stops the project here and writes what the machine to needs into one file: the description, the commits
// it lacks (have are the ones it has) and the state. From here the project is moving; an error gives the move up.
func (r *Repo) pack(to string, guest bool, have []string) (meta moveMeta, file string, err error) {
	if a, ok := r.away(); ok {
		return meta, "", fmt.Errorf("%s is built on %s, not here", r.Name(), a.On)
	}
	if m, ok := r.moving(); ok {
		return meta, "", fmt.Errorf("%s is on its way to %s already", r.Name(), m.To)
	}
	if g, ok := r.partGuest(); ok {
		return meta, "", fmt.Errorf("%s builds only a part of %s, for %s", machineName(), r.Name(), g.For)
	}
	base := r.Cfg.Base
	if rev(r.Main, "refs/heads/"+base) == "" {
		return meta, "", fmt.Errorf("the base branch %s does not exist", base)
	}
	f, on := r.conductFlag()
	meta = moveMeta{Move: newMoveID(), Proto: peerProto, Version: Version, From: machineName(), Name: r.Name(), Root: r.root(),
		Rel: homeRel(r.Main), Base: base, Refs: map[string]string{}, Conduct: on, Lanes: f.Lanes, Guest: guest}
	if err = writeJSON(r.p("moving.json"), movingMark{Move: meta.Move, To: to, At: time.Now(), Conduct: on, Lanes: f.Lanes}); err != nil {
		return meta, "", err
	}
	defer func() {
		if err != nil {
			r.resume(meta.Move)
		}
	}()
	if ps := r.parts(); len(ps) > 0 { // looked at once it is moving: a part sent meanwhile sees that, or is seen here
		return meta, "", fmt.Errorf("a part of %s is on %s: swairm send here first", r.Name(), ps[0].On)
	}
	if err = r.stopWork(to); err != nil {
		return meta, "", err
	}
	meta.Refs[base] = rev(r.Main, "refs/heads/"+base)
	meta.GitName, meta.GitEmail = mustGit(r.Main, "config", "user.name"), mustGit(r.Main, "config", "user.email")
	meta.Tag = r.newestTag(meta.Refs[base])
	for _, t := range r.all() {
		meta.Tickets++
		if t.State == Landed || t.State == Cancelled {
			continue
		}
		if sha := rev(r.Main, "refs/heads/"+r.Branch(t.ID)); sha != "" {
			meta.Refs[r.Branch(t.ID)] = sha
		}
	}
	file, err = r.writePack(&meta, have)
	return meta, file, err
}

// newestTag is the newest tag commit is built on, nil when there is none or it cannot be read.
func (r *Repo) newestTag(commit string) *movedTag {
	name := mustGit(r.Main, "describe", "--tags", "--abbrev=0", commit)
	if name == "" {
		return nil
	}
	tag := &movedTag{Name: name, SHA: rev(r.Main, "refs/tags/"+name)}
	for sha := tag.SHA; ; {
		switch mustGit(r.Main, "cat-file", "-t", sha) {
		case "commit":
			return tag
		case "tag":
		default:
			return nil
		}
		c := exec.Command("git", "cat-file", "tag", sha) // not git(): its output is trimmed, and the object is its exact bytes
		c.Dir = r.Main
		b, err := c.Output()
		if err != nil {
			return nil
		}
		tag.Objects = append(tag.Objects, b)
		first, _, _ := strings.Cut(string(b), "\n")
		sha = strings.TrimPrefix(first, "object ")
	}
}

// writePack writes the pack: meta.json, then repo.bundle when the receiver lacks commits, then the state's files
// under state/, then the repository's swairm.json under extra/ when git does not track it.
func (r *Repo) writePack(meta *moveMeta, have []string) (string, error) {
	dir := filepath.Join(machinesDir(), "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var refs, not []string
	for name := range meta.Refs {
		refs = append(refs, "refs/heads/"+name)
	}
	for _, h := range have {
		if r.hasCommit(h) {
			not = append(not, "^"+h)
		}
	}
	sort.Strings(refs)
	sort.Strings(not)
	bundle := filepath.Join(dir, meta.Move+".bundle")
	defer os.Remove(bundle)
	if n := mustGit(r.Main, append([]string{"rev-list", "--count"}, append(refs, not...)...)...); n != "" && n != "0" {
		if _, err := git(r.Main, append([]string{"bundle", "create", "--quiet", bundle}, append(refs, not...)...)...); err != nil {
			return "", err
		}
		meta.Bundle = true
	}
	file := filepath.Join(dir, meta.Move+".tar")
	f, err := os.Create(file)
	if err != nil {
		return "", err
	}
	tw := tar.NewWriter(f)
	add := func(name string, b []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err := tw.Write(b)
		return err
	}
	err = func() error {
		mb, _ := json.Marshal(meta)
		if err := add("meta.json", mb); err != nil {
			return err
		}
		if meta.Bundle {
			st, err := os.Stat(bundle)
			if err != nil {
				return err
			}
			if err := tw.WriteHeader(&tar.Header{Name: "repo.bundle", Mode: 0o644, Size: st.Size(), ModTime: time.Now()}); err != nil {
				return err
			}
			bf, err := os.Open(bundle)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, bf)
			bf.Close()
			if err != nil {
				return err
			}
		}
		dirs, files := moveDirs, moveFiles
		if meta.Part != nil { // only what belongs to its tickets
			dirs, files = nil, nil
			for _, n := range slices.Sorted(maps.Keys(meta.Part.files)) {
				if err := add("state/"+n, meta.Part.files[n]); err != nil {
					return err
				}
			}
		}
		for _, d := range dirs {
			err := filepath.WalkDir(r.p(d), func(p string, e fs.DirEntry, err error) error {
				if err != nil || !e.Type().IsRegular() {
					return nil // a folder, or a file that went meanwhile
				}
				n := e.Name()
				if strings.HasSuffix(n, ".lock") || strings.Contains(n, ".tmp") || d == "agents" && !strings.HasSuffix(n, ".json") {
					return nil
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return nil
				}
				if d == "agents" {
					b = endedAgent(b)
				}
				rel, _ := filepath.Rel(r.State, p)
				return add("state/"+filepath.ToSlash(rel), b)
			})
			if err != nil {
				return err
			}
		}
		for _, n := range files {
			b, err := os.ReadFile(r.p(n))
			if err != nil {
				continue
			}
			if n == "gate.json" { // a gate run is this machine's process
				var g map[string]json.RawMessage
				if json.Unmarshal(b, &g) == nil {
					delete(g, "pid")
					b, _ = json.Marshal(g)
				}
			}
			if err := add("state/"+n, b); err != nil {
				return err
			}
		}
		if b, err := os.ReadFile(filepath.Join(r.Main, "swairm.json")); err == nil {
			if _, err := git(r.Main, "ls-files", "--error-unmatch", "swairm.json"); err != nil {
				return add("extra/swairm.json", b)
			}
		}
		return nil
	}()
	if cerr := tw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(file)
		return "", err
	}
	return file, nil
}

// endedAgent is an agent's record as it leaves the machine: one that still counted as running is ended, since its
// process stays here.
func endedAgent(b []byte) []byte {
	var a Agent
	if json.Unmarshal(b, &a) != nil || !a.Ended.IsZero() {
		return b
	}
	a.Ended, a.Stopped = time.Now(), true
	out, err := json.Marshal(a)
	if err != nil {
		return b
	}
	return out
}

// release marks the project away once the receiver holds it, or ends the part of it that was built here. Only the
// move that packed it can. The move lock keeps a move from being released and given up at once.
func (r *Repo) release(move string) error {
	return withLock(r.p("move.lock"), func() error { return r.releaseHeld(move) })
}

func (r *Repo) releaseHeld(move string) error {
	m, ok := r.moving()
	if !ok || m.Move != move {
		return fmt.Errorf("the move of %s was given up on %s: it is built there again", r.Name(), machineName())
	}
	if r.partEnded().Move == move { // it ended, and the clearing was cut off
		r.clearPart(m)
		return nil
	}
	if _, part := r.partGuest(); part {
		return r.endPart(m)
	}
	if err := writeJSON(r.p("away.json"), awayMark{On: m.To, Since: time.Now(), Move: move, Conduct: m.Conduct, Lanes: m.Lanes}); err != nil {
		return err
	}
	// Its agents are turned off here in the files too, not only by the away mark: a swairm from before this
	// existed, should one ever run here again, must not build a project that is built on another machine.
	r.conductOff()
	for _, f := range []string{"moving.json", "guest.json", "away-sync.json"} {
		os.Remove(r.p(f))
	}
	os.RemoveAll(r.p("outbox"))
	r.event("SENT to %s: it is built there now", m.To)
	forget(r)
	return nil
}

// resume gives a move up: the project is built here again ("" gives up whichever move it is in).
func (r *Repo) resume(move string) {
	withLock(r.p("move.lock"), func() error {
		var m movingMark
		if readJSON(r.p("moving.json"), &m) != nil || move != "" && m.Move != move {
			return nil
		}
		if m.Move != "" && r.partEnded().Move == m.Move { // a part that went home stays there
			r.clearPart(m)
			return nil
		}
		os.Remove(r.p("moving.json"))
		r.event("MOVE to %s given up: it is built here again", m.To)
		return nil
	})
}

// ---- the receiver ----

// receiveDir is where a project that is sent here goes: the checkout this machine has of it, else the sender's
// folder below this user's home, else swairm-projects/<name> there. why says what is in the way.
func receiveDir(name, rel, root string) (dir string, r *Repo, why string) {
	if name == "" || name != filepath.Base(name) || name == allRepos {
		return "", nil, "it has no usable name"
	}
	if r, _, err := repoByName(name); err == nil {
		if !r.hasCommit(root) {
			return "", nil, fmt.Sprintf("another project named %s is on %s (%s)", name, machineName(), r.Main)
		}
		return r.Main, r, ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, err.Error()
	}
	dir = filepath.Join(home, "swairm-projects", name)
	if rel != "" && filepath.IsLocal(filepath.FromSlash(rel)) {
		dir = filepath.Join(home, filepath.FromSlash(rel))
	}
	st, err := os.Stat(dir)
	switch {
	case err != nil:
		return dir, nil, "" // made when it arrives
	case !st.IsDir():
		return "", nil, dir + " on " + machineName() + " is in the way"
	}
	if fileExists(filepath.Join(dir, ".git")) {
		if rev(dir, "HEAD") != "" {
			if _, err := git(dir, "cat-file", "-e", root+"^{commit}"); err != nil {
				return "", nil, "another repository is at " + dir + " on " + machineName()
			}
		}
		r, err := openRepo(dir)
		if err != nil {
			return "", nil, err.Error()
		}
		return r.Main, r, ""
	}
	if es, _ := os.ReadDir(dir); len(es) > 0 {
		return "", nil, dir + " on " + machineName() + " is in the way: it is not empty"
	}
	return dir, nil, ""
}

// mayReceive says why the project in r cannot come here from the machine from, "" when it can: it comes back from
// where this machine sent it, or this machine has no unfinished work on it.
func mayReceive(r *Repo, from string) string {
	if _, ok := r.moving(); ok {
		return r.Name() + " is itself on its way from " + machineName() + " to another machine"
	}
	if a, ok := r.away(); ok {
		if a.On != from {
			return fmt.Sprintf("%s has %s built on %s", machineName(), r.Name(), a.On)
		}
		return ""
	}
	if n := r.unfinished(); n > 0 {
		return fmt.Sprintf("%s is built on %s already (%d unfinished tickets there)", r.Name(), machineName(), n)
	}
	return ""
}

type offerAsk struct {
	Name string `json:"name"`
	Root string `json:"root"`
	Rel  string `json:"rel"`
	Base string `json:"base"`
	Part bool   `json:"part,omitempty"` // only a part of it is to come
}

type offerReply struct {
	OK   bool     `json:"ok"`
	Why  string   `json:"why,omitempty"`
	Dir  string   `json:"dir,omitempty"`
	Tip  string   `json:"tip,omitempty"`  // its base's commit, when it has the repository
	Have []string `json:"have,omitempty"` // commits it has: they need not be sent
}

// offer answers whether a project may come here and what of it is here already. It changes nothing.
func offer(in offerAsk, from string) offerReply {
	dir, r, why := receiveDir(in.Name, in.Rel, in.Root)
	if why == "" && r != nil {
		why = mayTake(r, from, in.Part)
	}
	if why != "" {
		return offerReply{Why: why}
	}
	out := offerReply{OK: true, Dir: dir}
	if r != nil {
		out.Tip, out.Have = rev(r.Main, "refs/heads/"+in.Base), r.tips()
	}
	return out
}

// stageMove unpacks a project sent by the machine from beside this machine's live state and moves its base
// forward. The project is not live here until promoteMove.
func stageMove(from string, body io.Reader) (meta moveMeta, err error) {
	tr := tar.NewReader(body)
	h, err := tr.Next()
	if err != nil || h.Name != "meta.json" {
		return meta, errors.New("what arrived is not a project")
	}
	if err := json.NewDecoder(tr).Decode(&meta); err != nil {
		return meta, err
	}
	if meta.Proto != peerProto {
		return meta, fmt.Errorf("%s runs swairm %s and %s runs %s: both need the same release to move a project", meta.From, meta.Version, machineName(), Version)
	}
	if meta.Move == "" || meta.Move != filepath.Base(meta.Move) || meta.Refs[meta.Base] == "" {
		return meta, errors.New("what arrived is not a project")
	}
	if p := meta.Part; p != nil && (p.Block <= 0 || p.Block%blockSize != 0) {
		return meta, fmt.Errorf("the part came with no numbers of its own (%d)", p.Block)
	}
	home := meta.Home && meta.Part != nil
	dir, r, why := receiveDir(meta.Name, meta.Rel, meta.Root)
	switch {
	case why != "":
	case home && r == nil:
		why = machineName() + " has no " + meta.Name
	case home:
		why = r.mayPartBack(from, meta.Part.Block)
	case r != nil:
		why = mayTake(r, from, meta.Part != nil)
	}
	if why != "" {
		return meta, errors.New(why)
	}
	if r == nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return meta, err
		}
		if _, err := git(dir, "init", "--quiet", "-b", meta.Base); err != nil {
			return meta, err
		}
		if r, err = openRepo(dir); err != nil {
			return meta, err
		}
	} else {
		own := *r // the board's copy stays as it is
		r = &own
	}
	stage := r.p("incoming", meta.Move)
	if !home { // two machines may bring their parts home at once
		os.RemoveAll(r.p("incoming")) // an earlier move that was never started
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return meta, err
	}
	defer func() {
		if err != nil {
			r.dropStaged(meta.Move)
		}
	}()
	write := func(to string) error {
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		f, err := os.Create(to)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return meta, fmt.Errorf("the project arrived incomplete: %v", err)
		}
		switch rel, isState := strings.CutPrefix(h.Name, "state/"); {
		case h.Name == "repo.bundle":
			b := filepath.Join(stage, "repo.bundle")
			if err := write(b); err != nil {
				return meta, err
			}
			_, err := git(r.Main, "fetch", "--quiet", "--no-tags", b, "+refs/heads/*:refs/swairm/incoming/"+meta.Move+"/*")
			os.Remove(b)
			if err != nil {
				return meta, err
			}
		case h.Name == "extra/swairm.json":
			if err := write(filepath.Join(stage, "extra", "swairm.json")); err != nil {
				return meta, err
			}
		case isState && movesWith(rel):
			if err := write(filepath.Join(stage, "state", filepath.FromSlash(rel))); err != nil {
				return meta, err
			}
		}
	}
	for name, sha := range meta.Refs {
		if !r.hasCommit(sha) {
			return meta, fmt.Errorf("the commits of %s did not arrive", name)
		}
	}
	if !home { // a part's line is merged, by its merge ticket
		if err := r.takeBase(meta.Base, meta.Refs[meta.Base]); err != nil {
			return meta, err
		}
	}
	os.MkdirAll(incomingDir(), 0o700)
	err = writeJSON(filepath.Join(incomingDir(), meta.Move+".json"), incoming{Move: meta.Move, Dir: r.Main, From: from, At: time.Now(), Meta: meta})
	return meta, err
}

// movesWith is whether rel, a path in a project's state, is one that moves with the project.
func movesWith(rel string) bool {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return false
	}
	top, _, nested := strings.Cut(rel, "/")
	if nested {
		return slices.Contains(moveDirs, top)
	}
	return slices.Contains(moveFiles, rel)
}

// takeBase moves this checkout's base forward to tip, a commit that landed on the machine the project comes from:
// a new checkout starts on it, any other fast-forwards, and a base with commits tip lacks is refused.
func (r *Repo) takeBase(base, tip string) error {
	ref := "refs/heads/" + base
	if rev(r.Main, "HEAD") == "" { // a checkout made for this project: no commit yet
		if _, err := git(r.Main, "update-ref", ref, tip); err != nil {
			return err
		}
		if _, err := git(r.Main, "symbolic-ref", "HEAD", ref); err != nil {
			return err
		}
		_, err := git(r.Main, "reset", "--hard", "--quiet")
		return err
	}
	old := rev(r.Main, ref)
	switch {
	case old == tip:
		return nil
	case old == "":
		_, err := git(r.Main, "update-ref", ref, tip)
		return err
	case !r.isAncestor(old, tip):
		return fmt.Errorf("%s on %s has commits the project's does not: bring them over first (git pull, or swairm send from there)", base, machineName())
	}
	own := *r
	own.Cfg.Base = base
	return own.moveBase(old, tip)
}

// dropStaged removes a move that was staged here and never started.
func (r *Repo) dropStaged(move string) {
	os.RemoveAll(r.p("incoming", move)) // this one only: the project may have been sent again since
	os.Remove(r.p("incoming"))
	for _, ref := range lines(mustGit(r.Main, "for-each-ref", "--format=%(refname)", "refs/swairm/incoming/"+move)) {
		git(r.Main, "update-ref", "-d", ref)
	}
	os.Remove(filepath.Join(incomingDir(), move+".json"))
}

type startedReply struct {
	Name    string `json:"name"`
	Tickets int    `json:"tickets"`
	Lanes   int    `json:"lanes"` // builder lanes its agents run with here, 0 when they are off
	Warn    string `json:"warn,omitempty"`
	Init    bool   `json:"init,omitempty"` // its init runs here now: nothing is built until it has passed
}

// promoteMove makes a staged project live here: its tickets' branches, its state in place of this machine's old
// copy, and its agents on as they were where it came from.
func promoteMove(move string) (out startedReply, err error) {
	recF := filepath.Join(incomingDir(), move+".json")
	var staged incoming
	if readJSON(recF, &staged) == nil && staged.home() {
		back, err := finishReturn(staged.Move)
		return startedReply{Name: staged.Meta.Name, Tickets: back.Landed + back.Left}, err
	}
	err = withLock(recF+".lock", func() error {
		var rec incoming
		if move == "" || move != filepath.Base(move) || readJSON(recF, &rec) != nil {
			return errors.New("no such project is waiting here: the move was given up, or is done")
		}
		r, err := openRepo(rec.Dir)
		if err != nil {
			return err
		}
		meta, stage := rec.Meta, r.p("incoming", move)
		if !fileExists(stage) {
			os.Remove(recF)
			return errors.New("what was staged for this move is gone")
		}
		for name, sha := range meta.Refs {
			if name == meta.Base {
				continue
			}
			if err := r.placeBranch(name, sha, rec.From); err != nil {
				return err
			}
		}
		// Its init is due before a ticket of it is here: a supervisor still at work must find nothing to start.
		if strings.TrimSpace(loadConfig(r.Main).Init) != "" || fileExists(filepath.Join(stage, "extra", "swairm.json")) {
			if j, err := r.job("init"); err == nil && !j.running() {
				os.Remove(r.jobFile("init")) // a run from an earlier stay: it says nothing of what arrives now
			}
			writeJSON(r.p("init.json"), initRec{Due: true})
		}
		for _, d := range moveDirs {
			os.RemoveAll(r.p(d))
			if from := filepath.Join(stage, "state", d); fileExists(from) {
				if err := os.Rename(from, r.p(d)); err != nil {
					return err
				}
			}
			os.MkdirAll(r.p(d), 0o755)
		}
		for _, n := range moveFiles {
			os.Remove(r.p(n))
			if from := filepath.Join(stage, "state", n); fileExists(from) {
				if err := os.Rename(from, r.p(n)); err != nil {
					return err
				}
			}
		}
		if meta.Part != nil { // what is made here is numbered from the part's own block
			if err := r.startAt(meta.Part.Block); err != nil {
				return err
			}
		}
		if b, err := os.ReadFile(filepath.Join(stage, "extra", "swairm.json")); err == nil && !fileExists(filepath.Join(r.Main, "swairm.json")) {
			os.WriteFile(filepath.Join(r.Main, "swairm.json"), b, 0o644)
		}
		was, _ := r.away() // when it comes back to the machine that sent it: the lanes it had here
		for _, f := range []string{"away.json", "away-sync.json", "moving.json", "guest.json"} {
			os.Remove(r.p(f))
		}
		os.RemoveAll(r.p("outbox"))
		if meta.Guest {
			g := guestMark{For: rec.From, Since: time.Now()}
			if meta.Part != nil {
				g.Part, g.Block = true, meta.Part.Block
			}
			writeJSON(r.p("guest.json"), g)
		}
		r.takeTag(meta.Tag, stage) // before its init runs, which may read it
		r.dropStaged(move)
		r.cfgRead = false
		r.freshConfig()
		r.register()
		if meta.Conduct {
			lanes := cmp.Or(was.Lanes, meta.Lanes, r.Cfg.Lanes) // this machine's own lane count, when it built the project before
			if f, on := r.conductFlag(); on {
				lanes = f.Lanes
			}
			if meta.Part != nil {
				lanes = cmp.Or(meta.Part.Lanes, r.partEnded().Lanes, lanes)
			}
			r.conductOn(lanes)
			out.Lanes = lanes
			if _, err := exec.LookPath(r.Cfg.Agent); err != nil {
				out.Warn = fmt.Sprintf("%s has no %q command on its daemon's PATH: its builders cannot start until it does", machineName(), r.Cfg.Agent)
			}
		} else {
			r.conductOff()
		}
		if w := r.takeAuthor(meta.GitName, meta.GitEmail); w != "" {
			out.Warn = strings.TrimSpace(out.Warn + "\n" + w)
		}
		out.Name, out.Tickets = r.Name(), meta.Tickets
		if meta.Part != nil {
			r.event("RECEIVED part from %s: %d tickets (%s); they are built here on a line of their own", rec.From, meta.Tickets, partName(meta.Part.What, meta.Part.Terms))
		} else {
			r.event("RECEIVED from %s: %d tickets; it is built here now", rec.From, meta.Tickets)
		}
		out.Init = r.arrived() // its init sets this machine up first (init.go)
		if cached, _, err := repoByName(r.Name()); err == nil {
			forget(cached)
		}
		return nil
	})
	return out, err
}

// placeBranch puts a ticket's branch that came from another machine at its commit there.
func (r *Repo) placeBranch(name, sha, from string) error {
	wt := r.WorktreePath(strings.TrimPrefix(name, "swarm/"))
	if fileExists(filepath.Join(wt, ".git")) && mustGit(wt, "symbolic-ref", "--quiet", "--short", "HEAD") == name {
		// A worktree this machine kept from before: what was written in it since is put aside, never lost.
		if mustGit(wt, "status", "--porcelain") != "" {
			git(wt, "stash", "push", "--include-untracked", "--quiet", "-m", "swairm: before "+r.Name()+" came from "+from)
		}
		_, err := git(wt, "reset", "--hard", "--quiet", sha)
		return err
	}
	_, err := git(r.Main, "update-ref", "refs/heads/"+name, sha)
	return err
}

// takeTag adds the tag that came with the project. A tag of that name here stays as it is, and one that cannot be
// taken is left out: the project is built without it.
func (r *Repo) takeTag(tag *movedTag, stage string) {
	if tag == nil || tag.Name == "" || rev(r.Main, "refs/tags/"+tag.Name) != "" {
		return
	}
	err := func() error {
		f := filepath.Join(stage, "tag")
		for _, b := range slices.Backward(tag.Objects) { // what a tag points at is there before the tag
			if err := os.WriteFile(f, b, 0o644); err != nil {
				return err
			}
			if _, err := git(r.Main, "hash-object", "-t", "tag", "-w", "--no-filters", f); err != nil {
				return err
			}
		}
		if !r.hasCommit(tag.SHA) {
			return errors.New("its commit is not here")
		}
		// The zero hash: only when there is no such tag yet.
		_, err := git(r.Main, "update-ref", "refs/tags/"+tag.Name, tag.SHA, strings.Repeat("0", len(tag.SHA)))
		return err
	}()
	if err != nil {
		r.event("TAG %s did not come along: %v", tag.Name, err)
	}
}

// takeAuthor makes sure git can commit in this checkout, as every builder must: when git knows no author here, the
// one the project's sender commits as is set for this repository alone. It is what to tell the owner when neither
// machine has one, "" otherwise.
func (r *Repo) takeAuthor(name, email string) string {
	if _, err := git(r.Main, "var", "GIT_AUTHOR_IDENT"); err == nil {
		return ""
	}
	if name != "" && email != "" {
		git(r.Main, "config", "--local", "user.name", name)
		git(r.Main, "config", "--local", "user.email", email)
		if _, err := git(r.Main, "var", "GIT_AUTHOR_IDENT"); err == nil {
			r.event("AUTHOR git knew none on %s: %s commits here as on the machine that sent the project", machineName(), r.Name())
			return ""
		}
	}
	return fmt.Sprintf("git knows no author on %s, and none came with the project, so its builders cannot commit there: git config --global user.name \"...\" and user.email \"...\" on either machine", machineName())
}

// settleIncoming finishes or drops each project staged here whose move stopped half way: the sender says whether
// it released it. The command that started the move gets a moment to finish it first.
func settleIncoming(e *Env) {
	settleParts(e)
	settleEnded()
	for _, f := range listJSON(incomingDir()) {
		var rec incoming
		if readJSON(f, &rec) != nil || time.Since(rec.At) < 45*time.Second {
			continue
		}
		drop := func(why string) {
			if r, err := openRepo(rec.Dir); err == nil {
				r.dropStaged(rec.Move)
			}
			os.Remove(f)
			e.say("%s MOVE of %s from %s dropped: %s", time.Now().Format(time.RFC3339), rec.Meta.Name, rec.From, why)
		}
		p, ok := peers()[rec.From]
		if !ok && rec.home() {
			continue // it may be all there is of the part: swairm send here <machine> --lost takes it
		}
		if !ok {
			drop(rec.From + " is not paired any more")
			continue
		}
		if rec.home() { // only its machine's plain word drops a part, not that it has no such project
			if s, err := p.moved(rec.Meta.Name, rec.Move); err != nil || s == "moving" {
				continue
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		resp, err := p.do(ctx, http.MethodGet, "/moved?project="+url.QueryEscape(rec.Meta.Name)+"&move="+url.QueryEscape(rec.Move), nil, "")
		if err != nil {
			cancel()
			continue // it answers later
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		cancel()
		switch strings.TrimSpace(string(b)) {
		case "released":
			if _, err := promoteMove(rec.Move); err != nil {
				e.say("%s MOVE of %s from %s could not be finished: %v", time.Now().Format(time.RFC3339), rec.Meta.Name, rec.From, err)
			} else {
				e.say("%s MOVE of %s from %s finished: it is built here", time.Now().Format(time.RFC3339), rec.Meta.Name, rec.From)
			}
		case "moving":
		default:
			drop("it gave the move up")
		}
	}
}

// ---- what a machine answers about moves ----

// projectHere is the project a paired machine names, or a 404.
func projectHere(w http.ResponseWriter, name string) *Repo {
	if name != "" && name != allRepos {
		if r, _, err := repoByName(name); err == nil {
			own := *r
			return &own
		}
	}
	http.Error(w, fmt.Sprintf("%s has no project %q", machineName(), name), http.StatusNotFound)
	return nil
}

func serveOffer(w http.ResponseWriter, req *http.Request) {
	var in offerAsk
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(offer(in, callerOf(req).Name))
}

func serveImport(w http.ResponseWriter, req *http.Request) {
	meta, err := stageMove(callerOf(req).Name, req.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"move": meta.Move})
}

func serveStart(w http.ResponseWriter, req *http.Request) {
	out, err := promoteMove(req.URL.Query().Get("move"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

type packAsk struct {
	Project string   `json:"project"`
	Have    []string `json:"have"`           // commits the asker has
	Part    int      `json:"part,omitempty"` // the block of the part it wants back, 0 for the whole project
}

// servePack packs a project that is built here, or a part of it, for the machine that asks: it takes it home.
func servePack(w http.ResponseWriter, req *http.Request) {
	var in packAsk
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r := projectHere(w, in.Project)
	if r == nil {
		return
	}
	var file string
	var err error
	if in.Part > 0 {
		_, file, err = r.packHome(callerOf(req).Name, in.Part, in.Have)
	} else {
		_, file, err = r.pack(callerOf(req).Name, false, in.Have)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer os.Remove(file)
	w.Header().Set("Content-Type", "application/x-tar")
	http.ServeFile(w, req, file)
}

func serveRelease(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	r := projectHere(w, q.Get("project"))
	if r == nil {
		return
	}
	if err := r.release(q.Get("move")); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Write([]byte("{}"))
}

func serveAbort(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	if r := projectHere(w, q.Get("project")); r != nil {
		if m, ok := r.moving(); ok && m.To == callerOf(req).Name {
			r.resume(q.Get("move"))
		}
		w.Write([]byte("{}"))
	}
}

// serveMoved says how a move from this machine stands: moving, released, or gone (given up, or never made).
func serveMoved(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	r := projectHere(w, q.Get("project"))
	if r == nil {
		return
	}
	state := "gone"
	if mv := q.Get("move"); mv != "" && r.partEnded().Move == mv {
		state = "released"
	} else if m, ok := r.moving(); ok && m.Move == q.Get("move") {
		state = "moving"
	} else if a, ok := r.away(); ok && a.Move == q.Get("move") {
		state = "released"
	} else if s := r.partMoved(q.Get("move")); s != "" {
		state = s
	}
	w.Write([]byte(state))
}

// ---- swairm send ----

// cmdSend moves this project: to a paired machine, which builds it from then on, or back here. With terms it sends
// a part of it (partsend.go), and send here brings the parts back (parthome.go).
func cmdSend(e *Env, r *Repo, args []string) int {
	lost, bad, target := false, false, ""
	var terms []string
	for _, a := range args {
		switch {
		case a == "--lost":
			lost = true
		case strings.HasPrefix(a, "-"):
			bad = true
		case target == "":
			target = a
		default:
			terms = append(terms, a)
		}
	}
	here := target == "here" // it takes one machine's name, no terms
	if bad || target == "" || lost && !here || here && (len(terms) > 1 || strings.Contains(strings.Join(terms, ""), ":")) {
		return e.usage("send <machine>   (it builds this project from now on)   ·   send <machine> <epic:E label:L ...>   (it builds that part of it)   ·   send here [<machine>] [--lost]   (bring it, or its parts, back)")
	}
	if os.Getenv("SWAIRM_AGENT") != "" {
		e.say("REFUSED only the owner moves a project to another machine")
		return 1
	}
	if here {
		return sendHere(e, r, strings.ToLower(strings.Join(terms, "")), lost)
	}
	if len(terms) > 0 {
		return sendPartTo(e, r, target, terms)
	}
	return sendTo(e, r, target)
}

func sizeOf(file string) string {
	st, err := os.Stat(file)
	switch {
	case err != nil:
		return "0 KB"
	case st.Size() < 1e6:
		return fmt.Sprintf("%d KB", (st.Size()+999)/1000)
	}
	return fmt.Sprintf("%.1f MB", float64(st.Size())/1e6)
}

// noInit is the refusal of a project that does not say how a machine is set up for it, "" when it does.
func (r *Repo) noInit() string {
	if strings.TrimSpace(r.Cfg.Init) != "" {
		return ""
	}
	return fmt.Sprintf("REFUSED %s has no init in swairm.json: the command that sets a machine up with everything the project needs. It runs on the machine the project is sent to, before anything is built there. Set it (swairm help config says what it must do): swairm config init='<command>'", r.Name())
}

func sendTo(e *Env, r *Repo, target string) int {
	if a, ok := r.away(); ok {
		e.say("AWAY %s is built on %s. Bring it back first: swairm send here", r.Name(), a.On)
		return 1
	}
	if ps := r.parts(); len(ps) > 0 {
		e.say("REFUSED a part of %s is on %s: swairm send here first", r.Name(), ps[0].On)
		return 1
	}
	if g, ok := r.partGuest(); ok {
		e.say("REFUSED %s builds a part of %s for %s: only %s sends it on", machineName(), r.Name(), g.For, g.For)
		return 1
	}
	if why := r.noInit(); why != "" {
		e.say("%s", why)
		return 1
	}
	p, err := peerNamed(target)
	if err != nil {
		return e.fail(err)
	}
	h, err := p.info()
	if err != nil {
		return e.fail(err)
	}
	if h.Proto != peerProto {
		e.say("REFUSED %s runs swairm %s and this machine %s: both need the same release to move a project", p.Name, h.Version, Version)
		return 1
	}
	base := r.Cfg.Base
	tip := rev(r.Main, "refs/heads/"+base)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	var off offerReply
	err = p.call(ctx, "/offer", offerAsk{Name: r.Name(), Root: r.root(), Rel: homeRel(r.Main), Base: base}, &off)
	cancel()
	if err != nil {
		return e.fail(err)
	}
	if !off.OK {
		e.say("REFUSED %s", off.Why)
		return 1
	}
	if off.Tip != "" && off.Tip != tip && !r.isAncestor(off.Tip, tip) {
		e.say("REFUSED %s on %s has commits this checkout does not: bring them here first (git pull from it), then send", base, p.Name)
		return 1
	}
	e.say("SENDING %s to %s: its agents stop and their work is saved", r.Name(), p.Name)
	meta, file, err := r.pack(p.Name, true, off.Have)
	if err != nil {
		e.say("NOT SENT %v", err)
		return 1
	}
	defer os.Remove(file)
	if err := p.importPack(file); err != nil {
		r.resume(meta.Move)
		e.say("NOT SENT %v\n%s is built here as before", err, r.Name())
		return 1
	}
	if err := r.release(meta.Move); err != nil {
		e.say("NOT SENT %v", err)
		return 1
	}
	st, err := p.startMove(meta.Move)
	follows := fmt.Sprintf("This checkout follows its %s; its board and commands work from here. Back: swairm send here", base)
	if err != nil {
		e.say("SENT %s to %s (%d tickets, %s), not started there yet: %v\n%s starts it by itself once it reaches this machine. %s", r.Name(), p.Name, meta.Tickets, sizeOf(file), err, p.Name, follows)
		return 0
	}
	agents := "its agents are off there, as they were here (swairm conduct on)"
	if st.Lanes > 0 {
		agents = fmt.Sprintf("it is built there with %d lanes", st.Lanes)
	}
	e.say("SENT %s to %s: %d tickets, %s; %s. %s", r.Name(), p.Name, meta.Tickets, sizeOf(file), agents, follows)
	if st.Warn != "" {
		e.say("WARN %s", st.Warn)
	}
	if a, ok := r.away(); ok && st.Init { // its init sets that machine up now: how it went, while it is quick
		e.say("INIT runs on %s: nothing is built there until it has passed", p.Name)
		return e.forward(r, a, "init", []string{"--for", "3"})
	}
	return 0
}

// importPack has the machine stage what file holds.
func (p Peer) importPack(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	resp, err := p.do(ctx, http.MethodPost, "/import", f, "application/x-tar")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return replyErr(p, resp)
	}
	return nil
}

// startMove has the machine start what it staged, once this one has released it.
func (p Peer) startMove(move string) (st startedReply, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err = p.call(ctx, "/start?move="+url.QueryEscape(move), nil, &st)
	return st, err
}

func sendHere(e *Env, r *Repo, machine string, lost bool) int {
	a, ok := r.away()
	if ok && machine != "" && !strings.Contains(a.On, machine) {
		e.say("NONE %s is built on %s, not on %s", r.Name(), a.On, machine)
		return 1
	}
	if !ok && (machine != "" || len(r.parts()) > 0) {
		return partsHere(e, r, machine, lost)
	}
	if !ok {
		e.say("HERE %s is built on this machine", r.Name())
		return 0
	}
	if lost {
		for _, f := range []string{"away.json", "away-sync.json"} {
			os.Remove(r.p(f))
		}
		if a.Conduct {
			r.conductOn(cmp.Or(a.Lanes, r.Cfg.Lanes))
		}
		r.event("TAKEN BACK as it was sent to %s on %s", a.On, a.Since.Format("Jan 2 15:04"))
		forget(r)
		e.say("TAKEN BACK %s as it was when it went to %s on %s. What %s did since is not here, except the commits this checkout already followed: a ticket that landed there since is still open here (swairm status). If %s still has it, turn its agents off there.",
			r.Name(), a.On, a.Since.Format("Jan 2 15:04"), a.On, a.On)
		return 0
	}
	p, ok := peers()[a.On]
	if !ok {
		e.say("NOT PAIRED %s, which builds %s, is not paired with this machine any more: swairm pair, or swairm send here --lost", a.On, r.Name())
		return 1
	}
	if err := r.awaySync(a); err != nil { // this checkout's base and the one there agree before the project moves
		e.say("NOT SYNCED %v\nOnce that is settled: swairm send here. To take it back as it was sent instead: swairm send here --lost", err)
		return 1
	}
	e.say("FETCHING %s from %s: its agents stop there and their work is saved", r.Name(), p.Name)
	b, _ := json.Marshal(map[string]any{"project": r.Name(), "have": r.tips()})
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	resp, err := p.do(ctx, http.MethodPost, "/pack", strings.NewReader(string(b)), "application/json")
	if err == nil && resp.StatusCode != http.StatusOK {
		err = replyErr(p, resp)
		resp.Body.Close()
	}
	if err != nil {
		e.say("NOT FETCHED %v", err)
		return 1
	}
	meta, err := stageMove(p.Name, resp.Body)
	resp.Body.Close()
	gaveUp := func() {
		c, stop := context.WithTimeout(context.Background(), 30*time.Second)
		p.call(c, "/abort?project="+url.QueryEscape(r.Name())+"&move="+url.QueryEscape(meta.Move), nil, nil)
		stop()
	}
	if err != nil {
		gaveUp()
		e.say("NOT FETCHED %v\n%s is built on %s as before", err, r.Name(), p.Name)
		return 1
	}
	c, stop := context.WithTimeout(context.Background(), time.Minute)
	err = p.call(c, "/release?project="+url.QueryEscape(r.Name())+"&move="+url.QueryEscape(meta.Move), nil, nil)
	stop()
	if err != nil {
		r.dropStaged(meta.Move)
		gaveUp()
		e.say("NOT FETCHED %v\n%s is built on %s as before", err, r.Name(), p.Name)
		return 1
	}
	st, err := promoteMove(meta.Move)
	if err != nil {
		e.say("FETCHED %s, not started yet: %v\nThe daemon tries again within a minute", r.Name(), err)
		return 1
	}
	agents := "its agents are off (swairm conduct on)"
	if st.Lanes > 0 {
		agents = fmt.Sprintf("it is built here with %d lanes", st.Lanes)
	}
	e.say("HERE %s is back from %s: %d tickets; %s", r.Name(), p.Name, st.Tickets, agents)
	if st.Warn != "" {
		e.say("WARN %s", st.Warn)
	}
	if st.Init {
		e.say("INIT runs here: nothing is built until it has passed")
		return cmdInit(e, r, "main", []string{"--for", "3"})
	}
	return 0
}
