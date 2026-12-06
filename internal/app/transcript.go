package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An agent's transcript for the board. It reads Claude Code's own session file
// (~/.claude/projects/<cwd>/<session>.jsonl: timestamps, the task prompt, thinking), found from the init line
// of the agent's stream log (agents/<name>.log), and falls back to that stream log when the session file is
// gone. The final result and cost come from the stream log.

type txItem struct {
	I       int             `json:"i"` // block number: never changes, so the page reads on from it and links to it
	TS      int64           `json:"ts,omitempty"`
	Kind    string          `json:"kind"` // prompt | user | text | thinking | tool | result
	Text    string          `json:"text,omitempty"`
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name,omitempty"`
	Summary string          `json:"summary,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	Error   bool            `json:"error,omitempty"`
	Images  int             `json:"images,omitempty"`
}

type txUsage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
}

type txResult struct {
	Text  string  `json:"text"`
	Error bool    `json:"error,omitempty"`
	Cost  float64 `json:"cost,omitempty"`
	Turns int     `json:"turns,omitempty"`
	MS    int     `json:"ms,omitempty"`
}

// txRun is a tool call the running agent waits on. A shell command comes in full, with what its processes use
// now: Procs is 0 when none was found (it just ended, or ps cannot run).
type txRun struct {
	ID      string `json:"id"`
	Tool    string `json:"tool"`
	What    string `json:"what,omitempty"`    // a command's description; any other tool's one-line summary
	Command string `json:"command,omitempty"` // a shell command, whole
	TS      int64  `json:"ts,omitempty"`      // when it was called
	Procs   int    `json:"procs,omitempty"`
	CPU     int    `json:"cpu,omitempty"` // percent of one core
	MB      int    `json:"mb,omitempty"`  // resident memory
	Net     int    `json:"net,omitempty"` // network in and out so far, KB (netTotal)
}

// txMsg is a message swairm delivered to the agent (from the owner, the board, swairm, another agent): the
// agent reads it in a command's output or after a step, so its session file has no turn of its own for it.
type txMsg struct {
	N      int    `json:"n"`
	TS     int64  `json:"ts"`
	From   string `json:"from"`
	To     string `json:"to"`
	Text   string `json:"text"`
	Unread bool   `json:"unread,omitempty"` // the agent runs and has not read it yet
}

type txLimited struct {
	Shown int    `json:"shown"`
	Of    int    `json:"of"`
	Bytes int    `json:"bytes"`
	File  string `json:"file"`
}

type transcript struct {
	Agent     Agent         `json:"agent"`
	Live      bool          `json:"live"`
	Tool      string        `json:"tool,omitempty"` // what it is doing now, while it runs
	Doing     string        `json:"doing,omitempty"`
	Running   []txRun       `json:"running,omitempty"` // the tool calls it waits on now, while it runs
	Session   string        `json:"session,omitempty"`
	Cwd       string        `json:"cwd,omitempty"`
	Model     string        `json:"model,omitempty"`
	Resume    string        `json:"resume,omitempty"` // the command that continues this session in a terminal
	Gone      bool          `json:"cwd_gone,omitempty"`
	File      string        `json:"file,omitempty"` // the file the items come from
	Items     []txItem      `json:"items"`
	Total     int           `json:"total"` // read on with after=total
	Usage     txUsage       `json:"usage"`
	Result    *txResult     `json:"result"`
	Limited   *txLimited    `json:"limited"`
	Msgs      []txMsg       `json:"msgs,omitempty"`       // every message sent to it, oldest first
	Checks    []txCheck     `json:"checks,omitempty"`     // its ticket's failed check runs while it ran, oldest first
	CheckLogs []checkLogRun `json:"check_logs,omitempty"` // every acceptance check, including live output
}

// txCheck is one failed run of the ticket's checks while the agent ran, shown at its time in the transcript with
// each failed check's command and the end of its output.
type txCheck struct {
	TS     int64         `json:"ts"`
	LogRun string        `json:"log_run,omitempty"`
	Commit string        `json:"commit,omitempty"`
	Failed []txCheckFail `json:"failed"`
}

type txCheckFail struct {
	ID   string  `json:"id"`
	Text string  `json:"text,omitempty"`
	Run  string  `json:"run,omitempty"`
	Exit int     `json:"exit"`
	Secs float64 `json:"secs"`
	Tail string  `json:"tail,omitempty"`
}

// Each item is clipped already, but an agent with thousands of steps still adds up. Past this many bytes only
// the newest items (and the task prompt) are sent, and the page points at the file.
const txMaxBytes = 4 << 20

var (
	agentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	notAlnum  = regexp.MustCompile(`[^A-Za-z0-9]`)
	reminders = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
)

// loadAgent reads an agent's record; the name comes from a URL, so it must be a plain file name.
func (r *Repo) loadAgent(name string) (Agent, error) {
	var a Agent
	if !agentName.MatchString(name) || strings.Contains(name, "..") {
		return a, os.ErrNotExist
	}
	err := readJSON(r.p("agents", name+".json"), &a)
	return a, err
}

// allAgents reads every agent record, oldest first.
func (r *Repo) allAgents() []Agent {
	var out []Agent
	for _, f := range listJSON(r.p("agents")) {
		var a Agent
		if readJSON(f, &a) == nil {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

func (a Agent) live() bool { return a.Ended.IsZero() && a.Pid > 0 && alive(a.Pid) }

// liveBuilder is a builder other than except whose process still runs on ticket id, "" when none does. A ticket
// with one is never reopened under it nor given a second builder (a hold's release while its paused builder still
// ran once put two, then three, builders in one worktree).
func (r *Repo) liveBuilder(id, except string) string {
	fs, _ := filepath.Glob(r.p("agents", "builder-"+id+"-*.json"))
	for _, f := range fs {
		var a Agent
		if readJSON(f, &a) == nil && a.Role == "builder" && a.Ticket == id && a.Name != except && a.live() {
			return a.Name
		}
	}
	return ""
}

// sessionFile is where Claude Code keeps the session started in cwd: ~/.claude/projects/<cwd with every
// character but letters and digits made "-">/<session>.jsonl.
func sessionFile(cwd, session string) string {
	home, _ := os.UserHomeDir()
	f := filepath.Join(home, ".claude", "projects", notAlnum.ReplaceAllString(cwd, "-"), session+".jsonl")
	if _, err := os.Stat(f); err == nil {
		return f
	}
	if m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", session+".jsonl")); len(m) > 0 {
		return m[0]
	}
	return ""
}

// transcript reads the agent's items from block number after on.
func (r *Repo) transcript(name string, after int, agentCmd string) (transcript, error) {
	a, err := r.loadAgent(name)
	if err != nil {
		return transcript{}, err
	}
	tr := transcript{Agent: a, Live: a.live(), Items: []txItem{}}
	if tr.Live {
		tr.Tool, tr.Doing, _, _, _ = doing(a.Log)
	}
	stream, _ := os.ReadFile(a.Log)
	tr.Session, tr.Cwd, tr.Model = streamInit(stream)
	for _, line := range bytes.Split(stream, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"type":"result"`)) {
			continue
		}
		var ev struct {
			Type, Result string
			Cost         float64 `json:"total_cost_usd"`
			Turns        int     `json:"num_turns"`
			MS           int     `json:"duration_ms"`
			IsError      bool    `json:"is_error"`
		}
		if json.Unmarshal(line, &ev) == nil && ev.Type == "result" {
			tr.Result = &txResult{Text: clip(strings.TrimSpace(ev.Result), 60000), Error: ev.IsError, Cost: ev.Cost, Turns: ev.Turns, MS: ev.MS}
		}
	}
	src, text := a.Log, stream
	if tr.Session != "" && tr.Cwd != "" {
		if _, err := os.Stat(tr.Cwd); err != nil {
			tr.Gone = true
		}
		if agentCmd == "" {
			agentCmd = "claude"
		}
		tr.Resume = "cd " + shellQuote(tr.Cwd) + " && " + filepath.Base(agentCmd) + " --resume " + tr.Session
		if f := sessionFile(tr.Cwd, tr.Session); f != "" {
			if b, err := os.ReadFile(f); err == nil {
				src, text = f, b
			}
		}
	}
	tr.File = src
	items, n, usage := parseItems(text)
	tr.Total, tr.Usage = n, usage
	if tr.Live {
		if tr.Running = pendingTools(items); len(tr.Running) == 0 {
			tr.Running = streamPending(stream)
		}
		runUsage(tr.Running, a.Pid, readCmdProcs())
	}
	shown := txTail(items)
	if len(shown) < len(items) {
		tr.Limited = &txLimited{Shown: len(shown), Of: len(items), Bytes: len(text), File: src}
	}
	for _, it := range shown {
		if it.I >= after {
			tr.Items = append(tr.Items, it)
		}
	}
	tr.Msgs = r.agentMsgs(a, tr.Live)
	tr.Checks = r.agentChecks(a)
	tr.CheckLogs = r.agentCheckLogs(a)
	return tr, nil
}

// streamInit is the session, its working directory and its model, from the first init line of an agent's stream
// log: where Claude Code keeps the session's own file.
func streamInit(stream []byte) (session, cwd, model string) {
	for len(stream) > 0 {
		line := stream
		if i := bytes.IndexByte(stream, '\n'); i >= 0 {
			line, stream = stream[:i], stream[i+1:]
		} else {
			stream = nil
		}
		if !bytes.Contains(line, []byte(`"type":"system"`)) {
			continue
		}
		var ev struct {
			Type, Subtype, Cwd, Model string
			Session                   string `json:"session_id"`
		}
		if json.Unmarshal(line, &ev) == nil && ev.Type == "system" && ev.Subtype == "init" {
			return ev.Session, ev.Cwd, ev.Model
		}
	}
	return "", "", ""
}

// agentImage is image n (from 0) in the result of the agent's tool call id: its bytes and their type. The page
// names it by the call, not by a block number, as the call's id is the same in the session file and in the stream
// log, so both are looked in. Only PNG, JPEG, GIF and WebP are served, told from the bytes and not from what the
// file claims: anything a browser could run as a page must never come from the board's own address.
func (r *Repo) agentImage(name, id string, n int) (string, []byte, bool) {
	a, err := r.loadAgent(name)
	if err != nil || id == "" || n < 0 {
		return "", nil, false
	}
	stream, _ := os.ReadFile(a.Log)
	texts := [][]byte{stream}
	if session, cwd, _ := streamInit(stream); session != "" && cwd != "" {
		if f := sessionFile(cwd, session); f != "" {
			if b, err := os.ReadFile(f); err == nil {
				texts = [][]byte{b, stream}
			}
		}
	}
	for _, text := range texts {
		img := resultImage(text, id, n)
		if img == nil {
			continue
		}
		switch typ := http.DetectContentType(img); typ {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			return typ, img, true
		}
		return "", nil, false
	}
	return "", nil, false
}

// resultImage is image n (from 0) in the tool result for call id in a session file or stream log, counted as
// resultText counts them; nil when the result is not there or has no such image.
func resultImage(text []byte, id string, n int) []byte {
	for _, line := range bytes.Split(text, []byte("\n")) {
		if !bytes.Contains(line, []byte(id)) || !bytes.Contains(line, []byte(`"image"`)) {
			continue
		}
		var j struct {
			Message struct {
				Content []struct {
					Type    string          `json:"type"`
					UseID   string          `json:"tool_use_id"`
					Content json.RawMessage `json:"content"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &j) != nil {
			continue
		}
		for _, b := range j.Message.Content {
			if b.Type != "tool_result" || b.UseID != id {
				continue
			}
			var parts []struct {
				Type   string `json:"type"`
				Source struct {
					Type string `json:"type"`
					Data string `json:"data"`
				} `json:"source"`
			}
			json.Unmarshal(b.Content, &parts)
			k := 0
			for _, p := range parts {
				if p.Type != "image" {
					continue
				}
				if k == n {
					if img, err := base64.StdEncoding.DecodeString(p.Source.Data); err == nil && p.Source.Type == "base64" && len(img) > 0 {
						return img
					}
					return nil
				}
				k++
			}
		}
	}
	return nil
}

// agentChecks are the failed runs of the agent's ticket's checks from when it started until a minute after it
// ended (a run it started can finish after it).
func (r *Repo) agentChecks(a Agent) []txCheck {
	if a.Ticket == "" {
		return nil
	}
	t, err := r.load(a.Ticket)
	if err != nil {
		return nil
	}
	acc := map[string]Check{}
	for _, c := range t.Accept {
		acc[c.ID] = c
	}
	var out []txCheck
	for _, run := range t.CheckFails {
		if run.At.Before(a.Started) || !a.Ended.IsZero() && run.At.After(a.Ended.Add(time.Minute)) {
			continue
		}
		c := txCheck{TS: run.At.UnixMilli(), Commit: run.Commit}
		if len(run.Failed) > 0 {
			c.LogRun = filepath.Base(filepath.Dir(run.Failed[0].Log))
		}
		for _, f := range run.Failed {
			c.Failed = append(c.Failed, txCheckFail{ID: f.ID, Text: acc[f.ID].Text, Run: acc[f.ID].Run, Exit: f.Exit, Secs: f.Secs, Tail: f.Tail})
		}
		out = append(out, c)
	}
	return out
}

// agentMsgs are the messages sent to the agent's identity while it ran: its ticket for a builder, its role for the
// others. A builder also gets those sent to its ticket since the ticket's last builder ended, as they wait for it.
func (r *Repo) agentMsgs(a Agent, live bool) []txMsg {
	who, from := a.Role, a.Started
	if a.Role == "builder" && a.Ticket != "" {
		who, from = a.Ticket, time.Time{}
		fs, _ := filepath.Glob(r.p("agents", "builder-"+a.Ticket+"-*.json")) // only this ticket's builders
		for _, f := range fs {
			var o Agent
			if readJSON(f, &o) == nil && o.Ticket == a.Ticket && o.Name != a.Name && !o.Ended.IsZero() && !o.Ended.After(a.Started) && o.Ended.After(from) {
				from = o.Ended
			}
		}
	}
	seen := r.seen(who)
	var out []txMsg
	for _, m := range r.msgsAfter(0) {
		if !forMe(m, who) || m.At.Before(from) || !a.Ended.IsZero() && m.At.After(a.Ended) {
			continue
		}
		out = append(out, txMsg{N: m.N, TS: m.At.UnixMilli(), From: m.From, To: m.To, Text: clip(m.Text, 20000), Unread: live && m.N > seen})
	}
	return out
}

func stripReminders(t string) string { return strings.TrimSpace(reminders.ReplaceAllString(t, "")) }

// parseItems: the simplified transcript (prompt, text, thinking, tool calls and their results) of a session
// file or stream log, the number of content blocks in it, and the tokens it used. Subagents' lines in a stream
// log are left out, as the session file keeps them in files of their own.
func parseItems(text []byte) ([]txItem, int, txUsage) {
	type block struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
		UseID    string          `json:"tool_use_id"`
		Content  json.RawMessage `json:"content"`
		IsError  bool            `json:"is_error"`
	}
	var items []txItem
	var usage txUsage
	counted := map[string]bool{}
	n, prompts := 0, 0
	for _, line := range bytes.Split(text, []byte("\n")) {
		var j struct {
			Type      string  `json:"type"`
			Timestamp string  `json:"timestamp"`
			Parent    *string `json:"parent_tool_use_id"`
			Sidechain bool    `json:"isSidechain"`
			Message   struct {
				ID      string          `json:"id"`
				Content json.RawMessage `json:"content"`
				Usage   struct {
					In     int `json:"input_tokens"`
					Out    int `json:"output_tokens"`
					Read   int `json:"cache_read_input_tokens"`
					Create int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if len(line) == 0 || json.Unmarshal(line, &j) != nil || (j.Type != "user" && j.Type != "assistant") {
			continue
		}
		if (j.Parent != nil && *j.Parent != "") || j.Sidechain {
			continue
		}
		if j.Type == "assistant" && (j.Message.ID == "" || !counted[j.Message.ID]) { // a message's usage repeats on each of its blocks
			counted[j.Message.ID] = true
			u := j.Message.Usage
			usage.Input += u.In
			usage.Output += u.Out
			usage.CacheRead += u.Read
			usage.CacheWrite += u.Create
		}
		var ts int64
		if t, err := time.Parse(time.RFC3339Nano, j.Timestamp); err == nil {
			ts = t.UnixMilli()
		}
		var blocks []block
		var s string
		if json.Unmarshal(j.Message.Content, &s) == nil {
			blocks = []block{{Type: "text", Text: s}}
		} else {
			json.Unmarshal(j.Message.Content, &blocks)
		}
		for _, b := range blocks {
			idx := n
			n++
			var it *txItem
			switch b.Type {
			case "text":
				if j.Type == "user" {
					prompts++
					if t := stripReminders(b.Text); t != "" {
						kind := "user"
						if prompts == 1 {
							kind = "prompt"
						}
						it = &txItem{Kind: kind, Text: clip(t, 60000)}
					}
				} else if strings.TrimSpace(b.Text) != "" {
					it = &txItem{Kind: "text", Text: clip(b.Text, 60000)}
				}
			case "thinking":
				if strings.TrimSpace(b.Thinking) != "" {
					it = &txItem{Kind: "thinking", Text: clip(b.Thinking, 30000)}
				}
			case "tool_use":
				it = &txItem{Kind: "tool", ID: b.ID, Name: b.Name, Summary: toolSummary(b.Name, b.Input), Input: clipObj(b.Input)}
			case "tool_result":
				out, images := resultText(b.Content)
				it = &txItem{Kind: "result", ID: b.UseID, Error: b.IsError, Text: clip(stripReminders(out), 20000), Images: images}
			}
			if it != nil {
				it.I, it.TS = idx, ts
				items = append(items, *it)
			}
		}
	}
	return items, n, usage
}

// pendingTools are the tool calls in the agent's latest turn that have no result yet: the ones it waits on.
// Only calls after its last message count, so a call cut off in an earlier session never shows as running.
func pendingTools(items []txItem) []txRun {
	done := map[string]bool{}
	from := 0
	for i, it := range items {
		switch it.Kind {
		case "result":
			done[it.ID] = true
		case "text", "user", "prompt":
			from = i + 1
		}
	}
	var out []txRun
	for _, it := range items[from:] {
		if it.Kind != "tool" || done[it.ID] {
			continue
		}
		run := txRun{ID: it.ID, Tool: it.Name, What: it.Summary, TS: it.TS}
		var in struct{ Command, Description string }
		if json.Unmarshal(it.Input, &in) == nil && in.Command != "" {
			run.Command, run.What = in.Command, in.Description
		}
		out = append(out, run)
	}
	return out
}

// streamPending are the calls pending in the tail of the agent's stream log. Claude Code writes a tool call to
// the session file a few seconds after it starts, while the stream log has it at once: without this the board
// shows the bare one-line "doing" until the session file catches up. Only the tail is read, as each poll does
// this while the agent thinks; a call started before the tail would show as the bare line, as before.
func streamPending(stream []byte) []txRun {
	const tail = 512 << 10
	if len(stream) > tail {
		stream = stream[len(stream)-tail:]
		if i := bytes.IndexByte(stream, '\n'); i >= 0 {
			stream = stream[i+1:]
		}
	}
	items, _, _ := parseItems(stream)
	return pendingTools(items)
}

// cmdProcs is a ps snapshot with each process's command line, whitespace collapsed.
type cmdProcs struct {
	*procTable
	cmd map[int]string
}

func readCmdProcs() *cmdProcs {
	b, err := exec.Command("ps", "-A", "-ww", "-o", psCols+",command=").Output()
	if err != nil {
		return nil
	}
	p := parseCmdProcs(string(b))
	measure(p.procTable, time.Now())
	return p
}

// parseCmdProcs reads ps lines of pid, ppid, pgid, CPU, resident KB, the CPU and elapsed times where ps printed
// them, and the command line. ps prints a newline
// inside an argument escaped, so each process is one line.
func parseCmdProcs(out string) *cmdProcs {
	p := &cmdProcs{procTable: parseProcs(out), cmd: map[int]string{}}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 6 {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			at := 5
			if _, timed := p.time[pid]; timed {
				at = 7
			}
			if len(f) > at {
				p.cmd[pid] = strings.Join(f[at:], " ")
			}
		}
	}
	return p
}

// runUsage fills in what each running shell command uses: the agent's descendant whose command line holds the
// command (Claude Code runs it as eval '<command>', each ' written '"'"'), nearest the agent first, with
// everything under it.
func runUsage(runs []txRun, agent int, p *cmdProcs) {
	if p == nil || agent <= 1 {
		return
	}
	var under []int // the agent's descendants, nearest first
	for q := []int{agent}; len(q) > 0; q = q[1:] {
		for _, k := range p.kids[q[0]] {
			under = append(under, k)
			q = append(q, k)
		}
	}
	for i := range runs {
		first, _, _ := strings.Cut(runs[i].Command, "\n")
		key := strings.Join(strings.Fields(strings.ReplaceAll(first, "'", `'"'"'`)), " ")
		if key == "" {
			continue
		}
		key = "eval '" + oneLine(key, 120)
		key = strings.TrimSuffix(key, "…")
		for _, pid := range under {
			if strings.Contains(p.cmd[pid], key) {
				cpu, kb, _, n, _ := p.tree(map[int]bool{}, pid)
				runs[i].Procs, runs[i].CPU, runs[i].MB = n, int(cpu+.5), int(kb/1024+.5)
				runs[i].Net, _ = p.netTotal("cmd:"+strconv.Itoa(pid), pid)
				break
			}
		}
	}
}

// txTail keeps the newest items that fit in txMaxBytes, and the task prompt.
func txTail(items []txItem) []txItem {
	size, from := 0, len(items)
	for from > 0 {
		b, _ := json.Marshal(items[from-1])
		if size+len(b) > txMaxBytes && from < len(items) {
			break
		}
		size += len(b)
		from--
	}
	if from == 0 {
		return items
	}
	for _, it := range items[:from] {
		if it.Kind == "prompt" {
			return append([]txItem{it}, items[from:]...)
		}
	}
	return items[from:]
}

// clipObj clips every string in a tool's input.
func clipObj(in json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(in, &v) != nil {
		return in
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			return clip(t, 20000)
		case map[string]any:
			for k, e := range t {
				t[k] = walk(e)
			}
		case []any:
			for i, e := range t {
				t[i] = walk(e)
			}
		}
		return x
	}
	b, _ := json.Marshal(walk(v))
	return b
}

// toolSummary is the one line that says what a tool call does.
func toolSummary(name string, in json.RawMessage) string {
	var m map[string]any
	json.Unmarshal(in, &m)
	s := func(k string) string { v, _ := m[k].(string); return v }
	var t string
	switch name {
	case "Bash":
		if t = s("description"); t == "" {
			t = s("command")
		}
	case "Read", "Write", "Edit", "MultiEdit", "NotebookEdit":
		t = s("file_path") + s("notebook_path")
	case "Grep", "Glob":
		t = s("pattern")
		if p := s("path"); p != "" {
			t += "  in " + p
		}
	case "Agent", "Task":
		t = s("description")
	case "WebFetch":
		t = s("url")
	case "WebSearch":
		t = s("query")
	}
	if t == "" {
		return name
	}
	return oneLine(t, 300)
}

// resultText: a tool result is a string or a list of blocks; text is kept, images are counted (the page asks for
// each by its place, see agentImage).
func resultText(c json.RawMessage) (string, int) {
	var s string
	if json.Unmarshal(c, &s) == nil {
		return s, 0
	}
	var bs []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(c, &bs)
	var parts []string
	images := 0
	for _, b := range bs {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			images++
		}
	}
	return strings.Join(parts, "\n"), images
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 { // do not split a UTF-8 character
		cut--
	}
	return s[:cut] + "\n… (" + strconv.Itoa(len(s)-cut) + " more characters)"
}

// oneLine is s on one line, cut to about n bytes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// doing is what a running agent is doing now: its latest tool call (tool and summary) or message, read from the
// end of its stream log; at is when the log last grew, since when that call or message began (the board counts a
// step's time from it: the log also grows while a call runs, so at alone restarts the count).
func doing(log string) (tool, what, cmd string, at, since time.Time) {
	f, err := os.Open(log)
	if err != nil {
		return "", "", "", at, since
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "", "", at, since
	}
	at = fi.ModTime()
	off := max(0, fi.Size()-96<<10)
	b, _ := io.ReadAll(io.NewSectionReader(f, off, fi.Size()-off))
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	items, _, _ := parseItems(b)
	for i := len(items) - 1; i >= 0; i-- {
		switch it := items[i]; it.Kind {
		case "tool":
			if it.Name == "Bash" {
				var in struct {
					Command string `json:"command"`
				}
				json.Unmarshal(it.Input, &in)
				if strings.Contains(in.Command, "swairm") {
					cmd = clip(in.Command, 2000)
				}
			}
			return it.Name, it.Summary, cmd, at, stepSince(log, "tool "+it.ID+" "+it.Name+" "+it.Summary, it.TS, at)
		case "text":
			what = oneLine(it.Text, 240)
			return "", what, "", at, stepSince(log, "text "+what, it.TS, at)
		}
	}
	return "", "starting", "", at, stepSince(log, "starting", 0, at)
}

// stepSeen remembers, for each agent log, its latest step and when this process first saw it: a builder's stream log
// carries no times, and the item numbers shift as the window read from its end moves.
var stepSeen = struct {
	sync.Mutex
	m map[string]seenStep
}{m: map[string]seenStep{}}

type seenStep struct {
	key string
	at  time.Time
}

// stepSince is when the step named key began: its own time when the log has one, else when it was first seen as the
// log's latest step (the log's last write then, the closest the log gives).
func stepSince(log, key string, ts int64, grew time.Time) time.Time {
	if ts > 0 {
		return time.UnixMilli(ts)
	}
	stepSeen.Lock()
	defer stepSeen.Unlock()
	if s, ok := stepSeen.m[log]; ok && s.key == key {
		return s.at
	}
	stepSeen.m[log] = seenStep{key, grew}
	return grew
}
