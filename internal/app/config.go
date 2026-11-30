package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// configHelp is `swairm help config`: every swairm.json key, one line each (a test keeps it complete).
const configHelp = `swairm.json, in the main checkout. Every key is optional.
base           branch tickets land on (default main, else master)
gate           the full test command, run on the base daily and on request
gate_at        local "HH:MM" of the daily gate (default 03:00)
gate_rerun     how a red gate's fix ticket reruns only the failed tests, one rule per test runner:
               "pytest": {"run": "pytest {tests}", "match": "^FAILED (\\S+?)(?: - |$)"}
               match: a pattern with one group, applied to each gate log line (colours stripped); run: {tests} is
               replaced by the quoted tests it found
heavy_checks   words that make a check heavy, so it waits for one of the machine's heavy slots
heavy_alone    words: jobs and checks whose command has the same one are heavy and run one at a time here (for a
               command that works on data outside its worktree, so two copies would share it); never a server
               (a job whose name stuck.servers matches)
stale_minutes  a builder not heard from this long can be taken over (default 20)
stuck          when the daemon takes a building ticket for stuck, in minutes (-1: never):
               {"job": 30, "save": 60, "wait": 30, "again": 120, "servers": "^(preview|dev-.*)$"}
               job: a job of its has run this long (servers: a pattern for job names meant to run for hours);
               save: nothing saved, with no job or wait running; wait: a wait, except for a landing or a job.
               A short investigator agent (agent_models.investigator) looks at each ticket, stops a wasted,
               duplicate or hung job or tells the builder; the owner is notified of what it cannot fix, and of a
               wait for an answer at once. again: the same thing is not looked at again this long
notify         command run for a question to the owner; $TITLE $MESSAGE $URL are set
shared         globs never locked (lockfiles, generated files)
board_port     the board's port (default 8770)
agent          the agent command (default claude)
lanes          builders at once (default 3)
max_context    an agent is told to wrap up at this context size (default 150000), stopped at 1.4x
token_warn     the board flags a ticket past this many tokens, red at twice (default 5000000)
agent_models   model per role: {"builder": "sonnet", "conductor": "...", "reviewer": "..."}; a ticket's model wins
conduct        false: creating tickets does not turn agents on
agent_tools    the tools a claude agent loads (default Bash, Read, Edit, Write)
agent_mcp      true: agents keep their MCP servers
env            variables set for every check, the gate and every swairm run job; checks get no others
brief_common   text shown on every builder's card
know_cmd       how builders find things in this repository, shown on the card
areas          {"ui": ["web/**"], ...}: tags tickets on the board by where their scope lies`

// Config is swairm.json in the main checkout. Every key is optional; unknown keys are ignored.
type Config struct {
	Base   string `json:"base"`    // base branch; default: main, else master, else the main checkout's branch
	Gate   string `json:"gate"`    // the full test command run on the base daily and on request
	GateAt string `json:"gate_at"` // local time "HH:MM" of the daily gate run (default 03:00)
	// GateRerun reruns only the tests a red gate failed: rules by a name the repository picks. A red base's fix
	// ticket checks with the rules' commands instead of the whole gate.
	GateRerun    map[string]RerunRule `json:"gate_rerun"`
	HeavyChecks  []string             `json:"heavy_checks"`  // words that make a ticket's check heavy (it waits for a heavy slot); the repo's own, none built in
	HeavyAlone   []string             `json:"heavy_alone"`   // words: jobs whose command has the same one are heavy and never run together in this repository
	StaleMinutes int                  `json:"stale_minutes"` // a builder not heard from for this long can be taken over (default 20)
	Stuck        StuckCfg             `json:"stuck"`         // the watcher's limits (see stuck.go)
	Notify       string               `json:"notify"`        // command run for a question to the human; $TITLE $MESSAGE $URL set
	Shared       []string             `json:"shared"`        // globs never locked (lockfiles, generated files)
	BoardPort    int                  `json:"board_port"`    // default 8770

	// swairm conduct: the zero-token supervisor that runs headless agents.
	Agent      string            `json:"agent"`        // the agent command (default "claude")
	Lanes      int               `json:"lanes"`        // builders at once (default 3)
	MaxContext int               `json:"max_context"`  // an agent is told to wrap up at this context size (default 150000)
	TokenWarn  int               `json:"token_warn"`   // the board flags a ticket past this many tokens, red at twice (default 5000000)
	Models     map[string]string `json:"agent_models"` // model per role: builder, conductor, reviewer (a ticket's model wins)
	Conduct    *bool             `json:"conduct"`      // false: creating tickets does not turn agents on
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

const defaultGateAt = "03:00"

func loadConfig(main string) Config {
	var c Config
	if b, err := os.ReadFile(filepath.Join(main, "swairm.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if _, err := time.Parse("15:04", c.GateAt); err != nil {
		c.GateAt = defaultGateAt
	}
	if c.HeavyChecks == nil {
		c.HeavyChecks = defaultHeavyChecks
	}
	if c.StaleMinutes <= 0 {
		c.StaleMinutes = 20
	}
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
	if c.Lanes <= 0 {
		c.Lanes = 3
	}
	if c.MaxContext <= 0 {
		c.MaxContext = 150000
	}
	if c.TokenWarn <= 0 {
		c.TokenWarn = 5_000_000
	}
	if c.BoardPort <= 0 {
		c.BoardPort = 8770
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

// heavyMarker is swairm's own marker: a check written as `swairm run --heavy -- <cmd>` always waits for a heavy slot,
// whatever heavy_checks says. defaultHeavyChecks is what a repository gets when its swairm.json has no heavy_checks.
const heavyMarker = "--heavy"

var defaultHeavyChecks = []string{heavyMarker}

// checksHeavy reports whether a ticket's checks need a heavy slot: some check command contains the heavy marker or
// one of the repository's heavy_checks words. swairm names no build tool or test runner of its own.
func checksHeavy(cfg Config, checks Checks) bool {
	for _, c := range checks {
		if strings.Contains(c.Run, heavyMarker) {
			return true
		}
		for _, w := range cfg.HeavyChecks {
			if w != "" && strings.Contains(c.Run, w) {
				return true
			}
		}
	}
	return false
}

// aloneWord is the first of the repository's heavy_alone words in a command, "" when it has none.
func aloneWord(cfg Config, cmd string) string {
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
