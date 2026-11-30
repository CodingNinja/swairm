package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Claude Code stops a Bash call after BASH_DEFAULT_TIMEOUT_MS (2 min) unless the call asks for more, and never
// allows more than BASH_MAX_TIMEOUT_MS (10 min). swairm wait and run block for minutes, so both are raised.
var bashTimeouts = map[string]int{"BASH_DEFAULT_TIMEOUT_MS": 600000, "BASH_MAX_TIMEOUT_MS": 3600000}

func agentTimeoutEnv() []string {
	var out []string
	for k, v := range bashTimeouts {
		out = append(out, fmt.Sprintf("%s=%d", k, v))
	}
	return out
}

// waitMin is how long wait, run and done block by default. Every return is a turn that re-reads the agent's whole
// context, so fewer and longer is cheaper: 9 minutes fits Claude Code's usual 10-minute command limit, and the
// daemon starts its own agents with a 60-minute limit, so theirs block 55. Builders once woke every
// 9 minutes for 2.6 hours behind one check.
func waitMin() float64 {
	if n, _ := strconv.Atoi(os.Getenv("BASH_DEFAULT_TIMEOUT_MS")); n >= 3600000 && os.Getenv("SWAIRM_AGENT") != "" {
		return 55
	}
	return 9
}

func claudeSettings() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude", "settings.json")
}

// machineChecks reports (and with fix, repairs) what makes swairm work on this machine.
func machineChecks(e *Env, fix bool, report func(string, ...any)) {
	// Claude Code's Bash timeouts.
	var settings map[string]any
	b, err := os.ReadFile(claudeSettings())
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		dec.Decode(&settings)
	}
	if settings == nil {
		settings = map[string]any{}
	}
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	var low []string
	for k, want := range bashTimeouts {
		have, _ := strconv.Atoi(fmt.Sprint(env[k]))
		if have < want {
			low = append(low, k)
			env[k] = strconv.Itoa(want)
		}
	}
	if len(low) > 0 {
		report("Claude Code stops long Bash calls (swairm wait, run, done): %s raised in %s (takes effect in new sessions)", strings.Join(low, ", "), claudeSettings())
		if fix {
			if len(b) > 0 {
				os.WriteFile(claudeSettings()+".swairm-backup", b, 0o600)
			}
			settings["env"] = env
			out, _ := json.MarshalIndent(settings, "", "  ")
			os.WriteFile(claudeSettings(), append(out, '\n'), 0o600)
		}
	}
	// The daemon, at this version.
	var d daemonInfo
	readJSON(daemonFile(), &d)
	if os.Getenv("SWAIRM_NO_DAEMON") == "" {
		switch {
		case !alive(d.Pid):
			report("the swairm daemon is not running: started")
			if fix {
				startDaemon(false)
			}
		case d.Exe == selfPath() && d.Version != Version:
			report("the daemon runs version %s, this is %s: restarted", d.Version, Version)
			if fix {
				startDaemon(true)
			}
		}
	}
	// The skill Claude Code loads.
	skill := filepath.Join(defaultSkillDir(), "SKILL.md")
	if cur, _ := os.ReadFile(skill); !bytes.Equal(cur, skillMD) && !fileExists(filepath.Join(defaultSkillDir(), "kit")) {
		report("the swairm skill is missing or out of date: %s rewritten", skill)
		if fix {
			os.MkdirAll(defaultSkillDir(), 0o755)
			os.WriteFile(skill, skillMD, 0o644)
		}
	}
	// What "swairm" means on the PATH.
	if p, err := exec.LookPath("swairm"); err != nil {
		e.say("WARN swairm is not on the PATH; agents call it by name")
	} else if clean(p) != clean(selfPath()) {
		e.say("WARN swairm on the PATH is %s, not this binary (%s)", clean(p), clean(selfPath()))
	}
	if _, err := exec.LookPath("claude"); err != nil {
		e.say("WARN the claude command is not on the PATH: the daemon cannot start agents")
	}
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("terminal-notifier"); err != nil {
			e.say("WARN terminal-notifier is missing, so questions for you do not notify (brew install terminal-notifier)")
		}
	}
	// Leftovers of the old kit.
	for dir := range registeredRepos() {
		common := filepath.Join(dir, ".git")
		if fileExists(filepath.Join(common, "swairm", "state")) && !fileExists(filepath.Join(common, "swarm", "migrated")) {
			e.say("TODO %s still runs on the old kit: follow %s", dir, filepath.Join(defaultSkillDir(), "MIGRATING.md"))
		}
		if strings.Contains(mustGit(dir, "config", "core.hooksPath"), "swairm/kit") {
			e.say("TODO %s still uses the old kit's commit hook (swairm migrate removes it)", dir)
		}
	}
	h, _ := os.UserHomeDir()
	if b, err := os.ReadFile(filepath.Join(h, ".claude", "CLAUDE.md")); err == nil && strings.Contains(string(b), "skills/swairm/kit") {
		e.say("WARN ~/.claude/CLAUDE.md still names the old kit (skills/swairm/kit)")
	}
}
