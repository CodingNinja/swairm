package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Repo is one repository's swarm: its main checkout, git common dir and state dir.
type Repo struct {
	Main   string // main worktree (where the base branch normally lives)
	Common string // absolute git common dir
	State  string // <common>/swarm
	Cfg    Config
	Ticket string // ticket of the worktree we were run in, "" in the main checkout
	Cwd    string
	By     string // who acts through it, for a ticket's dates: an agent's name or "owner"; "" is swairm itself

	cfgMod  time.Time // swairm.json's modification time when Cfg was read (freshConfig)
	cfgRead bool
}

func (r *Repo) p(parts ...string) string {
	return filepath.Join(append([]string{r.State}, parts...)...)
}

// Name is a short, machine-unique label for the repository.
func (r *Repo) Name() string { return filepath.Base(r.Main) }

func (r *Repo) WorktreePath(id string) string { return filepath.Join(r.Main, ".worktrees", id) }
func (r *Repo) Branch(id string) string       { return "swarm/" + id }

// openRepo finds the repository that dir belongs to and makes sure the state dir exists.
func openRepo(dir string) (*Repo, error) {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, errors.New("not in a git repository")
	}
	common, err := git(dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	common = clean(common)
	top = clean(top)
	r := &Repo{Common: common, State: filepath.Join(common, "swarm"), Cwd: dir}
	// The main checkout is the directory holding the common dir (non-bare repos).
	r.Main = filepath.Dir(common)
	if filepath.Base(common) != ".git" {
		r.Main = top
	}
	if rel, err := filepath.Rel(filepath.Join(r.Main, ".worktrees"), top); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
		r.Ticket = strings.Split(rel, string(filepath.Separator))[0]
	}
	for _, d := range []string{"tickets", "epics", "alive", "locks", "msgs", "questions", "seen", "jobs", "runs", "seq"} {
		if err := os.MkdirAll(r.p(d), 0o755); err != nil {
			return nil, err
		}
	}
	r.freshConfig()
	ensureExcluded(common)
	return r, nil
}

func clean(p string) string {
	if e, err := filepath.EvalSymlinks(p); err == nil {
		return e
	}
	return filepath.Clean(p)
}

// ensureExcluded keeps .worktrees/ out of git status without touching any committed file.
func ensureExcluded(common string) {
	f := filepath.Join(common, "info", "exclude")
	b, _ := os.ReadFile(f)
	if strings.Contains(string(b), "/.worktrees/") {
		return
	}
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	s := string(b)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	_ = os.WriteFile(f, []byte(s+"/.worktrees/\n"), 0o644)
}

// writeJSON writes v atomically (temp file and rename), so readers never see half a record.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// next allocates the next number of a sequence (messages, questions, ticket ids). It steps over every block given
// out: those numbers are made on the machine that builds a part of the project. Caller holds no lock.
func (r *Repo) next(kind string) (int, error) {
	n := 0
	err := withLock(r.p("seq", kind+".lock"), func() error {
		n = r.counter(kind) + 1
		for _, b := range r.blocks() { // ascending, so two in a row are both stepped over
			if n >= b && n < b+blockSize {
				n = b + blockSize
			}
		}
		return os.WriteFile(r.p("seq", kind), []byte(strconv.Itoa(n)), 0o644)
	})
	return n, err
}

// blockSize is how many numbers a machine that builds a part of the project gets for the tickets, questions and
// messages made there, so an id means one thing on both machines (decision 0097).
const blockSize = 10000

// blocks are the starts of the blocks given out, ascending.
func (r *Repo) blocks() []int {
	var bs []int
	_ = readJSON(r.p("seq", "blocks"), &bs)
	slices.Sort(bs)
	return bs
}

// newBlock gives out the next block: the first multiple of blockSize above every counter and above the last block.
// It holds every counter's lock while it looks and writes, so no counter runs into the block it gives out.
func (r *Repo) newBlock() (int, error) {
	block := 0
	err := withLock(r.p("seq", "blocks.lock"), func() error {
		es, err := os.ReadDir(r.p("seq"))
		if err != nil {
			return err
		}
		var kinds []string
		for _, e := range es { // a lock or a temporary file has a dot in its name, a counter has none
			if n := e.Name(); n != "blocks" && !strings.Contains(n, ".") {
				kinds = append(kinds, n)
			}
		}
		var give func(kinds []string, top int) error
		give = func(kinds []string, top int) error {
			if len(kinds) > 0 {
				return withLock(r.p("seq", kinds[0]+".lock"), func() error {
					return give(kinds[1:], max(top, r.counter(kinds[0])))
				})
			}
			bs := r.blocks()
			if len(bs) > 0 {
				top = max(top, bs[len(bs)-1])
			}
			block = (top/blockSize + 1) * blockSize
			return writeJSON(r.p("seq", "blocks"), append(bs, block))
		}
		return give(kinds, 0)
	})
	if err != nil {
		return 0, err
	}
	return block, nil
}

// counter is the last number a sequence gave out.
func (r *Repo) counter(kind string) int {
	b, _ := os.ReadFile(r.p("seq", kind))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

// namedKinds are the counters whose numbers name things to people, on every machine that builds the project.
var namedKinds = []string{"ticket", "fix", "merge", "question", "msg"}

// startAt has this machine number what it makes from block+1: the block is its own, so its counters do not step
// over it. A counter that is in the block already stays, so doing it again never gives a number out twice.
func (r *Repo) startAt(block int) error {
	if block <= 0 || block%blockSize != 0 {
		return fmt.Errorf("%d is not the start of a block of %d numbers", block, blockSize)
	}
	err := withLock(r.p("seq", "blocks.lock"), func() error {
		bs := r.blocks()
		if !slices.Contains(bs, block) {
			return nil
		}
		return writeJSON(r.p("seq", "blocks"), slices.DeleteFunc(bs, func(b int) bool { return b == block }))
	})
	for _, k := range namedKinds {
		if err != nil {
			return err
		}
		err = withLock(r.p("seq", k+".lock"), func() error {
			if n := r.counter(k); n >= block && n < block+blockSize {
				return nil
			}
			return os.WriteFile(r.p("seq", k), []byte(strconv.Itoa(block)), 0o644)
		})
	}
	return err
}

// listJSON returns the record files in dir sorted by name.
func listJSON(dir string) []string {
	es, _ := os.ReadDir(dir)
	var out []string
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".json") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// touch records that the agent working on a ticket is alive.
func (r *Repo) touch(id string) {
	f := r.p("alive", id)
	now := time.Now()
	if err := os.Chtimes(f, now, now); err != nil {
		_ = os.WriteFile(f, nil, 0o644)
	}
}

// heard returns how long ago the ticket's agent was last heard from (a large value if never). A start that was
// cut off counts as never: nobody is building the ticket, whatever its heartbeat says, so it is taken at once.
func (r *Repo) heard(id string) time.Duration {
	if r.startCut(id) {
		return 1000 * time.Hour
	}
	st, err := os.Stat(r.p("alive", id))
	if err != nil {
		return 1000 * time.Hour
	}
	return time.Since(st.ModTime())
}

// markStart notes, while a ticket is being claimed, which process is starting it and how far the ticket had read
// its messages: from marking it building until its builder runs (the worktree checkout between can take a while on
// a big repository). A start makes the card, and the card marks the messages on it read. When the start before
// was cut off, that card was lost with it and no builder read it, so its messages are unread again (decision
// 0087): three builders started after one restart with cards that had lost the day's message to everyone.
func (r *Repo) markStart(id string) {
	os.MkdirAll(r.p("starting"), 0o755)
	if pid, seen := r.startMark(id); pid > 0 && !alive(pid) && seen >= 0 && seen < r.seen(id) {
		os.WriteFile(r.p("seen", id), []byte(strconv.Itoa(seen)), 0o644)
	}
	os.WriteFile(r.p("starting", id), []byte(fmt.Sprintf("%d %d", os.Getpid(), r.seen(id))), 0o644)
}

// startMark reads a ticket's start mark: the process starting it, and the last message the ticket had read when
// that start began. 0 and -1 stand for what is not there: no mark, or one from before it held the message.
func (r *Repo) startMark(id string) (pid, seen int) {
	seen = -1
	b, err := os.ReadFile(r.p("starting", id))
	if err != nil {
		return 0, -1
	}
	f := strings.Fields(string(b))
	if len(f) > 0 {
		pid, _ = strconv.Atoi(f[0])
	}
	if len(f) > 1 {
		if n, err := strconv.Atoi(f[1]); err == nil {
			seen = n
		}
	}
	return pid, seen
}

func (r *Repo) unmarkStart(id string) { os.Remove(r.p("starting", id)) }

// startCut: a building ticket's start never finished, because the process starting it (the daemon, restarted by
// a deploy, or a swairm start) was killed between marking it building and starting its builder. Either its start
// mark names a process that is gone, or it has no mark and no worktree (a builder always has one).
func (r *Repo) startCut(id string) bool {
	if fileExists(r.p("starting", id)) {
		pid, _ := r.startMark(id)
		return pid > 0 && !alive(pid)
	}
	return !fileExists(r.WorktreePath(id))
}

func (r *Repo) stale() time.Duration {
	return time.Duration(r.Cfg.StaleMinutes) * time.Minute
}

// event appends one line to the activity log the board shows.
func (r *Repo) event(format string, a ...any) {
	f, err := os.OpenFile(r.p("events.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	line := fmt.Sprintf(format, a...)
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
	f.Close()
	r.eventSpan(line)
}

func ago(d time.Duration) string {
	switch {
	case d >= 999*time.Hour:
		return "never"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 10*time.Hour && int(d.Minutes())%60 > 0: // keep the minutes: 1h25m, not 1h for a whole hour
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// machineHome is the per-machine directory (repo registry, heavy slots).
func machineHome() string {
	if h := os.Getenv("SWAIRM_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".swarm")
}

// register adds the repository to the machine registry the board reads.
func (r *Repo) register() {
	home := machineHome()
	_ = os.MkdirAll(home, 0o755)
	f := filepath.Join(home, "repos.json")
	_ = withLock(f+".lock", func() error {
		var repos map[string]string
		_ = readJSON(f, &repos)
		if repos == nil {
			repos = map[string]string{}
		}
		if repos[r.Main] != "" {
			return nil
		}
		repos[r.Main] = r.Name()
		return writeJSON(f, repos)
	})
}

func registeredRepos() map[string]string {
	var repos map[string]string
	_ = readJSON(filepath.Join(machineHome(), "repos.json"), &repos)
	return repos
}
