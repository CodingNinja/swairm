package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// configHelp is `swairm help config`: every setting, one line each (a test keeps it complete). `swairm config` lists
// the keys in this order.
const configHelp = `swairm.json, in the main checkout. Every key is optional; swairm config key=value sets one.
base           branch tickets land on (default main, else master)
merge_strategy how a ticket lands, always rebased onto the base first, which then fast-forwards: "squash"
               (default) one commit "<id>: <title>"; "rebase" the ticket's own commits; "merge" a merge commit
               over them. Builders resolve a conflict by rebasing, never by merging the base in
merge_check    the command a merge ticket, which merges what another machine built, must pass before it lands: a
               build and a quick test that both sides still work together (none: only that no conflict marker is left)
gate           the full test command, run on the base by itself (gate_mode) and on request (swairm gate)
gate_mode      when the gate runs by itself, always only if tickets have landed since its last run:
               "schedule" (default) once a day at gate_at; "idle" when the machine is quiet (gate_load), at most
               once an hour and at the latest a day after the last run; "every" after gate_every landings;
               "manual" never. A mode picked on the board is kept in the repository's state and holds until one
               of these keys changes
gate_at        schedule: local "HH:MM" of the daily gate (default 03:00)
gate_load      idle: the 1-minute load must be under this percent of the cores (default 50)
gate_every     every: landings between runs (default 5)
gate_rerun     how a red gate's fix ticket reruns only the failed tests, one rule per test runner:
               "pytest": {"run": "pytest {tests}", "match": "^FAILED (\\S+?)(?: - |$)"}
               match: a pattern with one group, applied to each gate log line (colours stripped); run: {tests} is
               replaced by the quoted tests it found
heavy_checks   words that make a check heavy, so it waits for a heavy slot
heavy_alone    words: jobs and checks whose command has the same one are heavy and run one at a time here (for a
               command that works on data outside its worktree, so two copies would share it); never a server
               (a job whose name stuck.servers matches)
light_checks   words that keep a command light: a check, gate or job command with one of them is never heavy or
               run alone because of a heavy_checks or heavy_alone word, such as a flag that only lists tests (the
               --heavy marker still makes it heavy; the word covers the whole command)
heavy_own      heavy slots of this repository's own: its heavy jobs take one of these, whatever other
               repositories run, and no other repository's job takes one (default none: its heavy jobs take
               one of the machine's heavy_slots, shared with every repository that sets none)
stale_minutes  a builder not heard from this long can be taken over (default 20)
worktree_reset shell command the daemon runs in a ticket's worktree just before its builder starts (a worktree
               can be a landed ticket's, moved: redo what its tools made there, such as an environment); the
               builder is told its result and the end of its log. None: nothing runs
init           the command that sets a machine up with everything this project needs (its runtimes, tools and
               dependencies). It installs what it can; what only you can do (a login, a licence, a password) it
               says on its last lines and exits non-zero, and swairm tells you those lines. It runs in the main
               checkout when the project arrives on a machine (swairm send, which refuses a project without
               one) and by swairm init, and must be safe to run again; nothing is built on a machine a project
               arrived on until it has passed there
stuck          when the daemon takes a building ticket for stuck, in minutes (-1: never):
               {"job": 30, "save": 60, "wait": 30, "again": 120, "servers": "^(preview|dev-.*)$",
               "investigators": 3, "investigator_minutes": 15}
               job: a job of its has run this long (servers: a pattern for job names meant to run for hours);
               save: nothing saved, with no job or wait running; wait: a wait, except for a landing or a job.
               A short investigator agent (agent_models.investigator) looks at each ticket, stops a wasted,
               duplicate or hung job or tells the builder; the owner is notified of what it cannot fix, and of a
               wait for an answer at once. again: the same thing is not looked at again this long;
               investigators: at most this many at once; investigator_minutes: one is stopped after this long
notify         command run for a question, message or alert for the owner instead of Herald; $TITLE $MESSAGE $URL are set
notify_tags    the notifications you get: a profile, quiet (only what is for you), standard (the default: also what
               needs a look) or verbose (everything), or the boxes you tick. One is sent when its kind is ticked
               and, for a ticket's, the ticket's priority too. On the command line, a profile or the boxes' names:
               notify_tags=quiet, notify_tags=question,landed,job-failed,p1
shared         globs never locked, such as lockfiles; git-ignored and generated files never are anyway
dir_lock_at    a ticket that changes this many files in one directory locks the directory (default 6)
agent          the agent command (default claude)
lanes          builders at once (default 3)
spread         paired machines that are sent features of this project by themselves, each with its builder lanes
               there (0: as many as it last built the project with): {"<machine>": 6}; one machine:
               spread.<machine>=6, spread.<machine>= removes it. A machine that builds no part of the project is
               sent the feature with the most tickets that are ready or waiting, less those that someone waits for,
               those in the focus and those that wait for an unfinished ticket outside them, before the lanes here
               start one of them. That is a plain rule: it does not judge which feature gains most
               (swairm send <machine> <terms> sends one you pick). Needs init (default none)
spread_min     spread: the fewest tickets worth sending (default 5)
max_context    an agent is told to wrap up at this context size (default 150000)
stop_context   an agent told to wrap up is stopped at this context size (default 1.4 x max_context)
type_context   max_context for the tickets of a type: {"review": 300000}. A ticket's own comes first (ticket set
               <id> max_context=300k). The stop and the ticket's token budget grow with a raised limit. It
               holds up to three quarters of the model's context window, known once a run on it has ended
handover_grow  each time a ticket's agent hands over at its limit, the ticket's context limit grows this many
               times, up to three quarters of the model's context window, and its token budget too (default 4, 1
               never). Below its limit an agent is reminded every max_context to be token efficient
max_tries      agents that end without landing or submitting a ticket before it goes on hold (default 4)
stop_blocks    how often a builder that ends before its ticket is done is sent back (default 2, -1 never)
hurry_after    minutes a ticket being built may hold up a waiting builder or a ticket that has not started before its
               builder is told to wrap up, more firmly the more pressing the ticket held up, and file the rest as
               follow-ups (default 2, -1 never); never in a builder's first 10 minutes on its ticket
pause_minutes  launching pauses this long after an agent fails at once, doubling up to an hour (default 5)
review_every   minutes: a reviewer looks at a queue that has not changed again after this long (default 15)
review_batch   tickets one reviewer agent reviews at most (default 10)
answerers      questions to the conductor answered at once, each by its own agent (agent_models.answerer, default
               opus) that answers, then ends when the asker confirms (swairm confirm), answering a follow-up
               (swairm followup) first (default 3, -1: none, coordinator shifts answer them)
conductor_away minutes: a conductor session counts as there this long after its last command (default 10)
token_warn     the board flags a ticket past this many tokens, red at twice; tokens are priced as input: output
               ×5, cache writes ×1.25, cache reads ×0.1 (default 1500000)
agent_models   model per role: {"builder": "sonnet", "conductor": "...", "reviewer": "...", "answerer": "opus"};
               a ticket's model wins. merger: the builder of a merge ticket (default fable)
conduct        false: creating tickets does not turn agents on
agent_tools    the tools a claude agent loads (default Bash, Read, Edit, Write)
agent_mcp      true: agents keep their MCP servers
env            variables set for every check, the gate and every swairm run job; checks get no others
brief_common   text shown on every builder's card
know_cmd       how builders find things in this repository, shown on the card
areas          {"ui": ["web/**"], ...}: tags tickets on the board by where their scope lies

Machine settings, in ~/.swarm/config.json, shared by every repository on the machine:
heavy_slots    heavy jobs (builds, test suites) that run on the machine at once, shared by every repository that
               has no heavy_own (default 3)
board_port     the board's port (default 8770; the development binary swairm-dev uses the one above it); the
               daemon moves to it when it next restarts
board_name     the name the daemon gives the board with berth when it starts, if berth is installed: https://<name>.<the
               machine's berth domain> (default swairm; the development binary swairm-dev uses swairm-dev, and adds
               -dev to a name you set; "" or off: do not register; applies at the daemon's next restart)
machine_name   what other machines call this one (default: the host's name); swairm pair and machines show it
rc             true: control swairm from claude.ai or the Claude app: the daemon keeps a Claude Code Remote
               Control server running on this machine (default true; false in a machine home set with
               SWAIRM_HOME). Claude Code asks two questions before its first start on a machine: swairm rc on,
               in a terminal, has you answer them. swairm rc off turns it off. Agents cannot set the rc settings
rc_after       minutes: a question, message or alert for you that nobody has dealt with after this long is told
               to the Remote Control session, which can push it to your phone (default 2, -1 never)
rc_awake       true: while the Remote Control server runs, a Mac on mains power does not go to sleep by itself
               (default true)`

// Config is swairm.json in the main checkout. Every key is optional; unknown keys are ignored.
type Config struct {
	Base string `json:"base"` // base branch; default: main, else master, else the main checkout's branch
	// MergeStrategy is how a ticket lands once rebased onto the base: squash (default), rebase or merge.
	MergeStrategy string `json:"merge_strategy"`
	MergeCheck    string `json:"merge_check"` // a merge ticket's check beside the one for conflict markers (merge.go)
	Gate          string `json:"gate"`        // the full test command run on the base, by itself in its mode and on request
	// When the gate runs by itself (see GateMode): the mode, and one value for each mode that has one.
	GateMode  string `json:"gate_mode"`  // schedule (default), idle, every, manual
	GateAt    string `json:"gate_at"`    // schedule: local time "HH:MM" of the daily run (default 03:00)
	GateLoad  int    `json:"gate_load"`  // idle: percent of the cores the 1-minute load must be under (default 50)
	GateEvery int    `json:"gate_every"` // every: landings between runs (default 5)
	// GateRerun reruns only the tests a red gate failed: rules by a name the repository picks. A red base's fix
	// ticket checks with the rules' commands instead of the whole gate.
	GateRerun     map[string]RerunRule `json:"gate_rerun"`
	HeavyChecks   []string             `json:"heavy_checks"`   // words that make a ticket's check heavy (it waits for a heavy slot); the repo's own, none built in
	HeavyAlone    []string             `json:"heavy_alone"`    // words: jobs whose command has the same one are heavy and never run together in this repository
	LightChecks   []string             `json:"light_checks"`   // words that keep a command light whatever heavy_checks or heavy_alone words it has
	HeavyOwn      int                  `json:"heavy_own"`      // heavy slots of this repository's own; 0: it shares the machine's (slotPool)
	StaleMinutes  int                  `json:"stale_minutes"`  // a builder not heard from for this long can be taken over (default 20)
	WorktreeReset string               `json:"worktree_reset"` // run in a ticket's worktree just before the daemon starts its builder (spare.go)
	Init          string               `json:"init"`           // sets a machine up with everything the project needs: run when it arrives on one (init.go)
	Stuck         StuckCfg             `json:"stuck"`          // the watcher's limits (see stuck.go)
	Notify        string               `json:"notify"`         // command run for a question, message or alert for the human, instead of Herald; $TITLE $MESSAGE $URL set
	NotifyTags    []string             `json:"notify_tags"`    // the notifications sent: kinds and priorities ticked (see notify.go, sends)
	Shared        []string             `json:"shared"`         // globs never locked (lockfiles); ignored and generated files never are (neverLocked)
	DirLockAt     int                  `json:"dir_lock_at"`    // this many changed files in one directory lock the directory (default 6)

	// swairm conduct: the zero-token supervisor that runs headless agents.
	Agent          string            `json:"agent"`          // the agent command (default "claude")
	Lanes          int               `json:"lanes"`          // builders at once (default 3)
	Spread         map[string]int    `json:"spread"`         // machine -> builder lanes there: the machines sent features by themselves (spread.go)
	SpreadMin      int               `json:"spread_min"`     // the fewest tickets of a feature that are sent so (default 5)
	MaxContext     int               `json:"max_context"`    // an agent is told to wrap up at this context size (default 150000)
	StopContext    int               `json:"stop_context"`   // and stopped at this one (default 1.4 x max_context)
	TypeContext    map[string]int    `json:"type_context"`   // max_context for the tickets of a type; a ticket's own max_context comes first (limits.go)
	HandoverGrowth int               `json:"handover_grow"`  // each hand-over multiplies the ticket's limit and token budget by this (default 4, 1 never)
	MaxTries       int               `json:"max_tries"`      // agents ending without landing or submitting before the ticket is held (default 4)
	StopBlocks     int               `json:"stop_blocks"`    // the Stop hook sends an unfinished builder back this often (default 2, -1 never)
	HurryAfter     int               `json:"hurry_after"`    // minutes a building ticket may hold up another before its builder is told to land what it has (default 2, -1 never)
	PauseMinutes   int               `json:"pause_minutes"`  // launching pauses this long after an agent fails at once, doubling to an hour (default 5)
	ReviewEvery    int               `json:"review_every"`   // minutes before an unchanged review queue gets a reviewer again (default 15)
	ReviewBatch    int               `json:"review_batch"`   // tickets one reviewer agent reviews at most (default 10)
	Answerers      int               `json:"answerers"`      // questions to the conductor answered at once, each by its own agent (default 3, -1 none)
	ConductorAway  int               `json:"conductor_away"` // minutes a conductor session counts as there after its last command (default 10)
	TokenWarn      int               `json:"token_warn"`     // the board flags a ticket past this many priced tokens, red at twice (default 1500000)
	Models         map[string]string `json:"agent_models"`   // model per role: builder, conductor, reviewer, investigator, answerer, merger (a ticket's model wins)
	Conduct        *bool             `json:"conduct"`        // false: creating tickets does not turn agents on
	// A claude agent loads only these tools (default Bash, Read, Edit, Write) and no MCP servers; agent_mcp true
	// leaves the MCP servers on. Both cut the context every agent starts with.
	AgentTools []string `json:"agent_tools"`
	AgentMCP   bool     `json:"agent_mcp"`

	Env map[string]string `json:"env"` // set for every check, the gate and every swairm run job (e.g. GOFLAGS); checks get no other options

	BriefCommon string `json:"brief_common"` // shown on every builder's card
	Know        string `json:"know_cmd"`     // how builders find things in this repository (shown on the card)

	// Areas group tickets by where their code lives: {"ui": ["web/ui/**"], "backend": ["server/**"]}. A ticket whose
	// scope touches an area's globs shows that area on the board and matches ticket list --label.
	Areas map[string][]string `json:"areas"`
}

// MachineConfig is <machine home>/config.json: what every repository on the machine shares.
type MachineConfig struct {
	HeavySlots int `json:"heavy_slots"` // heavy jobs on the machine at once (default 3)
	BoardPort  int `json:"board_port"`  // the board's port (default 8770)
	// BoardName is the berth name of the board: nil is the default, "" or "off" registers nothing.
	BoardName *string `json:"board_name"`
	// MachineName is what other machines call this one (peer.go); "" is the host's name.
	MachineName string `json:"machine_name"`
	// Remote Control (rcstate.go): on or off (nil is the default, rcDefault; rcChosen tells the two apart), minutes
	// before the owner is told of what waits for them (default 2, -1 never), and whether a Mac on mains power is
	// kept awake meanwhile (nil is the default, true).
	RC      *bool `json:"rc"`
	RCAfter int   `json:"rc_after"`
	RCAwake *bool `json:"rc_awake"`
}

// RerunRule says how to find a repository's failed tests in the gate log and how to run them again.
type RerunRule struct {
	Match string `json:"match"` // regular expression with one group: each log line it matches is one failed test, the group's text
	Run   string `json:"run"`   // command with {tests}, replaced by the quoted failed tests
	plain bool   // the old form, a plain command string: has no match
}

// UnmarshalJSON reads a rule; an old plain string is kept as a rule without a match (ignored, status says so).
func (r *RerunRule) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*r = RerunRule{Run: s, plain: true}
		return nil
	}
	type plainRule RerunRule
	var p plainRule
	if err := json.Unmarshal(b, &p); err != nil {
		*r = RerunRule{}
		return nil
	}
	*r = RerunRule(p)
	return nil
}

// pattern is the rule's compiled match, or nil when it cannot be used (no match, bad expression, no group, no {tests}).
func (r RerunRule) pattern() *regexp.Regexp {
	if r.Match == "" || !strings.Contains(r.Run, "{tests}") {
		return nil
	}
	re, err := regexp.Compile(r.Match)
	if err != nil || re.NumSubexp() < 1 {
		return nil
	}
	return re
}

// mergeStrategies: how a ticket lands (merge_strategy); squash is the default.
var mergeStrategies = []string{"squash", "rebase", "merge"}

const (
	defaultGateAt    = "03:00"
	defaultGateLoad  = 50
	defaultGateEvery = 5
	defaultRCAfter   = 2
)

func loadConfig(main string) Config {
	var c Config
	if b, err := os.ReadFile(filepath.Join(main, "swairm.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if !slices.Contains(gateModes, c.GateMode) {
		c.GateMode = gateModes[0]
	}
	if !slices.Contains(mergeStrategies, c.MergeStrategy) {
		c.MergeStrategy = mergeStrategies[0]
	}
	if _, err := time.Parse("15:04", c.GateAt); err != nil {
		c.GateAt = defaultGateAt
	}
	if c.HeavyChecks == nil {
		c.HeavyChecks = defaultHeavyChecks
	}
	if c.NotifyTags == nil {
		c.NotifyTags = defaultNotifyTags()
	}
	c.NotifyTags = expandNotifyTags(c.NotifyTags)
	c.Stuck.defaults()
	if c.Agent == "" {
		c.Agent = os.Getenv("SWAIRM_AGENT_CMD")
	}
	if c.Agent == "" {
		c.Agent = "claude"
	}
	if len(c.AgentTools) == 0 {
		c.AgentTools = []string{"Bash", "Read", "Edit", "Write"}
	}
	for _, f := range []struct {
		v   *int
		def int
	}{{&c.GateLoad, defaultGateLoad}, {&c.GateEvery, defaultGateEvery},
		{&c.StaleMinutes, 20}, {&c.DirLockAt, dirLockAt}, {&c.Lanes, 3}, {&c.SpreadMin, 5}, {&c.MaxContext, 150000}, {&c.MaxTries, 4}, {&c.HandoverGrowth, 4},
		{&c.PauseMinutes, 5}, {&c.ReviewEvery, 15}, {&c.ReviewBatch, 10}, {&c.TokenWarn, 1_500_000},
		{&c.ConductorAway, int(conductorAway / time.Minute)}} {
		if *f.v <= 0 {
			*f.v = f.def
		}
	}
	if c.StopContext <= c.MaxContext {
		c.StopContext = c.MaxContext * 14 / 10
	}
	if c.StopBlocks == 0 {
		c.StopBlocks = maxStopBlocks
	}
	if c.HurryAfter == 0 {
		c.HurryAfter = defaultHurryAfter
	}
	if c.Answerers == 0 {
		c.Answerers = 3 // -1: none
	}
	if c.Base == "" {
		for _, b := range []string{"main", "master"} {
			if rev(main, "refs/heads/"+b) != "" {
				c.Base = b
				break
			}
		}
		if c.Base == "" {
			c.Base = mustGit(main, "symbolic-ref", "--short", "HEAD")
		}
	}
	return c
}

// freshConfig reads swairm.json again when it has changed since it was read: the daemon keeps a repository open
// for days, and a setting changed with swairm config takes effect at its next pass.
func (r *Repo) freshConfig() {
	var mod time.Time
	if st, err := os.Stat(filepath.Join(r.Main, "swairm.json")); err == nil {
		mod = st.ModTime()
	}
	if !r.cfgRead || !mod.Equal(r.cfgMod) {
		r.Cfg, r.cfgMod, r.cfgRead = loadConfig(r.Main), mod, true
	}
}

func machineConfigFile() string { return filepath.Join(machineHome(), "config.json") }

// machineConfig is read on every use: it is small, and a change applies at once in every process.
func machineConfig() MachineConfig {
	var m MachineConfig
	_ = readJSON(machineConfigFile(), &m)
	if m.HeavySlots <= 0 {
		m.HeavySlots = heavySlots
	}
	if m.BoardPort <= 0 || m.BoardPort > 65535 {
		m.BoardPort = 8770
	}
	if m.RC == nil {
		on := rcDefault()
		m.RC = &on
	}
	if m.RCAfter == 0 {
		m.RCAfter = defaultRCAfter
	}
	if m.RCAwake == nil {
		awake := true
		m.RCAwake = &awake
	}
	return m
}

// heavyMarker is swairm's own marker: a check written as `swairm run --heavy -- <cmd>` always waits for a heavy slot,
// whatever heavy_checks says. defaultHeavyChecks is what a repository gets when its swairm.json has no heavy_checks.
const heavyMarker = "--heavy"

var defaultHeavyChecks = []string{heavyMarker}

// checksHeavy reports whether a ticket's checks need a heavy slot: some check command contains the heavy marker, or
// one of the repository's heavy_checks words and none of its light_checks words. swairm names no build tool or test
// runner of its own.
func checksHeavy(cfg Config, checks Checks) bool {
	for _, c := range checks {
		if strings.Contains(c.Run, heavyMarker) {
			return true
		}
		if lightWord(cfg, c.Run) != "" {
			continue
		}
		for _, w := range cfg.HeavyChecks {
			if w != "" && strings.Contains(c.Run, w) {
				return true
			}
		}
	}
	return false
}

// lightWord is the first of the repository's light_checks words in a command, "" when it has none (decision 0071).
// A light word beats heavy_checks and heavy_alone words: a command that only lists a heavy suite's tests names the
// suite too, and its ticket's checks waited hours for a heavy slot. The --heavy marker beats a light word.
func lightWord(cfg Config, cmd string) string {
	for _, w := range cfg.LightChecks {
		if w != "" && strings.Contains(cmd, w) {
			return w
		}
	}
	return ""
}

// aloneWord is the first of the repository's heavy_alone words in a command, "" when it has none or has a
// light_checks word.
func aloneWord(cfg Config, cmd string) string {
	if lightWord(cfg, cmd) != "" {
		return ""
	}
	for _, w := range cfg.HeavyAlone {
		if w != "" && strings.Contains(cmd, w) {
			return w
		}
	}
	return ""
}

// checksAlone is the first heavy_alone word in a ticket's checks: they run as one job.
func checksAlone(cfg Config, checks Checks) string {
	for _, c := range checks {
		if w := aloneWord(cfg, c.Run); w != "" {
			return w
		}
	}
	return ""
}

// A setting: its key, its type, and whether it lives in the machine's file instead of the repository's.
type setting struct {
	key     string
	typ     reflect.Type
	machine bool
}

// settings lists every key in configHelp's order.
func settings() []setting {
	byKey := map[string]setting{}
	for _, s := range []struct {
		t       reflect.Type
		machine bool
	}{{reflect.TypeOf(Config{}), false}, {reflect.TypeOf(MachineConfig{}), true}} {
		for i := 0; i < s.t.NumField(); i++ {
			if k := jsonKey(s.t.Field(i)); k != "" {
				byKey[k] = setting{k, s.t.Field(i).Type, s.machine}
			}
		}
	}
	var out []setting
	for _, l := range strings.Split(configHelp, "\n") {
		if f := strings.Fields(l); len(f) > 0 && !strings.HasPrefix(l, " ") {
			if s, ok := byKey[f[0]]; ok {
				out = append(out, s)
				delete(byKey, f[0])
			}
		}
	}
	return out
}

func jsonKey(f reflect.StructField) string {
	k, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if k == "-" || !f.IsExported() {
		return ""
	}
	return k
}

const configUse = `config [key...] | config key=value... (key= puts back the default; a part: stuck.job=45, env.GOFLAGS=-mod=mod)`

// cmdConfig shows the settings in effect, or changes some. r is nil outside a repository: only machine settings then.
func cmdConfig(e *Env, r *Repo, args []string) int {
	var sets, gets []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return e.usage(configUse)
		}
		if strings.Contains(a, "=") {
			sets = append(sets, a)
		} else {
			gets = append(gets, a)
		}
	}
	if len(sets) > 0 && len(gets) > 0 {
		return e.usage(configUse)
	}
	if len(sets) > 0 {
		return setConfig(e, r, sets)
	}
	return showConfig(e, r, gets)
}

func repoConfigFile(r *Repo) string { return filepath.Join(r.Main, "swairm.json") }

// rawConfig is a settings file as written: keys swairm does not know are kept when it is rewritten.
func rawConfig(path string) (map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %v", path, err)
	}
	return m, nil
}

func showConfig(e *Env, r *Repo, gets []string) int {
	all := settings()
	known := map[string]setting{}
	for _, s := range all {
		known[s.key] = s
	}
	for _, k := range gets {
		if s, ok := known[k]; !ok {
			e.say("UNKNOWN setting %q: swairm config lists them, swairm help config explains them", k)
			return 2
		} else if r == nil && !s.machine {
			return e.fail(fmt.Errorf("%s is a repository setting: run swairm config in the repository", k))
		}
	}
	mraw, err := rawConfig(machineConfigFile())
	if err != nil {
		e.say("BROKEN %v: machine settings show their defaults", err)
		mraw = map[string]json.RawMessage{}
	}
	eff := effective(machineConfig())
	rraw := map[string]json.RawMessage{}
	if r != nil {
		if rraw, err = rawConfig(repoConfigFile(r)); err != nil {
			e.say("BROKEN %v: every setting shows its default", err)
			rraw = map[string]json.RawMessage{}
		}
		for k, v := range effective(r.Cfg) {
			eff[k] = v
		}
		if r.Cfg.Conduct == nil {
			eff["conduct"] = json.RawMessage("true")
		}
	}
	if len(gets) == 0 {
		where := "~/.swarm/config.json (machine)"
		if r != nil {
			where = "swairm.json and " + where
		}
		e.say("CONFIG %s; change one: swairm config key=value, key= for the default; swairm help config explains each", where)
		var odd []string
		for k := range rraw {
			if s, ok := known[k]; !ok {
				odd = append(odd, fmt.Sprintf("UNKNOWN %s in swairm.json: ignored", k))
			} else if s.machine {
				odd = append(odd, fmt.Sprintf("IGNORED %s in swairm.json: a machine setting, swairm config %s=<value>", k, k))
			}
		}
		sort.Strings(odd)
		for _, l := range odd {
			e.say("%s", l)
		}
	}
	for _, s := range all {
		if (len(gets) > 0 && !contains(gets, s.key)) || (r == nil && !s.machine) {
			continue
		}
		src, set := "default", false
		if s.machine {
			_, set = mraw[s.key]
			src = "machine default"
			if set {
				src = "machine"
			}
		} else if _, set = rraw[s.key]; set {
			src = "swairm.json"
		}
		v := shownValue(eff[s.key])
		if len(gets) == 0 && len([]rune(v)) > 40 { // swairm config <key> shows it whole
			v = string([]rune(v)[:39]) + "…"
		}
		e.say("%-15s %-40s %s", s.key, v, src)
	}
	if r != nil && (len(gets) == 0 || slices.ContainsFunc(gets, isGateModeSet)) {
		if g := r.gateState(); g.Picked != nil && g.Picked.Was == r.cfgGateMode() {
			e.say("NOTE the gate runs %s: picked on the board, in force until a gate_ setting is set here", g.Picked.Mode)
		}
	}
	return 0
}

// isGateModeSet: a `key` or `key=value` argument for one of the settings that say when the gate runs.
func isGateModeSet(arg string) bool {
	k, _, _ := strings.Cut(arg, "=")
	return slices.Contains([]string{"gate_mode", "gate_at", "gate_load", "gate_every"}, k)
}

// effective is a settings struct as key -> JSON value.
func effective(v any) map[string]json.RawMessage {
	b, _ := json.Marshal(v)
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(b, &m)
	return m
}

func shownValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return "-"
		}
		return s
	}
	if len(raw) == 0 || string(raw) == "null" {
		return "-"
	}
	return string(raw)
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// setConfig writes key=value pairs: each to its own file (swairm.json or the machine's), each file once, and only
// when every pair is good. A value is JSON, or else text (a list: words separated by commas).
func setConfig(e *Env, r *Repo, sets []string) int {
	// Remote Control opens this machine to claude.ai: an agent the daemon started may not change how.
	// Each machine's is its own: a command that came from another one (serveRun) may not either.
	if slices.ContainsFunc(sets, func(a string) bool { return strings.HasPrefix(a, "rc") }) {
		if os.Getenv("SWAIRM_AGENT") != "" {
			e.say("REFUSED rc settings are the owner's")
			return 2
		}
		if os.Getenv("SWAIRM_FORWARDED") != "" {
			e.say("REFUSED this folder's project is built on %s, whose rc settings are set there. For your own machine's: swairm config outside this folder", machineName())
			return 2
		}
	}
	known := map[string]setting{}
	for _, s := range settings() {
		known[s.key] = s
	}
	files := map[string]map[string]json.RawMessage{}
	var order []string
	var said []string
	var scalars []string
	for _, a := range sets {
		k, v, _ := strings.Cut(a, "=")
		top, part, hasPart := strings.Cut(k, ".")
		s, ok := known[top]
		if !ok {
			e.say("UNKNOWN setting %q: swairm config lists them, swairm help config explains them", top)
			return 2
		}
		path := machineConfigFile()
		if !s.machine {
			if r == nil {
				return e.fail(fmt.Errorf("%s is a repository setting: run swairm config in the repository", top))
			}
			path = repoConfigFile(r)
		}
		m, ok := files[path]
		if !ok {
			var err error
			if m, err = rawConfig(path); err != nil {
				return e.fail(fmt.Errorf("%v: fix it by hand first", err))
			}
			files[path] = m
			order = append(order, path)
		}
		t := s.typ
		if hasPart {
			var err error
			if t, err = partType(t, top, part); err != nil {
				return e.fail(err)
			}
		}
		var raw json.RawMessage
		if v != "" {
			raw = valueFor(t, v)
		}
		if checks, ok := settingChecks[top]; ok && raw != nil && !hasPart {
			var got []string
			json.Unmarshal(raw, &got)
			for _, g := range got {
				if !slices.ContainsFunc(checks, func(c notifyTag) bool { return c.Tag == g }) &&
					!slices.ContainsFunc(settingProfiles[top], func(p notifyProfile) bool { return p.Name == g }) {
					return e.fail(fmt.Errorf("%s has no %q: swairm help config, or the board's Settings, list them", top, g))
				}
			}
		}
		if !hasPart {
			if raw == nil {
				delete(m, top)
			} else {
				m[top] = raw
				scalars = append(scalars, top)
			}
		} else {
			obj := map[string]json.RawMessage{}
			_ = json.Unmarshal(m[top], &obj)
			if obj == nil {
				obj = map[string]json.RawMessage{}
			}
			if raw == nil {
				delete(obj, part)
			} else {
				obj[part] = raw
			}
			if len(obj) == 0 {
				delete(m, top)
			} else {
				m[top], _ = json.Marshal(obj)
			}
		}
		where := "swairm.json"
		if s.machine {
			where = "machine"
		}
		if raw == nil {
			said = append(said, fmt.Sprintf("UNSET %s (%s): back to its default", k, where))
		} else {
			said = append(said, fmt.Sprintf("SET %s=%s (%s)", k, raw, where))
		}
	}
	for _, path := range order {
		b, _ := json.Marshal(files[path])
		var probe any = &Config{}
		if path == machineConfigFile() {
			probe = &MachineConfig{}
		}
		if err := json.Unmarshal(b, probe); err != nil {
			var te *json.UnmarshalTypeError
			if errors.As(err, &te) {
				e.say("BAD %s: wants %s, not %s; nothing was changed", te.Field, kindWord(te.Type), te.Value)
				return 2
			}
			return e.fail(err)
		}
	}
	for _, path := range order {
		if len(files[path]) == 0 && path == machineConfigFile() {
			os.Remove(path)
			continue
		}
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := writeJSON(path, files[path]); err != nil {
			return e.fail(err)
		}
	}
	// A gate setting written here is the last word on when the gate runs: a mode picked on the board is dropped.
	if r != nil && slices.ContainsFunc(sets, isGateModeSet) {
		r.gateUpdate(func(g *GateState) { g.Picked = nil })
	}
	for _, l := range said {
		e.say("%s", l)
	}
	// A value the settings cannot use is replaced by the default: say so rather than leave it looking set.
	eff := effective(machineConfig())
	if r != nil {
		for k, v := range effective(loadConfig(r.Main)) {
			eff[k] = v
		}
	}
	for _, k := range scalars {
		path := machineConfigFile()
		if !known[k].machine {
			path = repoConfigFile(r)
		}
		if _, ok := files[path][k]; !ok { // set, then put back by a later key= in the same call
			continue
		}
		got, want, use := compactJSON(eff[k]), compactJSON(files[path][k]), files[path][k]
		var names []string
		if settingProfiles[k] != nil && json.Unmarshal(use, &names) == nil { // a profile's name is in effect as its boxes
			use, _ = json.Marshal(expandNotifyTags(names))
		}
		if got != compactJSON(use) && !strings.HasPrefix(want, "{") {
			e.say("NOTE %s=%s cannot be used: in effect %s", k, want, shownValue(eff[k]))
		}
	}
	if r != nil && len(files[repoConfigFile(r)]) > 0 {
		e.say("NEXT commit swairm.json to keep it; the daemon reads it at its next pass")
	}
	return 0
}

// partType is the type of one part of an object setting: a key of a map, or a field of a struct.
func partType(t reflect.Type, top, part string) (reflect.Type, error) {
	switch {
	case part == "":
	case t.Kind() == reflect.Map:
		return t.Elem(), nil
	case t.Kind() == reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if jsonKey(t.Field(i)) == part {
				return t.Field(i).Type, nil
			}
		}
		var parts []string
		for i := 0; i < t.NumField(); i++ {
			if k := jsonKey(t.Field(i)); k != "" {
				parts = append(parts, k)
			}
		}
		return nil, fmt.Errorf("%s has no part %q: it has %s", top, part, strings.Join(parts, ", "))
	}
	return nil, fmt.Errorf("%s has no parts: swairm config %s=<value>", top, top)
}

// valueFor turns what was typed into the JSON the setting's type takes: text for a text setting, a comma list for
// a list of text, JSON for the rest (and text when it is not JSON, which the type check then refuses).
func valueFor(t reflect.Type, v string) json.RawMessage {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t.Kind() == reflect.String:
		b, _ := json.Marshal(v)
		return b
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.String && !strings.HasPrefix(strings.TrimSpace(v), "["):
		var xs []string
		for _, x := range strings.Split(v, ",") {
			if x = strings.TrimSpace(x); x != "" {
				xs = append(xs, x)
			}
		}
		b, _ := json.Marshal(xs)
		return b
	case json.Valid([]byte(v)):
		return compactRaw(v)
	}
	b, _ := json.Marshal(v)
	return b
}

func compactRaw(v string) json.RawMessage {
	return json.RawMessage(compactJSON(json.RawMessage(v)))
}

func compactJSON(raw json.RawMessage) string {
	var x any
	if json.Unmarshal(raw, &x) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(x)
	return string(b)
}

func kindWord(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Int, reflect.Int64, reflect.Float64:
		return "a whole number"
	case reflect.Bool:
		return "true or false"
	case reflect.String:
		return "text"
	case reflect.Slice:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "an object"
	}
	return t.String()
}
