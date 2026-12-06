package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Health check of the instruction files (decision 0067): what the agent command loads from the repository at every
// start, before the role and the ticket. An agent stores them when it starts and reads them again on every call, so
// a long file is a cost each agent of the repository carries: in one repository a 33 KB file was half of what every
// agent started with. The check only reads sizes. It joins the registry from here, so health.go is not edited.

func init() {
	healthChecks = append(healthChecks, healthCheck{"instructions", checkInstructions})
}

// instructionsMax: the instruction files may be this big together before the check says so: about 4.5k tokens,
// half of what an agent starts with in a repository that has none. Tests lower it.
var instructionsMax int64 = 16 << 10

// instructionFiles are the files the agent command loads from a checkout's root at every start.
func instructionFiles(agent string) []string {
	if isClaude(agent) {
		return []string{"CLAUDE.md", ".claude/CLAUDE.md", "CLAUDE.local.md"}
	}
	return []string{"AGENTS.md"}
}

func kib(n int64) string { return fmt.Sprintf("%d KB", (n+512)>>10) }

// checkInstructions: the repository's instruction files are over instructionsMax together.
func checkInstructions(r *Repo) []Finding {
	var total int64
	var names, sizes []string
	for _, f := range instructionFiles(r.Cfg.Agent) {
		st, err := os.Stat(filepath.Join(r.Main, filepath.FromSlash(f)))
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			continue
		}
		total += st.Size()
		names, sizes = append(names, f), append(sizes, f+" "+kib(st.Size()))
	}
	if total <= instructionsMax {
		return nil
	}
	what := fmt.Sprintf("%s is %s", names[0], kib(total))
	if len(names) > 1 {
		what = fmt.Sprintf("the instruction files are %s together (%s)", kib(total), strings.Join(sizes, ", "))
	}
	tokens := (total*2/7 + 500) / 1000 // about 3.5 bytes a token
	return []Finding{{ID: "",
		Message: fmt.Sprintf("%s, about %dk tokens: every agent stores that when it starts and reads it again on every call", what, tokens),
		Fix: fmt.Sprintf("shorten to under %s: keep what every agent must know, and move the rest into documents that a ticket's read key names",
			kib(instructionsMax))}}
}
