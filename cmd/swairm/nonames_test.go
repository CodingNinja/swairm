package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Swairm embeds nothing from one project or machine. This reads the machine's registry of repositories and fails
// on any tracked file that names one of them or a path on this machine. It lives here, not in internal/app,
// because that package's TestMain points HOME at a temp dir.
func TestNoMachineNamesInSource(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home directory")
	}
	raw, err := os.ReadFile(filepath.Join(home, ".swarm", "repos.json"))
	if err != nil {
		t.Skip("no registry on this machine")
	}
	var repos map[string]string
	if json.Unmarshal(raw, &repos) != nil {
		t.Skip("registry unreadable")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	hits, own, err := nameGuard(root, home, repos)
	if err != nil {
		t.Skip("not a git checkout: " + err.Error())
	}
	if len(own) > 0 {
		t.Logf("not looked for by name, the last release uses the word itself: %s", strings.Join(own, ", "))
	}
	for _, h := range hits {
		t.Error(h)
	}
}

// nameGuard reads every tracked file under root and returns one line for each line that names a registered
// repository (repos: its folder to its name) or a path on this machine.
//
// A folder can be called by a word swairm's own text uses (build, test, site). Such a name cannot tell a project
// from the word, and it would fail the check on every line that has the word. So a name the last release already
// uses is not looked for (own lists those); its folder's path still is. The last release is what it is measured
// against because a change cannot move it: a name written since, committed or not, is found.
func nameGuard(root, home string, repos map[string]string) (hits, own []string, err error) {
	ls := exec.Command("git", "ls-files", "-z")
	ls.Dir = root
	out, err := ls.Output()
	if err != nil {
		return nil, nil, err
	}
	release := ""
	desc := exec.Command("git", "describe", "--tags", "--abbrev=0")
	desc.Dir = root
	if b, err := desc.Output(); err == nil {
		release = strings.TrimSpace(string(b))
	}

	var words []*regexp.Regexp // whole-word names
	var plain []string         // literal strings
	plain = append(plain, home)
	for path, name := range repos {
		if path == root || strings.HasPrefix(root, path+string(filepath.Separator)) {
			continue // this repository's own name and path
		}
		if len(name) >= 4 {
			w := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_-])`)
			if release != "" && releaseUses(root, release, name, w) {
				own = append(own, name)
			} else {
				words = append(words, w)
			}
		}
		plain = append(plain, path)
		if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
			plain = append(plain, "~/"+strings.Split(filepath.ToSlash(rel), "/")[0]+"/")
		}
	}
	slices.Sort(own)

	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			continue // missing or binary
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 1<<20), 1<<26)
		for n := 1; sc.Scan(); n++ {
			line := sc.Text()
			hit := ""
			for _, p := range plain {
				if strings.Contains(line, p) {
					hit = p
					break
				}
			}
			for _, w := range words {
				if hit == "" && w.MatchString(line) {
					hit = w.String()
				}
			}
			if hit != "" {
				hits = append(hits, fmt.Sprintf("%s:%d names a project or machine path (%s)", f, n, hit))
			}
		}
	}
	return hits, own, nil
}

// releaseUses is whether a text file of the release has the name as a whole word.
func releaseUses(root, release, name string, w *regexp.Regexp) bool {
	grep := exec.Command("git", "grep", "-I", "-h", "-i", "-F", "-e", name, release)
	grep.Dir = root
	out, err := grep.Output()
	if err != nil {
		return false // no line has it
	}
	for _, line := range strings.Split(string(out), "\n") {
		if w.MatchString(line) {
			return true
		}
	}
	return false
}

// The guard, on a repository of its own: a folder called by a word the last release uses is not looked for by
// name, a project's name and a machine path are, and with no release every name is.
func TestNameGuardLeavesTheReleasesOwnWords(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid",
			"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		c.Dir = root
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", name)
	}
	home := filepath.Join(string(filepath.Separator)+"home", "someone")
	repos := map[string]string{
		filepath.Join(home, "work", "build"): "build",
		filepath.Join(home, "shops", "acme"): "acme-shop",
	}
	lines := func(hits []string) string { return strings.Join(hits, "\n") }

	git("init", "-q")
	write("README.md", "make build makes the binary\n")
	git("commit", "-q", "-m", "first")
	hits, own, err := nameGuard(root, home, repos)
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 0 || len(hits) != 1 || !strings.HasPrefix(hits[0], "README.md:1 ") {
		t.Fatalf("with no release every name is looked for, got own %v and:\n%s", own, lines(hits))
	}

	git("tag", "-a", "v1.0.0", "-m", "one")
	write("notes.md", "make build again\nseen in acme-shop\nfiles under ~/work/ here\n")
	git("commit", "-q", "-m", "second")
	write("more.md", "the Build mode\nACME-SHOP again\n") // not committed
	hits, own, err = nameGuard(root, home, repos)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(own, []string{"build"}) {
		t.Fatalf("the release's own word: got %v, want [build]", own)
	}
	var got []string
	for _, h := range hits {
		got = append(got, strings.SplitN(h, " ", 2)[0])
	}
	slices.Sort(got)
	if want := []string{"more.md:2", "notes.md:2", "notes.md:3"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v:\n%s", got, want, lines(hits))
	}
}
