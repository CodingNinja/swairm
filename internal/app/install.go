package app

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

//go:embed skill.md
var skillMD []byte

func defaultSkillDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude", "skills", "swairm")
}

// cmdInstall is what the .pkg runs for the logged-in user: the Claude Code skill and the machine daemon.
func cmdInstall(e *Env, args []string) int {
	dir, force := defaultSkillDir(), false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--skill-dir":
			if i+1 < len(args) {
				dir = args[i+1]
				i++
			}
		case "--force":
			force = true
		default:
			return e.usage("install [--skill-dir DIR] [--force]")
		}
	}
	// The old bash kit lives in the same place; never overwrite it by accident.
	if _, err := os.Stat(filepath.Join(dir, "kit")); err == nil && !force {
		e.say("REFUSED %s holds the old swairm kit. Move it away first, or install --force to replace its SKILL.md.", dir)
		return 1
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return e.fail(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), skillMD, 0o644); err != nil {
		return e.fail(err)
	}
	e.say("SKILL %s", filepath.Join(dir, "SKILL.md"))
	startDaemon(true)
	e.say("DAEMON started (%s); board http://127.0.0.1:%d/", launchLabel(), boardPort())
	return 0
}

func cmdUninstall(e *Env, args []string) int {
	cmdDaemon(e, []string{"--stop"})
	if runtime.GOOS == "darwin" {
		os.Remove(filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", launchLabel()+".plist"))
	}
	dir := defaultSkillDir()
	if _, err := os.Stat(filepath.Join(dir, "kit")); err != nil {
		os.Remove(filepath.Join(dir, "SKILL.md"))
		os.Remove(dir)
	}
	e.say("UNINSTALLED the daemon and the skill. Repositories keep their state in .git/swarm; the binary: %s", selfPath())
	if runtime.GOOS == "darwin" {
		e.say("to remove the binary: sudo rm %s && sudo pkgutil --forget com.swairm.pkg", selfPath())
	}
	_ = exec.Command
	_ = fmt.Sprint
	return 0
}
