package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// berth gives a local port a named HTTPS address (https://<name>.<the machine's domain>). When the daemon has bound
// the board it registers the board there, if the machine has berth and the board_name setting is not off. It never
// delays the board: it runs on its own goroutine, with a timeout, and every failure is one log line.

const (
	defaultBoardName    = "swairm"
	defaultDevBoardName = "swairm-dev" // the development binary's own, so the two daemons never fight over one name
	berthTimeout        = 10 * time.Second
	// What berth shows beside the name, on its home page and in its menu.
	boardDescription = "swairm board: the tickets, agents and jobs of every repository on this machine"
	boardIcon        = "🐝"
)

// boardName is the name the daemon registers the board under, "" for none. setting is board_name as read: nil when
// unset (the default: swairm, or swairm-dev for the development binary), "" or "off" when registration is off. A
// name set for the machine is shared by both daemons, so the development binary adds "-dev" to it.
func boardName(setting *string, dev bool) string {
	if setting == nil {
		if dev {
			return defaultDevBoardName
		}
		return defaultBoardName
	}
	n := strings.TrimSpace(*setting)
	if n == "" || strings.EqualFold(n, "off") {
		return ""
	}
	if dev {
		return n + "-dev"
	}
	return n
}

// berthArgs is what to run to register the board: nil when nothing should run (no name, no berth, no port).
func berthArgs(bin, name string, port int) []string {
	if bin == "" || name == "" || port <= 0 {
		return nil
	}
	return []string{bin, "proxy", name, strconv.Itoa(port), "--desc", boardDescription, "--icon", boardIcon}
}

// findBerth is the berth command on PATH or in the usual places (a LaunchAgent's PATH is short), "" when absent.
func findBerth() string {
	if p, err := exec.LookPath("berth"); err == nil {
		return p
	}
	for _, d := range []string{"/usr/local/bin", "/opt/homebrew/bin"} {
		p := filepath.Join(d, "berth")
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// registerBoard runs berth for the board on port and says the result; call it with go.
func registerBoard(e *Env, port int) {
	args := berthArgs(findBerth(), boardName(machineConfig().BoardName, filepath.Base(selfPath()) == "swairm-dev"), port)
	if args == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), berthTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		msg := "timed out"
		if ctx.Err() == nil {
			msg = err.Error()
			if ee, ok := err.(*exec.ExitError); ok && strings.TrimSpace(string(ee.Stderr)) != "" {
				msg = strings.TrimSpace(string(ee.Stderr))
			}
		}
		e.say("WARN berth did not register the board as %s: %s", args[2], berthLine(msg))
		return
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	e.say("BERTH board at %s", strings.TrimSpace(lines[len(lines)-1]))
}

func berthLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
