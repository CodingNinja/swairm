package app

// Remote Control: the files its sessions load. The folder they work in holds swairm's MCP server and what they are
// told (rc.md); the settings, which hold what they may do, are kept where a session cannot write (rcPrivate).

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed rc.md
var rcMD []byte

// rcToolsAllow, rcToolsAsk, rcToolsDeny: the tools a session uses without asking, with the owner's tap, and never. A tool in none
// of them asks first. The connector server in rcToolsDeny is named because allowedMcpServers does not stop it.
var (
	rcToolsAllow = []string{"mcp__swairm__projects", "mcp__swairm__swairm", "mcp__swairm__image", "PushNotification"}
	rcToolsAsk   = []string{"mcp__swairm__swairm_confirm"}
	rcToolsDeny  = []string{"Bash", "PowerShell", "Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch", "Agent", "Workflow",
		"Monitor", "Skill", "CronCreate", "CronDelete", "CronList", "EnterWorktree", "ExitWorktree", "RemoteTrigger",
		"ScheduleWakeup", "SendMessage", "ListAgents", "SavePlugin", "ReportFindings", "TaskStop", "McpTaskCheck",
		"Artifact", "ArtifactComments", "ArtifactData", "mcp__claude-artifacts"}
)

// rcWakeTimeout: how long a session's background wake hook may run, in seconds (20 days).
const rcWakeTimeout = 20 * 24 * 60 * 60

// rcMCP is .mcp.json: this swairm as the sessions' one MCP server. alwaysLoad: without it every session first spends
// a turn searching for the tools.
func rcMCP(self string) []byte {
	return rcJSON(map[string]any{"mcpServers": map[string]any{"swairm": map[string]any{
		"type": "stdio", "command": self, "args": []string{"mcp", "--stdio"}, "alwaysLoad": true}}})
}

// rcSettings is the server's --settings file, for sessions that may read the projects in dirs.
func rcSettings(self string, dirs []string) []byte {
	deny := append([]string{}, rcToolsDeny...)
	for _, d := range dirs {
		p := rcRulePath(d)
		deny = append(deny, "Read("+p+"/**/.env)", "Read("+p+"/**/.env.*)", "Read("+p+"/.git/**)")
	}
	hook := func(what string) map[string]any {
		return map[string]any{"type": "command", "command": self, "args": []string{"_rc", what}, "timeout": 10}
	}
	wake := hook("wake")
	wake["asyncRewake"], wake["timeout"] = true, rcWakeTimeout
	on := func(hooks ...any) []any { return []any{map[string]any{"hooks": hooks}} }
	return rcJSON(map[string]any{
		"enabledMcpjsonServers":     []string{"swairm"},
		"allowedMcpServers":         []any{map[string]string{"serverName": "swairm"}},
		"disableClaudeAiConnectors": true,
		"skillOverrides":            map[string]string{"swairm": "off"}, // the skill tells a session to use a shell
		"permissions": map[string]any{
			"allow": rcToolsAllow, "ask": rcToolsAsk, "deny": deny,
			"additionalDirectories":               append([]string{}, dirs...),
			"blockReadsOutsideWorkingDirectories": true,
			"disableBypassPermissionsMode":        "disable",
			"disableAutoMode":                     "disable",
		},
		// A session lives for days and is woken with its cache gone cold: each wake-up reads its whole context.
		"env": map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "100000", "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"},
		"hooks": map[string]any{
			"SessionStart":     on(hook("start"), wake),
			"UserPromptSubmit": on(hook("busy")),
			"Stop":             on(hook("idle"), wake),
			"SessionEnd":       on(hook("end")),
		},
	})
}

func rcJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", " ")
	return append(b, '\n')
}

// rcRulePath is a folder as a permission rule names it: an absolute path starts with two slashes, a drive is /c. A
// character that means something in a rule becomes ?, which matches any one: the rule still covers the folder.
func rcRulePath(dir string) string {
	p := filepath.ToSlash(dir)
	if v := filepath.VolumeName(dir); len(v) == 2 && v[1] == ':' {
		p = "/" + strings.ToLower(v[:1]) + p[2:]
	}
	return "/" + strings.Map(func(c rune) rune {
		if strings.ContainsRune(`*[]{}()!\`, c) {
			return '?'
		}
		return c
	}, p)
}

// rcDirs lists the main checkouts of the registered projects that exist, sorted.
func rcDirs() []string {
	var out []string
	for dir := range registeredRepos() {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// rcSettingsNow is the settings as they would be written now, and their file. Its name carries their hash: Claude
// Code starts no more sessions once the file a server was started with has changed.
func rcSettingsNow() (string, []byte) {
	b := rcSettings(selfPath(), rcDirs())
	return filepath.Join(rcPrivate(), fmt.Sprintf("settings-%x.json", sha256.Sum256(b))), b
}

// rcFilesStale says whether the settings would now differ from the file a server was started with.
func rcFilesStale(used string) bool {
	f, _ := rcSettingsNow()
	return filepath.Base(used) != filepath.Base(f)
}

// rcFiles writes what a session loads, only where it changed, and returns the settings file's path. Settings files
// no longer in use are removed.
func rcFiles() (string, error) {
	home, private := rcHome(), rcPrivate()
	var file string
	err := withLock(filepath.Join(private, "files.lock"), func() error {
		var settings []byte
		file, settings = rcSettingsNow()
		if _, err := os.Stat(file); err != nil {
			if err := rcWrite(file, settings); err != nil {
				return err
			}
		}
		if err := rcWrite(filepath.Join(home, ".mcp.json"), rcMCP(selfPath())); err != nil {
			return err
		}
		if err := rcWrite(filepath.Join(home, "CLAUDE.md"), rcMD); err != nil {
			return err
		}
		used := ""
		if st := readRC(); alive(st.Pid) {
			used = filepath.Base(st.Settings)
		}
		for _, f := range listJSON(private) {
			if n := filepath.Base(f); strings.HasPrefix(n, "settings-") && f != file && n != used {
				_ = os.Remove(f)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return file, nil
}

// rcWrite puts b in a file only the owner can read, whole or not at all; a file that holds it already is left.
func rcWrite(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
