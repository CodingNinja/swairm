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
// portHolder names the process listening on port, as " (held by pid N: command)", or "" when lsof cannot tell.
func portHolder(port int) string {
	out, err := exec.Command("lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-t").Output()
	pid, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if err != nil || pid == "" {
		return ""
	}
	cmd, _ := exec.Command("ps", "-o", "command=", "-p", pid).Output()
	return fmt.Sprintf(" (held by pid %s: %s)", pid, oneLine(strings.TrimSpace(string(cmd)), 160))
}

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
	// The board: a daemon whose port was taken serves none until the port is free.
	if alive(d.Pid) && d.Unserved != "" {
		e.say("WARN the daemon serves no board: %s%s. It tries again every %s: stop what holds port %d, or set board_port", d.Unserved, portHolder(d.Port), boardRetry, d.Port)
	}
	// The skill Claude Code loads, and the files beside it.
	for _, f := range skillFiles {
		p := filepath.Join(defaultSkillDir(), f.name)
		if cur, _ := os.ReadFile(p); !bytes.Equal(cur, f.body) {
			report("the swairm skill is missing or out of date: %s rewritten", p)
			if fix {
				os.MkdirAll(defaultSkillDir(), 0o755)
				os.WriteFile(p, f.body, 0o644)
			}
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
	if runtime.GOOS == "darwin" && heraldPath() == "" {
		e.say("WARN herald is missing, so nothing notifies you and questions cannot be answered from a notification (brew install mdsakalu/tap/herald)")
	}
	rcChecks(e, fix, report)
}
