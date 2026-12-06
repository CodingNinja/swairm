package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two answerers for two questions are started with the same arguments but their own hook settings: the same first
// message and the same system prompt, so the second reads its start from the cache the first stored (decision
// 0066). Each fetches its own question with swairm task. An agent command that is not Claude Code has no such
// cache: it gets role and task as its prompt, as before.
func TestAgentsThatFetchTheirTaskStartAlike(t *testing.T) {
	for _, agent := range []string{"claude", "othertool"} {
		dir := t.TempDir()
		fake := filepath.Join(dir, agent)
		write(t, fake, `#!/bin/bash
printf '%s\0' "$@" > `+dir+`/args.$$
swairm task > `+dir+`/task.$$ 2>&1
echo '{"type":"result","total_cost_usd":0.01,"result":"nothing"}'
`)
		os.Chmod(fake, 0o755)
		d := newRepo(t, `{"agent": "`+fake+`", "answerers": 2}`)
		for i, id := range []string{"f1", "f2"} {
			out, c := sw(t, building(t, d, id), "", "ask", "conductor", "question "+id+"?")
			must(t, "ASKED Q"+string(rune('1'+i)), out, c)
		}
		r, _ := openRepo(d)
		var log bytes.Buffer
		s, err := newSupervisor(r, &Env{Out: &log, Cwd: d}, 1)
		if err != nil {
			t.Fatal(err)
		}
		s.fillAnswerers()
		if n := s.count("answerer"); n != 2 {
			t.Fatalf("%s: %d answerers, want 2:\n%s", agent, n, log.String())
		}
		reapAll(t, s)
		os.Remove(r.p("conduct.json"))
		var prompts, systems, tasks []string
		for _, f := range mustGlob(t, filepath.Join(dir, "args.*")) {
			args := strings.Split(readFile(f), "\x00")
			p, _ := argAfter(args, "-p")
			sys, _ := argAfter(args, "--append-system-prompt")
			prompts, systems = append(prompts, p), append(systems, sys)
			tasks = append(tasks, readFile(filepath.Join(dir, "task"+filepath.Ext(f))))
		}
		if len(prompts) != 2 {
			t.Fatalf("%s: %d agents wrote their arguments", agent, len(prompts))
		}
		both := strings.Join(tasks, "\n")
		if agent != "claude" {
			if prompts[0] == prompts[1] || !strings.Contains(prompts[0]+prompts[1], "question f1?") || !strings.Contains(both, "ERROR no task") {
				t.Fatalf("another agent command should get its task in its prompt and have none to fetch:\n%q\n%s", prompts, both)
			}
			continue
		}
		if prompts[0] != taskPrompt || prompts[1] != taskPrompt || systems[0] != systems[1] || !strings.Contains(systems[0], "swairm answerer") {
			t.Fatalf("the two answerers do not start alike:\n%q\n%q", prompts, systems)
		}
		if tasks[0] == tasks[1] || !strings.Contains(both, "from f1: question f1?") || !strings.Contains(both, "from f2: question f2?") {
			t.Fatalf("each answerer should fetch its own question:\n%s", both)
		}
	}
}

// swairm task is only for an agent the daemon started: anyone else is told so, and a name is never a path.
func TestTaskOnlyForADaemonAgent(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	t.Setenv("SWAIRM_AGENT", "")
	out, c := sw(t, d, "", "task")
	if c != 1 || !strings.Contains(out, "ERROR no task: only an agent the daemon started has one") {
		t.Fatalf("no agent: exit %d: %s", c, out)
	}
	r, _ := openRepo(d)
	os.MkdirAll(r.p("agents"), 0o755)
	write(t, r.taskFile("answerer-7"), "Q7 from x: which?\n")
	t.Setenv("SWAIRM_AGENT", "answerer-7")
	out, c = sw(t, d, "answerer", "task")
	if c != 0 || strings.TrimSpace(out) != "Q7 from x: which?" {
		t.Fatalf("its task: exit %d: %q", c, out)
	}
	for _, name := range []string{"answerer-8", "../agents/answerer-7"} {
		t.Setenv("SWAIRM_AGENT", name)
		if out, c = sw(t, d, "answerer", "task"); c != 1 || !strings.HasPrefix(out, "ERROR no task") {
			t.Fatalf("%s: exit %d: %s", name, c, out)
		}
	}
}
