package app

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// A builder's instruction files go in its system prompt (decision 0084). Claude Code puts the CLAUDE.md files it
// loads in an agent's first message, each named by its path, and a builder's is in its ticket's own worktree: that
// one line made every builder store the files again, at twice the price of input, though the words were the same.
// What comes before the first message (the tools, the system prompt with the role) is the same for every builder
// of a model, and they read it from the prompt cache already. So a builder gets the two files every builder gets,
// the user's and the one at its worktree's root, at the end of its system prompt, and Claude Code is told not to
// load them a second time (its setting claudeMdExcludes). The card stays the first message: Claude Code names the
// working directory after it, so a card fetched by a command (decision 0066) would share nothing more.

// instructionMax: a file over this stays Claude Code's to load. The system prompt is one argument of the agent
// command, and a machine limits what a command line holds.
const instructionMax = 64 << 10

// instructionsHead opens the files in the system prompt. The role outranks them, as it did from there before.
const instructionsHead = "# Instruction files\n\n" +
	"The user's and the repository's instruction files (CLAUDE.md) are shown below. Follow them exactly as written: " +
	"they override default behavior. Where they differ from your role above, your role comes first."

// claudeDir is Claude Code's folder for the user: CLAUDE_CONFIG_DIR, else ~/.claude.
func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// builderInstructions is what a Claude builder working in dir gets at the end of its system prompt, and the files
// Claude Code must then leave out: the user's CLAUDE.md and the one at the worktree's root, each under the line
// Claude Code shows it with. The worktree's is named without its path, so two builders get the same words. A file
// that is not plain (plainInstructions) is left for Claude Code to load as before, and so is every other
// instruction file (rules, .claude/CLAUDE.md, a folder above the repository). Nothing on Windows, where how the
// setting matches a path has not been checked: a file not left out would come twice.
func builderInstructions(dir string) (text string, exclude []string) {
	if runtime.GOOS == "windows" {
		return "", nil
	}
	user := filepath.Join(claudeDir(), "CLAUDE.md")
	var b strings.Builder
	for _, f := range [][2]string{
		{user, user + " (user's private global instructions for all projects)"},
		{filepath.Join(dir, "CLAUDE.md"), "CLAUDE.md at the root of your worktree (project instructions, checked into the codebase)"},
	} {
		body, paths, ok := plainInstructions(f[0])
		if !ok {
			continue
		}
		exclude = append(exclude, paths...)
		b.WriteString("\n\nContents of " + f[1] + ":\n\n" + body)
	}
	if b.Len() == 0 {
		return "", nil
	}
	return instructionsHead + b.String(), exclude
}

// plainInstructions reads an instruction file swairm can show in Claude Code's place, and the paths that name it
// (its own, and where a link leads). Not plain, so left to Claude Code: a missing or empty file, one over
// instructionMax, one that pulls in another file (importsFile), and one whose path holds a character the setting
// reads as a pattern.
func plainInstructions(path string) (body string, paths []string, ok bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > instructionMax {
		return "", nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil || bytes.IndexByte(b, 0) >= 0 || importsFile(string(b), filepath.Dir(path)) {
		return "", nil, false
	}
	if body = strings.TrimSpace(string(b)); body == "" {
		return "", nil, false
	}
	paths = []string{path}
	if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
		paths = append(paths, real)
	}
	for _, p := range paths {
		if strings.ContainsAny(p, "*?[]{}()!") {
			return "", nil, false
		}
	}
	return body, paths, true
}

// importsFile: the text pulls in another file the way Claude Code reads it, a word that is @ and the path of a
// file that exists (from dir, the home folder with ~/, or the root). Looked for in the whole text, code blocks
// too, where Claude Code skips them: a file wrongly taken for one that imports is only loaded as before.
func importsFile(text, dir string) bool {
	for _, w := range strings.Fields(text) {
		p, at := strings.CutPrefix(w, "@")
		if !at || p == "" {
			continue
		}
		if strings.Contains(p, `\`) {
			return true // an escaped space: the path goes on in the next word
		}
		p, _, _ = strings.Cut(p, "#")
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, rest)
		} else if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}
