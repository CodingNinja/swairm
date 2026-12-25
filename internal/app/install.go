package app

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

//go:embed skill.md
var skillMD []byte

//go:embed tickets.schema.json
var ticketsSchema []byte

// skillFiles are what the skill folder holds: the skill and the JSON schema of a ticket import file, which the
// skill names by its place beside it.
var skillFiles = []struct {
	name string
	body []byte
}{{"SKILL.md", skillMD}, {"tickets.schema.json", ticketsSchema}}

func defaultSkillDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude", "skills", "swairm")
}

// cmdInstall is what the .pkg runs for the logged-in user: the Claude Code skill and the machine daemon.
func cmdInstall(e *Env, args []string) int {
	dir := defaultSkillDir()
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--skill-dir":
			if i+1 < len(args) {
				dir = args[i+1]
				i++
			}
		default:
			return e.usage("install [--skill-dir DIR]")
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return e.fail(err)
	}
	for _, f := range skillFiles {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.body, 0o644); err != nil {
			return e.fail(err)
		}
	}
	e.say("SKILL %s", filepath.Join(dir, "SKILL.md"))
	startDaemon(true)
	e.say("DAEMON started (%s); board http://127.0.0.1:%d/", launchLabel(), boardPort())
	return 0
}

func cmdUninstall(e *Env, args []string) int {
	cmdDaemon(e, []string{"--stop"})
	var d daemonInfo
	_ = readJSON(daemonFile(), &d)
	for end := time.Now().Add(10 * time.Second); alive(d.Pid) && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
	}
	if err := rcUninstall(); err != nil {
		e.say("WARN Remote Control: %v", err)
	}
	if runtime.GOOS == "darwin" {
		os.Remove(filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", launchLabel()+".plist"))
	}
	dir := defaultSkillDir()
	for _, f := range skillFiles {
		os.Remove(filepath.Join(dir, f.name))
	}
	os.Remove(dir)
	e.say("UNINSTALLED the daemon and the skill. Repositories keep their state in .git/swarm; the binary: %s", selfPath())
	if runtime.GOOS == "darwin" {
		e.say("to remove the binary: sudo rm %s && sudo pkgutil --forget com.swairm.pkg", selfPath())
	}
	_ = exec.Command
	_ = fmt.Sprint
	return 0
}
