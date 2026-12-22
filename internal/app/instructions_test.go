package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// startOf is what one fake agent was started with: its folder, first message, system prompt and the instruction
// files its settings tell Claude Code to leave out.
type startOf struct {
	cwd, prompt, system string
	exclude             []string
}

// startsIn reads what the fake agents of fakeClaude wrote in dir, one startOf per agent.
func startsIn(t *testing.T, dir string) []startOf {
	t.Helper()
	var out []startOf
	for _, f := range mustGlob(t, filepath.Join(dir, "args.*")) {
		args := strings.Split(readFile(f), "\x00")
		s := startOf{cwd: strings.TrimSpace(readFile(filepath.Join(dir, "cwd"+filepath.Ext(f))))}
		s.prompt, _ = argAfter(args, "-p")
		s.system, _ = argAfter(args, "--append-system-prompt")
		settings, _ := argAfter(args, "--settings")
		var set struct {
			Exclude []string `json:"claudeMdExcludes"`
		}
		if settings != "" && json.Unmarshal([]byte(settings), &set) != nil {
			t.Fatalf("settings are not JSON: %s", settings)
		}
		s.exclude = set.Exclude
		out = append(out, s)
	}
	return out
}

// fakeClaude is an agent command of the given file name that records its arguments and folder, then ends.
func fakeClaude(t *testing.T, dir, name string) string {
	t.Helper()
	fake := filepath.Join(dir, name)
	write(t, fake, `#!/bin/bash
printf '%s\0' "$@" > `+dir+`/args.$$
pwd -P > `+dir+`/cwd.$$
echo '{"type":"result","total_cost_usd":0,"result":"BLOCKED: test"}'
`)
	os.Chmod(fake, 0o755)
	return fake
}

// userInstructions gives the test a user's CLAUDE.md of its own and returns the file's path.
func userInstructions(t *testing.T, text string) string {
	t.Helper()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	write(t, filepath.Join(dir, "CLAUDE.md"), text)
	return filepath.Join(dir, "CLAUDE.md")
}

// Two builders in two worktrees are started with the same system prompt, the user's and the repository's
// instruction files at its end, and each is told to leave out the two files it would load itself: what they have
// in common comes before anything that names a worktree, so the second reads it from the cache the first stored
// (decision 0084). Each still gets its own card as its first message.
func TestBuildersShareTheirInstructionFiles(t *testing.T) {
	dir := t.TempDir()
	user := userInstructions(t, "# Mine\nAnswer in one line.\n")
	d := newRepo(t, `{"agent": "`+fakeClaude(t, dir, "claude")+`", "lanes": 2}`)
	write(t, filepath.Join(d, "CLAUDE.md"), "# Project rules\nIndent with tabs.\n")
	git(d, "add", "CLAUDE.md")
	git(d, "commit", "-q", "-m", "rules")
	for _, id := range []string{"i1", "i2"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", "ticket "+id)
	}
	sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "0.05")

	got := startsIn(t, dir)
	if len(got) != 2 {
		t.Fatalf("%d builders started, want 2", len(got))
	}
	a, b := got[0], got[1]
	if a.system != b.system {
		t.Fatalf("two builders' system prompts differ:\n%s\n---\n%s", a.system, b.system)
	}
	for _, want := range []string{instructionsHead, "Answer in one line.", "Indent with tabs.",
		"Contents of " + user + " (user's private global instructions for all projects):",
		"Contents of CLAUDE.md at the root of your worktree (project instructions, checked into the codebase):"} {
		must(t, want, a.system, 0)
	}
	if strings.Contains(a.system, ".worktrees") {
		t.Fatalf("a worktree's path in the system prompt, so no two builders share it:\n%s", a.system)
	}
	if role, files := strings.Index(a.system, "# Builder: build one ticket"), strings.Index(a.system, instructionsHead); role < 0 || files < role ||
		strings.Index(a.system, "Messages from swairm:") > files {
		t.Fatalf("the instruction files must come last, after the role and the rules:\n%s", a.system)
	}
	if a.cwd == b.cwd || a.prompt == b.prompt {
		t.Fatalf("each builder has its own worktree and card: %q %q", a.cwd, b.cwd)
	}
	for _, s := range got {
		id := filepath.Base(s.cwd)
		must(t, "This is its card", s.prompt, 0)
		must(t, "STARTED "+id, s.prompt, 0)
		if strings.Contains(s.prompt, "Indent with tabs.") {
			t.Fatalf("the instruction file is in the first message too:\n%s", s.prompt)
		}
		if want := []string{user, filepath.Join(s.cwd, "CLAUDE.md")}; !slices.Equal(s.exclude, want) {
			t.Fatalf("%s leaves out %q, want %q", id, s.exclude, want)
		}
	}
}

// Only a Claude builder gets them there. An answerer runs in the main checkout, where every agent's files have
// the same path already: Claude Code loads them as before. Another agent command has no such setting.
func TestOnlyAClaudeBuilderGetsInstructionFilesInItsPrompt(t *testing.T) {
	userInstructions(t, "# Mine\nAnswer in one line.\n")
	dir := t.TempDir()
	d := newRepo(t, `{"agent": "`+fakeClaude(t, dir, "claude")+`", "answerers": 1}`)
	write(t, filepath.Join(d, "CLAUDE.md"), "# Project rules\nIndent with tabs.\n")
	git(d, "add", "CLAUDE.md")
	git(d, "commit", "-q", "-m", "rules")
	out, c := sw(t, building(t, d, "q1"), "", "ask", "conductor", "which file?")
	must(t, "ASKED Q1", out, c)
	r, _ := openRepo(d)
	var log bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &log, Cwd: d}, 1)
	if err != nil {
		t.Fatal(err)
	}
	s.fillAnswerers()
	reapAll(t, s)
	os.Remove(r.p("conduct.json"))
	got := startsIn(t, dir)
	if len(got) != 1 || !strings.Contains(got[0].system, "swairm answerer") {
		t.Fatalf("no answerer started:\n%s", log.String())
	}
	if strings.Contains(got[0].system, "Indent with tabs.") || strings.Contains(got[0].system, "Answer in one line.") || len(got[0].exclude) > 0 {
		t.Fatalf("an answerer's instruction files are Claude Code's to load: %q\n%s", got[0].exclude, got[0].system)
	}

	args := strings.Join(agentArgs(t, "other-agent", ""), "\n")
	if strings.Contains(args, "Answer in one line.") || strings.Contains(args, "claudeMdExcludes") {
		t.Fatalf("another agent command got Claude Code's instruction files:\n%s", args)
	}
}

// A file swairm cannot show exactly as Claude Code would is left for Claude Code to load: neither in the prompt
// nor left out. So are a missing and an empty one.
func TestInstructionFilesLeftToTheAgentCommand(t *testing.T) {
	user := userInstructions(t, "mine\n")
	w, _ := filepath.EvalSymlinks(t.TempDir())
	file := filepath.Join(w, "CLAUDE.md")
	onlyUser := func(why string) {
		t.Helper()
		text, exclude := builderInstructions(w)
		if strings.Contains(text, "root of your worktree") || !slices.Equal(exclude, []string{user}) || !strings.Contains(text, "\n\nmine") {
			t.Fatalf("%s: the worktree's file should be left to the agent command, the user's kept: %q\n%s", why, exclude, text)
		}
	}
	onlyUser("no file")
	write(t, file, "  \n")
	onlyUser("an empty file")
	write(t, file, strings.Repeat("x", instructionMax+1))
	onlyUser("a file too big for a command line")
	write(t, filepath.Join(w, "docs", "rules.md"), "rules\n")
	write(t, file, "Read this first.\n@docs/rules.md\n")
	onlyUser("a file that pulls in another")
	write(t, file, "See @"+filepath.Join(w, "docs", "rules.md")+" for more.\n")
	onlyUser("a file that pulls one in by its full path")
	write(t, file, "See @docs/my\\ rules.md\n")
	onlyUser("a pulled-in path with a space")

	// Words with an @ that name no file are not imports: a package, an address, a file that is not there.
	write(t, file, "Use @scope/pkg, write to me@example.org, and @docs/missing.md is gone.\n")
	text, exclude := builderInstructions(w)
	if !slices.Equal(exclude, []string{user, file}) || !strings.HasSuffix(text, "@docs/missing.md is gone.") {
		t.Fatalf("a plain file should be shown and left out: %q\n%s", exclude, text)
	}

	// A file that is a link is left out under both names: Claude Code may know it by either.
	os.Remove(file)
	write(t, filepath.Join(w, "AGENTS.md"), "shared rules\n")
	if err := os.Symlink("AGENTS.md", file); err != nil {
		t.Fatal(err)
	}
	if _, exclude = builderInstructions(w); !slices.Equal(exclude, []string{user, file, filepath.Join(w, "AGENTS.md")}) {
		t.Fatalf("a linked file's two names: %q", exclude)
	}

	// A path the setting would read as a pattern is not left out, so the file is not shown either.
	odd := filepath.Join(w, "a[1]")
	write(t, filepath.Join(odd, "CLAUDE.md"), "odd\n")
	if text, exclude = builderInstructions(odd); strings.Contains(text, "odd") || !slices.Equal(exclude, []string{user}) {
		t.Fatalf("a pattern character in the path: %q\n%s", exclude, text)
	}

	// Neither file: nothing is added and nothing left out.
	os.Remove(user)
	if text, exclude = builderInstructions(odd); text != "" || exclude != nil {
		t.Fatalf("no plain file: %q %q", text, exclude)
	}
}
