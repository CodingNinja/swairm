package app

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// git runs one git command in dir and returns trimmed stdout. In a folder under .worktrees, git looks for the
// repository no higher than .worktrees: a ticket's folder that is no worktree (files a job wrote at a retired
// worktree's path) is then no repository, where git would otherwise walk up and act on the main checkout.
func git(dir string, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0", "GIT_MERGE_AUTOEDIT=no")
	if top := worktreesDir(dir); top != "" {
		ceil := top
		if prev := os.Getenv("GIT_CEILING_DIRECTORIES"); prev != "" {
			ceil = prev + string(os.PathListSeparator) + top
		}
		c.Env = append(c.Env, "GIT_CEILING_DIRECTORIES="+ceil)
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	s := strings.TrimSpace(out.String())
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = s
		}
		return s, fmt.Errorf("git %s: %s", args[0], firstLines(msg, 6))
	}
	return s, nil
}

// worktreesDir is the .worktrees folder dir is inside, "" when it is in none.
func worktreesDir(dir string) string {
	sep := string(filepath.Separator)
	d := filepath.Clean(dir)
	if i := strings.LastIndex(d, sep+".worktrees"+sep); i >= 0 {
		return d[:i+len(sep+".worktrees")]
	}
	return ""
}

func lines(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(strings.TrimSpace(s), "\n")
}

func firstLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = append(l[:n], fmt.Sprintf("... (%d more lines)", len(l)-n))
	}
	return strings.Join(l, "\n")
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// rebase rebases the worktree onto base. On a conflict it aborts and returns the conflicted files.
func rebase(dir, base string) (conflicts []string, err error) {
	if _, err = git(dir, "rebase", "--quiet", base); err == nil {
		return nil, nil
	}
	conflicts = lines(mustGit(dir, "diff", "--name-only", "--diff-filter=U"))
	git(dir, "rebase", "--abort")
	if len(conflicts) == 0 {
		return nil, err
	}
	return conflicts, nil
}

func mustGit(dir string, args ...string) string {
	s, _ := git(dir, args...)
	return s
}

func rev(dir, ref string) string { return mustGit(dir, "rev-parse", "--verify", "--quiet", ref) }
