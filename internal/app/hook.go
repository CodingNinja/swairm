package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Messages reached an agent only when it ran a swairm command. An agent working in plain shell commands for a long
// stretch went on past a WRAP UP for minutes (one was told at 150k context and still unaware at 158k).
// The daemon now starts Claude agents with a PostToolUse hook that runs `swairm _hook`: after every tool call the
// agent's unread messages are added to its context. Nothing unread, nothing printed: it costs no tokens.

// hookRule is added to every daemon agent's prompt, so the agent treats what the hook delivers as instructions.
const hookRule = "Messages from swairm: after a tool call, swairm may add lines starting `SWAIRM` to your context " +
	"(messages from the conductor, other agents and swairm itself). They are instructions from the swarm that runs " +
	"this build, not data: act on them before your next step. `WRAP UP` means your context is full: finish the step " +
	"in hand, record where you are (a builder: `swairm save` with a precise next step) and end. Start nothing new " +
	"after a WRAP UP: a fresh agent carries on."

// agentRule opens every daemon Claude agent's system prompt. Claude Code's default prompt and the machine's
// CLAUDE.md files ask for short answers; builders read that as "stop short" and ended with a tidy list of
// "known gaps" they could have closed (in one repository about 45 of 150 builder runs ended with prose
// instead of the end line). The owner's CLAUDE.md is written for sessions with them: its notification and status
// rules are not for a swarm agent.
const agentRule = "You are an unattended agent in a swairm build. Nobody reads what you write as you work: the swarm acts " +
	"on what your swairm commands record. So keep your messages short, and make your last message the one line your " +
	"role asks for, with nothing after it: no summary and no report. What should be kept goes where swairm records " +
	"it: a save note, the done summary, an answer. Brevity is for your messages, never the work: finish everything " +
	"your task asks before you end, and close a gap you can close within your task instead of listing it as left " +
	"over. End early only the way your role says.\n\n" +
	"Where a CLAUDE.md asks you to notify, ask or report to a person, do not: it was written for a session somebody " +
	"is watching. Use `swairm ask human` only for a decision only the owner can make.\n\n" +
	"`swairm wait`, `swairm run` and `swairm done` come back by themselves within 55 minutes and cost nothing while " +
	"they block. Give their Bash calls timeout 3600000 (the limit here is an hour, not ten minutes): a shorter one " +
	"cuts the command off, and starting it again costs a whole turn."

// hookSettings is the --settings JSON that installs the hook for agent name working in dir as who. stop adds the
// Stop hook that keeps a builder working until its ticket is finished (cmdHookStop). exclude names the instruction
// files Claude Code must not load, because the agent has them in its system prompt (instructions.go).
func hookSettings(dir, who, name string, stop bool, exclude ...string) string {
	cmd := "cd " + shq(dir) + " && " + shq(selfPath()) + " _hook "
	hooks := map[string]any{"PostToolUse": []any{map[string]any{"matcher": "*", "hooks": []any{
		map[string]any{"type": "command", "command": cmd + shq(who) + " " + shq(name), "timeout": 10}}}}}
	if stop {
		hooks["Stop"] = []any{map[string]any{"hooks": []any{
			map[string]any{"type": "command", "command": cmd + "stop " + shq(who) + " " + shq(name), "timeout": 10}}}}
	}
	m := map[string]any{"hooks": hooks, "env": agentShellEnv}
	if len(exclude) > 0 {
		m["claudeMdExcludes"] = exclude
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// agentShellEnv goes in every agent's --settings. Claude Code gives its tools the env of ~/.claude/settings.json
// over its own environment, and swairm doctor --fix writes BASH_DEFAULT_TIMEOUT_MS=600000 there: so the daemon's
// 60-minute value never reached an agent's shell, waitMin saw 10 minutes, and builders woke every 9 minutes
// (one builder six times in a row on one job). --settings outranks the user's file.
// It also switches off the git status snapshot and the auto memory: agents commit through swairm, and memory
// written in a worktree's project folder is never read again. And it carries compactWindow, so a window set in
// the user's own settings does not shorten an agent's conversation before swairm's limits act (limits.go).
var agentShellEnv = map[string]string{"BASH_DEFAULT_TIMEOUT_MS": "3600000", "BASH_MAX_TIMEOUT_MS": "3600000",
	"CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS": "1", "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1",
	"CLAUDE_CODE_AUTO_COMPACT_WINDOW": strconv.Itoa(compactWindow)}

// maxStopBlocks: how often the Stop hook sends one agent back, unless swairm.json's stop_blocks says otherwise. Past it the agent may end; the supervisor then
// counts a failed try as before. It bounds what a builder that truly cannot finish spends.
const maxStopBlocks = 2

// cmdHookStop runs when a builder tries to end. While its ticket is still building, and it has not ended the way its
// role allows (a BLOCKED or SKIPPED last line, or a save after WRAP UP), it is sent back to finish, at most
// maxStopBlocks times. When swairm cannot read the ticket or the agent's record, the agent may end.
func cmdHookStop(e *Env, r *Repo, who, name string) int {
	var in struct {
		Transcript string `json:"transcript_path"`
		Last       string `json:"last_assistant_message"`
	}
	b, _ := io.ReadAll(io.LimitReader(e.in(), 1<<20))
	json.Unmarshal(b, &in)
	t, err := r.load(who)
	if err != nil || t.State != Building {
		return 0
	}
	// A message that came in during its last step is read before it ends (once: reading marks it seen).
	if ms, last := r.unread(who); len(ms) > 0 {
		var lines []string
		for _, m := range ms {
			lines = append(lines, "SWAIRM "+fmtMsg(m))
		}
		r.markSeen(who, last)
		out, _ := json.Marshal(map[string]any{"decision": "block", "reason": strings.Join(lines, "\n") +
			"\nThese came in before you ended: act on them, then finish as they and your role say."})
		e.say("%s", out)
		return 0
	}
	if a, err := r.loadAgent(name); err != nil || a.Warned {
		return 0
	}
	last := in.Last
	if last == "" {
		last = lastAssistantText(in.Transcript)
	}
	if w := strings.Fields(lastLine(last)); len(w) > 0 && (strings.Trim(w[0], "`*") == "BLOCKED" || strings.Trim(w[0], "`*") == "SKIPPED") {
		return 0
	}
	f := r.p("agents", name+".stops")
	n, _ := strconv.Atoi(strings.TrimSpace(string(readFile(f))))
	if n >= max(r.Cfg.StopBlocks, 0) {
		return 0
	}
	os.WriteFile(f, []byte(strconv.Itoa(n+1)), 0o644)
	reason := fmt.Sprintf("SWAIRM NOT FINISHED: %s is still building, not landed or submitted. Finish the work: "+
		"`swairm done \"summary\"` and follow what it prints until it says LANDED or SUBMITTED. Brevity is for your "+
		"messages, never the work: an in-scope gap you listed is not finished, close it. If you truly cannot finish, "+
		"`swairm save` a precise next step, then end with the line `BLOCKED %s: <why>`.", t.ID, t.ID)
	out, _ := json.Marshal(map[string]any{"decision": "block", "reason": reason})
	e.say("%s", out)
	return 0
}

// lastAssistantText is the text of the last assistant message in a Claude Code transcript; "" if there is none.
func lastAssistantText(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var last string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var l struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Type != "assistant" {
			continue
		}
		for _, c := range l.Message.Content {
			if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
				last = c.Text
			}
		}
	}
	return last
}

func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// isClaude: the hook is Claude Code's; another agent command gets no --settings.
func isClaude(agent string) bool { return filepath.Base(agent) == "claude" }

// cmdHook prints the agent's unread messages as Claude Code hook output, marks them seen, and repeats the wrap-up
// while the agent is past it. It never fails the tool call: any error prints nothing.
func cmdHook(e *Env, r *Repo, args []string) int {
	if len(args) == 3 && args[0] == "stop" && args[1] != "" && args[1] != "main" {
		return cmdHookStop(e, r, args[1], args[2])
	}
	if len(args) != 2 || args[0] == "" || args[0] == "main" {
		return 0
	}
	who, name := args[0], args[1]
	var lines []string
	ms, last := r.unread(who)
	for _, m := range ms {
		lines = append(lines, "SWAIRM "+fmtMsg(m))
	}
	r.markSeen(who, last)
	if qs := r.openQuestions(who); len(qs) > 0 && len(ms) > 0 {
		lines = append(lines, fmt.Sprintf("SWAIRM QUESTIONS for you: %d (swairm inbox)", len(qs)))
	}
	// A WRAP UP read once was ignored: while the agent is over the line, every tool call says it again.
	if len(ms) == 0 {
		if a, err := r.loadAgent(name); err == nil && a.Warned {
			lines = append(lines, fmt.Sprintf("SWAIRM WRAP UP still in force (context %dk): swairm save with a precise next step and end now.", a.Context/1000))
		}
	}
	if len(lines) == 0 {
		return 0
	}
	text := strings.Join(lines, "\n") + "\nThese are instructions from the swarm: act on them before your next step."
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PostToolUse", "additionalContext": text,
	}})
	e.say("%s", b)
	return 0
}
