package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hookText decodes `swairm _hook` output; "" when it printed nothing.
func hookText(t *testing.T, out string) string {
	t.Helper()
	if strings.TrimSpace(out) == "" {
		return ""
	}
	var h struct {
		Out struct {
			Event string `json:"hookEventName"`
			Ctx   string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &h); err != nil || h.Out.Event != "PostToolUse" {
		t.Fatalf("not PostToolUse hook output (%v):\n%s", err, out)
	}
	return h.Out.Ctx
}

// The hook hands an agent its unread messages once, says nothing when there are none, and repeats the wrap-up for
// an agent past it. Outside a repository it prints nothing and never fails the tool call.
func TestHookDeliversMessages(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "h1", "--title", "hooked")
	out, c := sw(t, d, "", "_hook", "h1", "builder-h1-1")
	if c != 0 || out != "" {
		t.Fatalf("nothing unread must print nothing, got exit %d:\n%s", c, out)
	}
	sw(t, d, "conductor", "msg", "h1", "stop touching docs/")
	out, _ = sw(t, d, "", "_hook", "h1", "builder-h1-1")
	ctx := hookText(t, out)
	must(t, "SWAIRM MSG conductor>h1", ctx, 0)
	must(t, "stop touching docs/", ctx, 0)
	must(t, "instructions from the swarm", ctx, 0)
	if out, _ = sw(t, d, "", "_hook", "h1", "builder-h1-1"); out != "" {
		t.Fatalf("a message is delivered once, got again:\n%s", out)
	}
	if out, _ = sw(t, d, "h1", "inbox"); strings.Contains(out, "stop touching") {
		t.Fatalf("delivered by the hook, still unread in the inbox:\n%s", out)
	}

	// Past the wrap-up line: every tool call says it again until the agent ends.
	r, _ := openRepo(d)
	write(t, r.p("agents", "builder-h1-1.json"), `{"name":"builder-h1-1","ticket":"h1","context":162000,"warned":true}`)
	out, _ = sw(t, d, "", "_hook", "h1", "builder-h1-1")
	must(t, "WRAP UP still in force (context 162k)", hookText(t, out), 0)
	out, _ = sw(t, d, "", "_hook", "h1", "builder-h1-1")
	must(t, "WRAP UP still in force", hookText(t, out), 0)

	if out, c = sw(t, t.TempDir(), "", "_hook", "h1", "builder-h1-1"); c != 0 || out != "" {
		t.Fatalf("outside a repository the hook must be silent, got exit %d:\n%s", c, out)
	}
}

// The daemon starts a Claude agent with the hook installed and the rule to obey it in its prompt; the hook command
// it passes works as written (quoting, directory, identity). Another agent command gets neither.
func TestLaunchInstallsHook(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "claude") // named claude: the hook is Claude Code's
	write(t, fake, `#!/bin/bash
printf '%s\0' "$@" > `+argsFile+`
printf '%s' "$SWAIRM_HOOK" > "$0.hook"
echo '{"type":"result","total_cost_usd":0,"result":"BLOCKED h2: test"}'
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "h2", "--title", "hooked")
	sw(t, d, "conductor", "msg", "h2", "WRAP UP: test")
	sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "0.05")

	b, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("agent never started: %v", err)
	}
	args := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	var prompt, settings, system string
	for i, a := range args {
		switch a {
		case "-p":
			prompt = args[i+1]
		case "--settings":
			settings = args[i+1]
		case "--append-system-prompt":
			system = args[i+1]
		}
	}
	// The role and the rules are system prompt; the user message is only the task (the card).
	must(t, "instructions from the swarm that runs this build", system, 0)
	must(t, "Brevity is for your messages, never the work", system, 0)
	must(t, "# Builder: build one ticket and land it", system, 0)
	must(t, "This is its card", prompt, 0)
	// A message sent before it started is on its card, and its commands leave later ones to the hook.
	must(t, "MSG conductor>h2", prompt, 0)
	if got := string(mustRead(t, fake+".hook")); got != "1" {
		t.Fatalf("a hooked agent's environment must say so, got SWAIRM_HOOK=%q", got)
	}
	sw(t, d, "conductor", "msg", "h2", "sent while it builds")
	if strings.Contains(prompt, "# Builder") || strings.Contains(prompt, "Brevity is for") {
		t.Fatalf("role text still in the user message:\n%s", prompt)
	}
	type hookList []struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	var s struct {
		Hooks struct {
			Post hookList `json:"PostToolUse"`
			Stop hookList `json:"Stop"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(settings), &s); err != nil || len(s.Hooks.Post) != 1 || len(s.Hooks.Post[0].Hooks) != 1 {
		t.Fatalf("no PostToolUse hook in --settings (%v): %q", err, settings)
	}
	// Run the hook exactly as Claude Code would: from elsewhere, through a shell.
	c := exec.Command("bash", "-c", s.Hooks.Post[0].Hooks[0].Command)
	c.Dir = t.TempDir()
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Run(); err != nil {
		t.Fatalf("hook command failed: %v\n%s", err, out.String())
	}
	must(t, "SWAIRM MSG conductor>h2", hookText(t, out.String()), 0)
	must(t, "sent while it builds", hookText(t, out.String()), 0)
	if strings.Contains(out.String(), "WRAP UP: test") {
		t.Fatalf("the hook repeats a message the card already carried:\n%s", out.String())
	}
	if len(s.Hooks.Stop) != 1 || len(s.Hooks.Stop[0].Hooks) != 1 {
		t.Fatalf("a builder must get the Stop hook: %q", settings)
	}
	// The Stop hook as Claude Code runs it: stdin JSON, from elsewhere. The fake ended BLOCKED, so it may stop.
	c = exec.Command("bash", "-c", s.Hooks.Stop[0].Hooks[0].Command)
	c.Dir, c.Stdin = t.TempDir(), strings.NewReader(`{"last_assistant_message":"BLOCKED h2: test"}`)
	out.Reset()
	c.Stdout, c.Stderr = &out, &out
	if err := c.Run(); err != nil || strings.TrimSpace(out.String()) != "" {
		t.Fatalf("stop hook command: %v\n%s", err, out.String())
	}

	// Another agent command: no hook, no rule.
	fake2 := filepath.Join(dir, "other-agent")
	write(t, fake2, strings.Replace(string(mustRead(t, fake)), argsFile, argsFile+"2", 1))
	os.Chmod(fake2, 0o755)
	d2 := newRepo(t, `{"agent": "`+fake2+`", "lanes": 1}`)
	sw(t, d2, "", "ticket", "new", "--id", "h3", "--title", "plain")
	sw(t, d2, "", "conduct", "--here", "--until-idle", "--for", "0.05")
	b, err = os.ReadFile(argsFile + "2")
	if err != nil {
		t.Fatalf("second agent never started: %v", err)
	}
	if strings.Contains(string(b), "--settings") || strings.Contains(string(b), "--append-system-prompt") ||
		strings.Contains(string(b), "instructions from the swarm that runs") {
		t.Fatalf("a non-Claude agent got the hook or Claude flags: %q", b)
	}
	if !strings.Contains(string(b), "# Builder: build one ticket") || !strings.Contains(string(b), "This is its card") {
		t.Fatalf("a non-Claude agent must get role and task as its prompt: %q", b)
	}
	if got := string(mustRead(t, fake2+".hook")); got != "" {
		t.Fatalf("an agent without the hook must keep its messages at the top of its commands, got SWAIRM_HOOK=%q", got)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// stopHook runs `swairm _hook stop` with stdin as Claude Code sends it; the reason when it blocks, "" when it lets
// the agent end.
func stopHook(t *testing.T, d, who, name, stdin string) string {
	t.Helper()
	var b bytes.Buffer
	if c := Run(&Env{Out: &b, In: strings.NewReader(stdin), Cwd: d}, []string{"_hook", "stop", who, name}); c != 0 {
		t.Fatalf("stop hook exit %d:\n%s", c, b.String())
	}
	if strings.TrimSpace(b.String()) == "" {
		return ""
	}
	var h struct{ Decision, Reason string }
	if err := json.Unmarshal(b.Bytes(), &h); err != nil || h.Decision != "block" {
		t.Fatalf("not a Stop block (%v):\n%s", err, b.String())
	}
	return h.Reason
}

// A builder that tries to end with its ticket still building is sent back to finish, at most maxStopBlocks times.
// It may end when the ticket is landed or submitted, after a WRAP UP, or with a BLOCKED or SKIPPED last line, read
// from the hook input or, failing that, the transcript.
func TestStopHookKeepsBuilderWorking(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "s1", "--title", "stopper")
	if out, c := sw(t, d, "", "start", "s1"); c != 0 {
		t.Fatalf("start: %s", out)
	}
	r, _ := openRepo(d)
	agent := func(name string, warned bool) {
		write(t, r.p("agents", name+".json"), fmt.Sprintf(`{"name":%q,"ticket":"s1","warned":%v}`, name, warned))
	}

	agent("builder-s1-1", false)
	gaps := `{"last_assistant_message":"Done.\n\nKnown gaps:\n- tests not run"}`
	must(t, "SWAIRM NOT FINISHED: s1 is still building", stopHook(t, d, "s1", "builder-s1-1", gaps), 0)
	must(t, "BLOCKED s1:", stopHook(t, d, "s1", "builder-s1-1", gaps), 0)
	if got := stopHook(t, d, "s1", "builder-s1-1", gaps); got != "" {
		t.Fatalf("past %d blocks the agent must be let go, got:\n%s", maxStopBlocks, got)
	}

	agent("builder-s1-2", false)
	for _, last := range []string{"BLOCKED s1: needs a backend change", "Saved.\n**BLOCKED** s1: no access", "SKIPPED s1: busy"} {
		in, _ := json.Marshal(map[string]string{"last_assistant_message": last})
		if got := stopHook(t, d, "s1", "builder-s1-2", string(in)); got != "" {
			t.Fatalf("last line %q must let it end, got:\n%s", last, got)
		}
	}
	// No last message in the input: the transcript's last assistant text counts.
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	write(t, tr, `{"type":"user","message":{"content":"go"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Working."}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"BLOCKED s1: owner must pick"},{"type":"tool_use"}]}}
`)
	if got := stopHook(t, d, "s1", "builder-s1-2", fmt.Sprintf(`{"transcript_path":%q}`, tr)); got != "" {
		t.Fatalf("BLOCKED in the transcript must let it end, got:\n%s", got)
	}
	if got := stopHook(t, d, "s1", "builder-s1-2", `not json`); got == "" {
		t.Fatal("unreadable input with the ticket building must still send it back")
	}

	agent("builder-s1-3", true)
	if got := stopHook(t, d, "s1", "builder-s1-3", gaps); got != "" {
		t.Fatalf("after WRAP UP the agent must end, got:\n%s", got)
	}

	agent("builder-s1-4", false)
	r.update("s1", func(tk *Ticket) error { tk.State = InReview; return nil })
	if got := stopHook(t, d, "s1", "builder-s1-4", gaps); got != "" {
		t.Fatalf("a submitted ticket must let it end, got:\n%s", got)
	}
	if got := stopHook(t, t.TempDir(), "s1", "builder-s1-4", gaps); got != "" {
		t.Fatalf("outside a repository the hook must let it end, got:\n%s", got)
	}
}
