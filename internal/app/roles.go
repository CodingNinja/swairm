package app

import (
	"embed"
	"strings"
)

//go:embed roles/*.md
var roleFS embed.FS

func cmdRole(e *Env, args []string) int {
	if len(args) != 1 {
		return e.usage("role builder|reviewer|conductor|planner")
	}
	b, err := roleFS.ReadFile("roles/" + strings.ToLower(args[0]) + ".md")
	if err != nil {
		return e.usage("role builder|reviewer|conductor|planner")
	}
	e.say("%s", strings.TrimSpace(string(b)))
	return 0
}
