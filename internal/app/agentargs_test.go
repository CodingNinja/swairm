package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// agentArgs launches one agent with a fake command of the given file name and returns the arguments it got. tk are
// more flags for its ticket's ticket new.
func agentArgs(t *testing.T, name, cfg string, tk ...string) []string {
	t.Helper()
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := filepath.Join(dir, name)
	write(t, fake, `#!/bin/bash
printf '%s\0' "$@" > `+argsFile+`
echo '{"type":"result","total_cost_usd":0,"result":"BLOCKED a1: test"}'
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1`+cfg+`}`)
	sw(t, d, "", append([]string{"ticket", "new", "--id", "a1", "--title", "args"}, tk...)...)
	sw(t, d, "conductor", "msg", "a1", "WRAP UP: test")
	sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "0.05")
	b, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("agent never started: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

func argAfter(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", true
		}
	}
	return "", false
}

func TestAgentArgs(t *testing.T) {
	// Default: four tools, no MCP servers, and the settings env keeps the shell timeouts.
	args := agentArgs(t, "claude", "")
	if v, ok := argAfter(args, "--tools"); !ok || v != "Bash,Read,Edit,Write" {
		t.Fatalf("--tools = %q, %v in %q", v, ok, args)
	}
	if _, ok := argAfter(args, "--strict-mcp-config"); !ok {
		t.Fatalf("no --strict-mcp-config in %q", args)
	}
	settings, _ := argAfter(args, "--settings")
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(settings), &s); err != nil {
		t.Fatalf("settings: %v\n%s", err, settings)
	}
	for _, k := range []string{"BASH_DEFAULT_TIMEOUT_MS", "BASH_MAX_TIMEOUT_MS",
		"CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS", "CLAUDE_CODE_DISABLE_AUTO_MEMORY"} {
		if s.Env[k] == "" {
			t.Fatalf("settings env lacks %s: %s", k, settings)
		}
	}

	// agent_mcp and agent_tools change the flags.
	args = agentArgs(t, "claude", `, "agent_mcp": true, "agent_tools": ["Bash","Read","Edit","Write","WebFetch"]`)
	if v, _ := argAfter(args, "--tools"); v != "Bash,Read,Edit,Write,WebFetch" {
		t.Fatalf("--tools = %q in %q", v, args)
	}
	if _, ok := argAfter(args, "--strict-mcp-config"); ok {
		t.Fatalf("--strict-mcp-config with agent_mcp true: %q", args)
	}

	// A ticket's effort level reaches Claude Code as --effort; none passes nothing.
	if _, ok := argAfter(args, "--effort"); ok {
		t.Fatalf("--effort with no effort_level: %q", args)
	}
	args = agentArgs(t, "claude", "", "--effort-level", "High")
	if v, _ := argAfter(args, "--effort"); v != "high" {
		t.Fatalf("--effort = %q in %q", v, args)
	}

	// Another agent command gets none of these flags.
	args = agentArgs(t, "other-agent", "", "--effort-level", "high")
	for _, f := range []string{"--tools", "--strict-mcp-config", "--effort"} {
		if _, ok := argAfter(args, f); ok {
			t.Fatalf("%s given to a command not named claude: %q", f, args)
		}
	}
}
