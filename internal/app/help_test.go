package app

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// The help is how an agent that has not read the skill finds a command. An agent read it through `cut -c1-220`,
// lost the last command of a 325-character line, and built its own timer for something `swairm schedule` does. Every
// line stays within helpWidth, every command the dispatch takes is named, and help <command> or <command> --help
// prints that command's whole group, its indented lines too.
func TestHelpNamesEveryCommandOnShortLines(t *testing.T) {
	for _, l := range strings.Split(help, "\n") {
		if n := utf8.RuneCountInString(l); n > helpWidth {
			t.Errorf("help line is %d characters, over %d:\n%s", n, helpWidth, l)
		}
	}

	src, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	body = body[strings.Index(body, "\nfunc Run("):]
	body = body[:strings.Index(body, "\n}\n")]
	// Aliases and the commands only swairm's own agents and processes run, from their prompts.
	unlisted := map[string]bool{"version": true, "--version": true, "tickets": true, "epics": true, "notify-reply": true,
		"task": true}
	flat := " " + strings.ReplaceAll(help, "\n", " ") + " "
	n := 0
	for _, m := range regexp.MustCompile(`\n\tcase ([^:\n]+):`).FindAllStringSubmatch(body, -1) {
		for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(m[1], -1) {
			name := q[1]
			n++
			if strings.HasPrefix(name, "_") || unlisted[name] {
				continue
			}
			if !strings.Contains(flat, " "+name+" ") {
				t.Errorf("swairm %s is not in the help", name)
			}
		}
	}
	if n < 20 {
		t.Fatalf("found %d commands in Run's switch: the scan no longer reads app.go", n)
	}

	d := t.TempDir()
	for _, args := range [][]string{{"schedule", "--help"}, {"help", "schedule"}} {
		out, c := sw(t, d, "", args...)
		if c != 0 || !strings.Contains(out, "schedule <reset|landed:ID|03:00|2h|2026-12-24T09:00>") ||
			!strings.Contains(out, "schedule off") || strings.Contains(out, "Wait ") {
			t.Fatalf("swairm %s did not print the schedule lines alone (exit %d):\n%s", strings.Join(args, " "), c, out)
		}
	}
	out, _ := sw(t, d, "", "conduct", "--help")
	must(t, "(on by itself once tickets exist)", out, 0)

	// The other places an agent looks for a ticket's start time say where it is.
	must(t, "swairm schedule", string(ticketsSchema), 0)
	must(t, "swairm schedule", ticketUsage["set"], 0)
}
