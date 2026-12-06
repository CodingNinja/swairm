package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A builder's question to the conductor gets its own answerer agent, not a coordinator shift (decision 0049). The
// answerer answers, answers again on a follow-up, and ends once the asker confirms. It runs the answerer model
// (opus unless agent_models says otherwise) and only looks: Bash and Read. Its first message is the fixed one and
// its task comes from swairm task (decision 0066).
func TestAnswererAnswersUntilTheAskerConfirms(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "claude")
	write(t, fake, `#!/bin/bash
printf '%s\n' "$@" > `+dir+`/args
swairm task > `+dir+`/task
case "$(cat `+dir+`/task)" in
*"Q1 from b1"*)
  swairm answer 1 "use x.txt" >/dev/null
  out=$(swairm wait settled:1); echo "$out" > `+dir+`/settled
  case "$out" in FOLLOW-UP*)
    swairm answer 1 "x.txt in the root" >/dev/null
    swairm wait settled:1 >> `+dir+`/settled ;;
  esac
  echo '{"type":"result","total_cost_usd":0.01,"result":"ANSWERED Q1: x.txt"}' ;;
*) echo '{"type":"result","total_cost_usd":0.01,"result":"shift done"}' ;;
esac
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`"}`)
	w := building(t, d, "b1")
	out, c := sw(t, w, "", "ask", "conductor", "which file?")
	must(t, "ASKED Q1", out, c)
	// A question nobody waits on any more (its ticket is on hold) gets no agent.
	w2 := building(t, d, "b2")
	out, c = sw(t, w2, "", "ask", "conductor", "which colour?")
	must(t, "ASKED Q2", out, c)
	out, c = sw(t, d, "", "ticket", "set", "b2", "state=hold", "reason=parked")
	if c != 0 {
		t.Fatalf("ticket set: %s", out)
	}

	r, _ := openRepo(d)
	var log bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &log, Cwd: d}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r.p("conduct.json"))
	s.fill()
	if s.count("answerer") != 1 || s.count("conductor") != 0 {
		t.Fatalf("want one answerer (Q1, not the held ticket's Q2) and no coordinator shift, got %d and %d:\n%s", s.count("answerer"), s.count("conductor"), log.String())
	}
	s.fill()
	if s.count("answerer") != 1 {
		t.Fatal("a second answerer started for the same question")
	}

	out, _ = sw(t, w, "", "wait", "--for", "0.2", "answer:1")
	must(t, "ANSWER Q1 by answerer: use x.txt", out, 0)
	must(t, "swairm confirm 1", out, 0)
	out, c = sw(t, w, "", "followup", "1", "which folder?")
	must(t, "ASKED Q1 again", out, c)
	out, _ = sw(t, w, "", "wait", "--for", "0.2", "answer:1")
	must(t, "ANSWER Q1 by answerer: x.txt in the root", out, 0)
	out, c = sw(t, w, "", "confirm", "1")
	must(t, "CONFIRMED Q1", out, c)
	reapAll(t, s)

	settled := readFile(filepath.Join(dir, "settled"))
	for _, want := range []string{"FOLLOW-UP Q1 from b1", "which folder?", "SETTLED Q1: b1 confirmed"} {
		if !strings.Contains(settled, want) {
			t.Fatalf("the answerer's waits said:\n%s\nwant %q", settled, want)
		}
	}
	args := readFile(filepath.Join(dir, "args"))
	if !strings.Contains(args, "\n--model\nopus\n") || !strings.Contains(args, "\n--tools\nBash,Read\n") {
		t.Fatalf("answerer args:\n%s", args)
	}
	if !strings.HasPrefix(args, "-p\n"+taskPrompt+"\n") || strings.Contains(args, "which file?") {
		t.Fatalf("the first message is not the fixed one, or the question is in the arguments:\n%s", args)
	}
	task := readFile(filepath.Join(dir, "task"))
	for _, want := range []string{"Q1 from b1: which file?", "worktree " + w, "swairm answer 1"} {
		if !strings.Contains(task, want) {
			t.Fatalf("swairm task printed:\n%s\nwant %q", task, want)
		}
	}
	if s.coordNeeded() {
		t.Fatal("a coordinator shift is wanted for a question the answerer settled")
	}
}

// A question two answerers ended without answering goes to a coordinator shift; with answerers -1 every question
// does, as before.
func TestQuestionFallsBackToACoordinatorShift(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "claude")
	write(t, fake, "#!/bin/bash\necho '{\"type\":\"result\",\"total_cost_usd\":0.01,\"result\":\"nothing\"}'\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`"}`)
	w := building(t, d, "b1")
	sw(t, w, "", "ask", "conductor", "which file?")
	r, _ := openRepo(d)
	var log bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &log, Cwd: d}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r.p("conduct.json"))
	for try := 1; try <= answererTries; try++ {
		if s.coordNeeded() {
			t.Fatalf("a coordinator shift is wanted before answerer %d", try)
		}
		s.fill()
		if s.count("answerer") != 1 {
			t.Fatalf("try %d: no answerer started:\n%s", try, log.String())
		}
		reapAll(t, s)
	}
	if !s.coordNeeded() {
		t.Fatal("no coordinator shift after two answerers gave no answer")
	}
	s.fill()
	if s.count("answerer") != 0 || s.count("conductor") != 1 {
		t.Fatalf("want the coordinator, not a third answerer: %d answerers, %d shifts", s.count("answerer"), s.count("conductor"))
	}
	reapAll(t, s)

	write(t, filepath.Join(d, "swairm.json"), `{"agent": "`+fake+`", "answerers": -1}`)
	r2, _ := openRepo(d)
	s2, _ := newSupervisor(r2, &Env{Out: &log, Cwd: d}, 1)
	sw(t, w, "", "ask", "conductor", "which folder?")
	if !s2.coordNeeded() {
		t.Fatal("answerers -1: the coordinator shift answers, as before")
	}
}
