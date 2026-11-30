package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

	var words []*regexp.Regexp // whole-word names
	var plain []string         // literal strings
	plain = append(plain, home)
	for path, name := range repos {
		if path == root || strings.HasPrefix(root, path+string(filepath.Separator)) {
			continue // this repository's own name and path
		}
		if len(name) >= 4 {
			words = append(words, regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_-])`+regexp.QuoteMeta(name)+`($|[^A-Za-z0-9_-])`))
		}
		plain = append(plain, path)
		if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
			plain = append(plain, "~/"+strings.Split(filepath.ToSlash(rel), "/")[0]+"/")
		}
	}

	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Skip("not a git checkout: " + err.Error())
	}
	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" || f == "IDEAS.md" || strings.HasPrefix(f, "archive/") {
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
				t.Errorf("%s:%d names a project or machine path (%s)", f, n, hit)
			}
		}
	}
}
