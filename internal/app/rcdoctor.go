package app

// Remote Control in swairm doctor: away from the machine the owner cannot repair it, so doctor says beforehand what
// will stop it. Only names are ever printed: no value of a variable or setting, and nothing of the account.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// A test replaces these.
var (
	rcDoctorLimit = 10 * time.Second
	rcDoctorLook  = exec.LookPath
	rcDoctorMac   = runtime.GOOS == "darwin"
	rcDoctorModes = runtime.GOOS != "windows" // whether a folder's mode says who can read it
	// rcDoctorRun runs one command as the server would be run, and returns what it printed even when it failed.
	rcDoctorRun = func(name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), rcDoctorLimit)
		defer cancel()
		c := exec.CommandContext(ctx, name, args...)
		c.Dir, c.Env, c.WaitDelay = rcHome(), rcEnv(daemonEnv()), time.Second
		b, err := c.Output()
		return string(b), err
	}
)

// rcRefused are the variables with which Claude Code refuses Remote Control.
var rcRefused = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CODE_DISABLE_FEATURE_FLAGS", "DISABLE_GROWTHBOOK",
}

// rcSignInSoon is how long before its end a sign-in is warned about.
const rcSignInSoon = 7 * 24 * time.Hour

// rcChecks warns of what will stop Remote Control; with fix it closes its private folder and asks for a retry. A
// command that fails is skipped: that is no problem of the owner's. Where it is on only by default and does not run,
// nothing is checked: the owner did not ask for it (rcTells).
func rcChecks(e *Env, fix bool, report func(string, ...any)) {
	m := machineConfig()
	if !*m.RC || !rcChosen() && !alive(readRC().Pid) {
		return
	}
	// First: whatever reads through rcPrivate closes the folder as it goes.
	private := filepath.Join(machineHome(), "rc-state")
	if info, err := os.Stat(private); rcDoctorModes && err == nil && info.Mode().Perm()&0o077 != 0 {
		if !fix {
			e.say("WARN %s is readable by others and holds the link to this machine: swairm doctor --fix closes it", private)
		} else if err := os.Chmod(private, fs.FileMode(0o700)); err != nil {
			e.say("WARN %s is readable by others and could not be closed: chmod 700 %s", private, shq(private))
		} else {
			report("%s was readable by others: made 0700", private)
		}
	}
	rcCheckClaude(e)
	rcCheckSettings(e)
	rcCheckServer(e, private, m.RCAfter, fix, report)
	if rcDoctorMac {
		why := ""
		if !*m.RCAwake {
			why = "rc_awake is off (swairm config rc_awake=true)"
		}
		if out, err := rcDoctorRun("pmset", "-g", "batt"); err == nil && strings.Contains(out, "'Battery Power'") {
			if why != "" {
				why += " and "
			}
			why += "this Mac runs on battery (plug it in)"
		}
		if why != "" {
			e.say("WARN %s: it sleeps on battery, and Remote Control stops while it sleeps", why)
		}
	}
}

// rcCheckClaude warns of a Claude Code that is missing, too old or not signed in as Remote Control needs.
func rcCheckClaude(e *Env) {
	exe, err := rcDoctorLook("claude")
	if err != nil {
		e.say("WARN Remote Control: %s: %s", rcNoClaude, rcNoClaudeFix)
		return
	}
	if out, err := rcDoctorRun(exe, "--version"); err == nil {
		if why := rcTooOld(versionRe.FindString(out)); why != "" {
			e.say("WARN Remote Control: %s: claude update", why)
		}
	}
	out, _ := rcDoctorRun(exe, "auth", "status") // exit 1 when signed out
	var auth struct {                            // the other fields are private
		LoggedIn *bool  `json:"loggedIn"`
		Method   string `json:"authMethod"`
		Ends     any    `json:"loginExpiresAt"`
	}
	if json.Unmarshal([]byte(out), &auth) != nil || auth.LoggedIn == nil && auth.Method == "" {
		return
	}
	if auth.LoggedIn != nil && !*auth.LoggedIn || auth.Method != "claude.ai" {
		e.say("WARN Claude Code is not signed in with a claude.ai account, which Remote Control needs (an API key or a long-lived token cannot be used): claude auth login")
		return
	}
	s, _ := auth.Ends.(string)
	if ends, err := time.Parse(time.RFC3339, s); err == nil && time.Until(ends) < rcSignInSoon {
		e.say("WARN your Claude sign-in ends on %s: claude auth login renews it before you go", ends.Local().Format("Mon 2 Jan 2006"))
	}
}

// rcCheckSettings warns of the variables and settings with which Claude Code refuses Remote Control.
func rcCheckSettings(e *Env) {
	var settings struct {
		Env     map[string]any `json:"env"`
		Helper  any            `json:"apiKeyHelper"`
		Disable any            `json:"disableRemoteControl"`
	}
	file := claudeSettings()
	_ = readJSON(file, &settings)
	refuses := func(name, value string) bool {
		if name != "ANTHROPIC_BASE_URL" || value == "" {
			return value != ""
		}
		u, err := url.Parse(value)
		return err != nil || u.Hostname() != "api.anthropic.com"
	}
	for _, name := range rcRefused {
		var in []string
		if v, ok := settings.Env[name]; ok && v != nil && refuses(name, fmt.Sprint(v)) {
			in = append(in, "env of "+file)
		}
		if refuses(name, os.Getenv(name)) {
			in = append(in, "your environment")
		}
		if len(in) > 0 {
			what := name + " is set"
			if name == "ANTHROPIC_BASE_URL" {
				what = name + " names another host than api.anthropic.com"
			}
			e.say("WARN %s in %s, and Claude Code then refuses Remote Control: take it out", what, strings.Join(in, " and in "))
		}
	}
	for _, k := range []struct {
		name  string
		value any
	}{{"apiKeyHelper", settings.Helper}, {"disableRemoteControl", settings.Disable}} {
		if k.value != nil && k.value != false && k.value != "" {
			e.say("WARN %s is set in %s, and Claude Code then refuses Remote Control: take it out", k.name, file)
		}
	}
}

// rcCheckServer warns of a server that is not on, or that nobody has opened. It reads the records itself: without
// fix, doctor leaves the folder as it is.
func rcCheckServer(e *Env, private string, after int, fix bool, report func(string, ...any)) {
	file := filepath.Join(private, "state.json")
	var st rcState
	if readJSON(file, &st) != nil {
		return
	}
	switch st.Phase {
	case rcNeedsYou:
		e.say("WARN Remote Control needs you: %s. Then: %s", st.Why, st.Fix)
	case rcWaiting:
		since := ""
		if info, err := os.Stat(file); err == nil { // nothing writes the record while it waits
			since = " since " + info.ModTime().Format("Mon 2 Jan 15:04")
		}
		e.say("WARN Remote Control is waiting%s: %s. It tries again by itself; swairm doctor --fix tries now", since, st.Why)
	case rcOn:
		if after < 0 || !alive(st.Pid) {
			return
		}
		for _, f := range listJSON(filepath.Join(private, "sessions")) {
			var s rcSession
			if readJSON(f, &s) == nil && s.Watching && !s.At.Before(st.Started) {
				return
			}
		}
		e.say("WARN Remote Control is on, but no session can tell your phone about questions: open %s once and say hello", cmp.Or(st.Link, "https://claude.ai/code"))
		return
	default:
		return
	}
	if fix && rcRetry() == nil {
		report("asked Remote Control to try again")
	}
}
