package app

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// rcRegister makes made-up projects under root and registers them, with one that is gone.
func rcRegister(t *testing.T, root string, names ...string) []string {
	t.Helper()
	repos := map[string]string{filepath.Join(root, "gone"): "gone"}
	var dirs []string
	for _, n := range names {
		d := filepath.Join(root, n)
		write(t, filepath.Join(d, ".env"), "SECRET=1\n")
		repos[d] = n
		dirs = append(dirs, d)
	}
	os.MkdirAll(machineHome(), 0o755)
	if err := writeJSON(filepath.Join(machineHome(), "repos.json"), repos); err != nil {
		t.Fatal(err)
	}
	return dirs
}

func TestRCSettingsFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SWAIRM_HOME", filepath.Join(root, "home"))
	dirs := rcRegister(t, root, "tide", "bakery (old)")
	f, err := rcFiles()
	if err != nil {
		t.Fatal(err)
	}
	self, _ := json.Marshal(selfPath())
	bakery, _ := json.Marshal(dirs[1])
	tide, _ := json.Marshal(dirs[0])
	rule := func(dir, rest string) string {
		b, _ := json.Marshal("Read(" + rcRulePath(dir) + rest + ")")
		return string(b)
	}
	want := `{
	"enabledMcpjsonServers": ["swairm"],
	"allowedMcpServers": [{"serverName": "swairm"}],
	"disableClaudeAiConnectors": true,
	"skillOverrides": {"swairm": "off"},
	"permissions": {
		"allow": ["mcp__swairm__projects", "mcp__swairm__swairm", "mcp__swairm__image", "PushNotification"],
		"ask": ["mcp__swairm__swairm_confirm"],
		"deny": ["Bash", "PowerShell", "Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch", "Agent", "Workflow",
			"Monitor", "Skill", "CronCreate", "CronDelete", "CronList", "EnterWorktree", "ExitWorktree", "RemoteTrigger",
			"ScheduleWakeup", "SendMessage", "ListAgents", "SavePlugin", "ReportFindings", "TaskStop", "McpTaskCheck",
			"Artifact", "ArtifactComments", "ArtifactData", "mcp__claude-artifacts",
			` + rule(dirs[1], "/**/.env") + `, ` + rule(dirs[1], "/**/.env.*") + `, ` + rule(dirs[1], "/.git/**") + `,
			` + rule(dirs[0], "/**/.env") + `, ` + rule(dirs[0], "/**/.env.*") + `, ` + rule(dirs[0], "/.git/**") + `],
		"additionalDirectories": [` + string(bakery) + `, ` + string(tide) + `],
		"blockReadsOutsideWorkingDirectories": true,
		"disableBypassPermissionsMode": "disable",
		"disableAutoMode": "disable"
	},
	"env": {"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "100000", "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"},
	"hooks": {
		"SessionStart": [{"hooks": [
			{"type": "command", "command": SELF, "args": ["_rc", "start"], "timeout": 10},
			{"type": "command", "command": SELF, "args": ["_rc", "wake"], "timeout": 1728000, "asyncRewake": true}]}],
		"UserPromptSubmit": [{"hooks": [{"type": "command", "command": SELF, "args": ["_rc", "busy"], "timeout": 10}]}],
		"Stop": [{"hooks": [
			{"type": "command", "command": SELF, "args": ["_rc", "idle"], "timeout": 10},
			{"type": "command", "command": SELF, "args": ["_rc", "wake"], "timeout": 1728000, "asyncRewake": true}]}],
		"SessionEnd": [{"hooks": [{"type": "command", "command": SELF, "args": ["_rc", "end"], "timeout": 10}]}]
	}}`
	rcSame(t, f, strings.ReplaceAll(want, "SELF", string(self)))
	rcSame(t, filepath.Join(rcHome(), ".mcp.json"), `{"mcpServers": {"swairm": {"type": "stdio", "command": `+string(self)+`,
		"args": ["mcp", "--stdio"], "alwaysLoad": true}}}`)

	// An absolute path in a rule starts with two slashes; what a rule would read as a pattern matches any character.
	if runtime.GOOS != "windows" {
		if got := rcRulePath("/w/my [app] (old)*"); got != "//w/my ?app? ?old??" {
			t.Errorf("rule path %q", got)
		}
	}
	// With no project the lists are still lists.
	var s struct {
		Permissions struct{ AdditionalDirectories []string }
	}
	if json.Unmarshal(rcSettings("x", nil), &s); s.Permissions.AdditionalDirectories == nil {
		t.Error("no projects: additionalDirectories is null")
	}
}

// rcSame fails unless the file holds the JSON wanted.
func rcSame(t *testing.T, file, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(readFile(file)), &g); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	if !reflect.DeepEqual(g, w) {
		a, _ := json.MarshalIndent(g, "", " ")
		b, _ := json.MarshalIndent(w, "", " ")
		t.Fatalf("%s holds\n%s\nwant\n%s", file, a, b)
	}
}

func TestRCFilesWrite(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "user", ".swarm")
	t.Setenv("HOME", filepath.Join(root, "user"))
	t.Setenv("USERPROFILE", filepath.Join(root, "user"))
	t.Setenv("SWAIRM_HOME", home)
	write(t, filepath.Join(root, "user", ".claude", "settings.json"), "{}\n")
	rcRegister(t, root, "tide")
	// tree lists the files under root, those of machineHome() or the others, with when each was written.
	tree := func(ours bool) map[string]time.Time {
		out := map[string]time.Time{}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			if in := strings.HasPrefix(p, home+string(filepath.Separator)); in == ours && !d.IsDir() {
				st, _ := d.Info()
				out[p] = st.ModTime()
			}
			return nil
		})
		return out
	}
	files := func() string {
		t.Helper()
		f, err := rcFiles()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	settings := func() []string {
		fs, _ := filepath.Glob(filepath.Join(rcPrivate(), "settings-*"))
		return fs
	}

	others := tree(false)
	first := files()
	if rcFilesStale(first) || !rcFilesStale("") {
		t.Error("stale: the file just written is, or none at all is not")
	}
	for _, f := range []string{first, filepath.Join(rcHome(), ".mcp.json"), filepath.Join(rcHome(), "CLAUDE.md")} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("%s is %o", f, st.Mode().Perm())
		}
	}
	if rel, err := filepath.Rel(rcHome(), first); err != nil || !strings.HasPrefix(rel, "..") {
		t.Errorf("the settings are in the session's folder: %s", rel)
	}

	// Everything is dated an hour back, so any write shows.
	past := time.Now().Add(-time.Hour).Round(time.Second)
	for f := range tree(true) {
		os.Chtimes(f, past, past)
	}
	before := tree(true)
	if again := files(); again != first {
		t.Errorf("a second run gave %s, not %s", again, first)
	}
	if after := tree(true); !reflect.DeepEqual(after, before) {
		t.Errorf("a second run wrote: %v, before %v", after, before)
	}

	// A server runs with the first file: it stays, unchanged, through every later change of the projects.
	if now := tree(false); !reflect.DeepEqual(now, others) {
		t.Errorf("written outside the machine home: %v, before %v", now, others)
	}
	held := readFile(first)
	updateRC(func(s *rcState) { s.Pid, s.Settings, s.Phase = os.Getpid(), first, rcOn })
	rcRegister(t, root, "tide", "bakery")
	if !rcFilesStale(first) {
		t.Error("a project registered since: not stale")
	}
	second := files()
	rcRegister(t, root, "tide", "bakery", "clinic")
	others = tree(false) // with the test's own new projects
	third := files()
	want := []string{first, third}
	slices.Sort(want)
	if got := settings(); second == first || third == second || !slices.Equal(got, want) {
		t.Errorf("settings files %v, want %v (second was %s)", got, want, second)
	}
	if st, _ := os.Stat(first); readFile(first) != held || !st.ModTime().Equal(past) {
		t.Error("the file in use was written")
	}
	// The server is gone: so is its file.
	updateRC(func(s *rcState) { s.Pid = 0 })
	files()
	if got := settings(); !slices.Equal(got, []string{third}) {
		t.Errorf("settings files with no server: %v", got)
	}
	if now := tree(false); !reflect.DeepEqual(now, others) {
		t.Errorf("written outside the machine home: %v, before %v", now, others)
	}
}

func TestRCInstructions(t *testing.T) {
	if len(rcMD) > 3<<10 {
		t.Errorf("rc.md is %d bytes, more than 3 KB", len(rcMD))
	}
	n := 0
	for _, m := range regexp.MustCompile("`(\\[[^`]*\\])`").FindAllStringSubmatchIndex(string(rcMD), -1) {
		s := string(rcMD[m[2]:m[3]])
		var args []string
		if err := json.Unmarshal([]byte(s), &args); err != nil || len(args) == 0 {
			t.Errorf("%s is not a command's args: %v", s, err)
			continue
		}
		n++
		line := string(rcMD[strings.LastIndex(string(rcMD[:m[0]]), "\n")+1 : m[0]])
		switch {
		case strings.Contains(line, "swairm_confirm"): // its own tool: settings only
			if len(args) < 2 || args[0] != "config" || !strings.Contains(args[1], "=") {
				t.Errorf("%s: swairm_confirm takes a setting", s)
			}
		case args[0] == "run":
			if len(args) != 3 || args[1] != "--now" && args[1] != "--stop" {
				t.Errorf("%s: a form of run the tool refuses", s)
			}
		case !slices.Contains(mcpCommands, args[0]):
			t.Errorf("%s: the tool refuses %s", s, args[0])
		case args[0] == "config" && strings.Contains(strings.Join(args, " "), "="):
			t.Errorf("%s: the tool only reads settings", s)
		case slices.Contains(args, "--as"):
			t.Errorf("%s: the tool refuses --as", s)
		}
	}
	if n < 15 {
		t.Errorf("only %d commands found in rc.md", n)
	}
	for _, want := range []string{"projects", "status", "answer", "search", "planner", "swairm_confirm", "SWAIRM", "PushNotification"} {
		if !strings.Contains(string(rcMD), want) {
			t.Errorf("rc.md does not name %s", want)
		}
	}
}
