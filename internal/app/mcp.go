package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// An MCP server (streamable HTTP, JSON replies, no sessions) on its own local port, so a remote agent such as
// Claude Duet can command this machine's projects. It answers nobody until `swairm mcp` writes its token; the token
// is in the address (/mcp/<token>) or a Bearer header. Its own port, not the board's: a tunnel to it exposes only
// this, never the board's API (decision 0072). A Claude session on this machine speaks to the same tools over stdio
// (mcpstdio.go, decision 0093).

// mcpVersions: the protocol versions it speaks; a client asking for another gets the newest.
var mcpVersions = []string{"2025-03-26", "2025-06-18", "2025-11-25"}

// mcpTimeout ends a command that hangs; the owner's commands return in seconds.
var mcpTimeout = 2 * time.Minute

// mcpCommands: what a remote agent may run, the owner's commands and the role cards. Not the builder's own (start,
// save, done, ask, wait, inbox), the machine's (daemon, install, board) or a config change; run only in the two
// forms mcpRunAllowed names (decision 0075).
var mcpCommands = []string{"status", "ticket", "tickets", "epic", "epics", "focus", "schedule", "review", "msg", "answer",
	"confirm", "followup", "jobs", "activity", "tokens", "gate", "doctor", "conduct", "config", "role", "help", "version"}

// mcpRunAllowed: the only forms of run a remote agent may use, on a job that already exists, never a new command;
// in plain words for the refusals and the tool's description.
const mcpRunAllowed = "run only as run --now NAME (start a queued job now) or run --stop NAME (stop a job), NAME a job from jobs"

// mcpImageMax: the largest picture the image tool returns, so its base64 stays within the 5 MB a model takes per
// image. Not a setting: the model's limit sets it.
const mcpImageMax = 3_750_000

// mcpImageExts: the files the image tool lists and returns; nothing else in a project leaves through it.
var mcpImageExts = []string{".png", ".jpg", ".jpeg", ".gif", ".webp"}

// mcpImagePage, mcpImagePageMax: how many images one list shows unless limit says otherwise, and the most it shows.
const mcpImagePage, mcpImagePageMax = 40, 200

// mcpImageArgs: the image tool's arguments besides project. Path names one image (or a folder, as dir); the rest
// narrow and page the list.
type mcpImageArgs struct {
	Path   string  `json:"path"`
	Query  string  `json:"query"`
	Dir    string  `json:"dir"`
	Limit  mcpUint `json:"limit"`
	Offset mcpUint `json:"offset"`
}

// mcpUint: a count a client may send as a number or a string of digits; anything else, or below 0, reads as 0.
type mcpUint int

func (n *mcpUint) UnmarshalJSON(b []byte) error {
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		var s string
		if json.Unmarshal(b, &s) != nil {
			return nil
		}
		fmt.Sscan(s, &v)
	}
	*n = mcpUint(max(0, int(v)))
	return nil
}

func mcpTokenFile() string { return filepath.Join(machineHome(), "mcp-token") }
func mcpToken() string     { return strings.TrimSpace(readFile(mcpTokenFile())) }

// mcpPortFor: two above the board's (the dev daemon's board takes the one above); 0 stays 0 for tests.
func mcpPortFor(board int) int {
	if board == 0 {
		return 0
	}
	return board + 2
}

// cmdMCP prints the MCP address, making its token on first use; --new replaces the token, off removes it.
func cmdMCP(e *Env, args []string) int {
	f := mcpTokenFile()
	switch {
	case len(args) == 1 && args[0] == "off":
		os.Remove(f)
		e.say("MCP OFF: it answers nobody. swairm mcp turns it on at a new address.")
		return 0
	case len(args) == 1 && args[0] == "--stdio":
		return serveMCPStdio(e.in(), e.Out)
	case len(args) == 1 && args[0] == "--new":
		os.Remove(f)
	case len(args) > 0:
		e.say("usage: swairm mcp [--new | off | --stdio]")
		return 2
	}
	tok := mcpToken()
	if tok == "" {
		b := make([]byte, 32)
		rand.Read(b)
		tok = hex.EncodeToString(b)
		os.MkdirAll(machineHome(), 0o755)
		if err := os.WriteFile(f, []byte(tok+"\n"), 0o600); err != nil {
			return e.fail(err)
		}
	}
	ensureDaemon()
	port := mcpPortFor(boardPort())
	var info daemonInfo
	if readJSON(daemonFile(), &info) == nil && info.MCPPort != 0 {
		port = info.MCPPort
	}
	e.say("MCP http://127.0.0.1:%d/mcp/%s\nThis machine only: a remote agent needs a public HTTPS address for this port (a tunnel). The address is the key: whoever has it runs the owner's swairm commands. swairm mcp --new replaces it, swairm mcp off ends it.", port, tok)
	return 0
}

// listenMCP serves MCP for the daemon, two ports above the board's; nil when that port is taken.
func listenMCP(e *Env, info *daemonInfo) *http.Server {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", mcpPortFor(info.Port)))
	if err != nil {
		e.say("%s MCP not served: %v", time.Now().Format(time.RFC3339), err)
		return nil
	}
	srv := &http.Server{Handler: mcpHandler(), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	info.MCPPort = ln.Addr().(*net.TCPAddr).Port
	return srv
}

func mcpHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp/{token}", func(w http.ResponseWriter, req *http.Request) {
		serveMCP(w, req, req.PathValue("token"))
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, req *http.Request) {
		serveMCP(w, req, strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
	})
	return mux
}

// mcpMessage is one JSON-RPC message from a client; without an ID it is a notification, which gets no reply.
type mcpMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func serveMCP(w http.ResponseWriter, req *http.Request, given string) {
	want := mcpToken()
	if want == "" || subtle.ConstantTimeCompare([]byte(given), []byte(want)) != 1 {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodPost { // no event stream: every reply is the POST's own
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var in mcpMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in); err != nil {
		mcpReply(w, nil, nil, &mcpError{-32700, "one JSON-RPC message per request"})
		return
	}
	if len(in.ID) == 0 { // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, rerr := mcpCall(req.Context(), mcpHTTP, in.Method, in.Params)
	mcpReply(w, in.ID, res, rerr)
}

func mcpReply(w http.ResponseWriter, id json.RawMessage, res any, rerr *mcpError) {
	w.Header().Set("Content-Type", "application/json")
	mcpWrite(w, id, res, rerr)
}

// mcpWrite writes one JSON-RPC reply as one line.
func mcpWrite(w io.Writer, id json.RawMessage, res any, rerr *mcpError) {
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		out["error"] = rerr
	} else {
		out["result"] = res
	}
	json.NewEncoder(w).Encode(out)
}

var mcpTools = []map[string]any{
	{
		"name":        "projects",
		"description": "The swairm projects on this machine: each one's name, builder lanes, ticket counts and open questions.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name": "swairm",
		"description": "Run one swairm command in a project as its owner, and get its output. args is the command line after " +
			`"swairm", one word per item: ["status"], ["ticket","list"], ["ticket","show","m1-02"], ["ticket","new","--title","Add login"], ` +
			`["answer","3","yes"], ["review","m1-02","accept"], ["conduct","on","--lanes","2"], ["conduct","off"]. ["help"] lists every command. ` +
			`To plan: ["role","planner"] says how, then ["ticket","import","-"] with the plan's JSON as input imports it in one call ` +
			`(["ticket","schema"] gives every key; ["ticket","new","-"] takes one ticket the same way). ` +
			"Allowed: " + strings.Join(mcpCommands, ", ") + " (config only reads); " + mcpRunAllowed + `: ["run","--now","NAME"], ["run","--stop","NAME"].`,
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": map[string]any{"type": "string", "description": "the project's name, from projects; may be left out when there is one"},
				"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"input":   map[string]any{"type": "string", "description": "the command's stdin, such as the JSON for ticket import -"},
			},
			"required": []string{"args"},
		},
	},
	{
		"name": "image",
		"description": "Pictures in a project, such as the screenshots its agents and tests saved. Without path: the newest " +
			"images in the project's checkout and its worktrees. With path, as listed: that image, to look at. " +
			"To find older ones, narrow the list with query (words all in the path) or dir (a folder, also as path), " +
			fmt.Sprintf("and page with offset and limit (default %d, at most %d).", mcpImagePage, mcpImagePageMax),
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": map[string]any{"type": "string", "description": "the project's name, from projects; may be left out when there is one"},
				"path":    map[string]any{"type": "string", "description": "an image's path from the list, relative to the project; a folder lists its images"},
				"query":   map[string]any{"type": "string", "description": "list only paths holding every word, case ignored"},
				"dir":     map[string]any{"type": "string", "description": "list only images under this folder, relative to the project"},
				"limit":   map[string]any{"type": "integer", "description": fmt.Sprintf("how many to list, default %d, at most %d", mcpImagePage, mcpImagePageMax)},
				"offset":  map[string]any{"type": "integer", "description": "skip this many of the list, to see the next page"},
			},
		},
		"annotations": map[string]any{"readOnlyHint": true},
	},
}

func mcpCall(ctx context.Context, via mcpVia, method string, params json.RawMessage) (any, *mcpError) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(params, &p)
		v := mcpVersions[len(mcpVersions)-1]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "swairm", "version": Version},
			"instructions": "swairm builds each project with a swarm of agents working tickets. projects lists them; " +
				`swairm runs the owner's commands in one: ["status"] first, then tickets, answers to the agents' questions, reviews and lanes.`,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": via.tools()}, nil
	case "tools/call":
		var p struct {
			Name      string `json:"name"`
			Arguments struct {
				Project string   `json:"project"`
				Args    []string `json:"args"`
				Input   string   `json:"input"`
				mcpImageArgs
			} `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &mcpError{-32602, err.Error()}
		}
		var out string
		var failed bool
		var content map[string]string // the reply when it is not out's text
		switch {
		case p.Name == "projects":
			if via == mcpStdio {
				dropCaches()
			}
			_, names, _ := repoByName("")
			b, _ := json.Marshal(projects(names))
			out = string(b)
		case p.Name == "swairm":
			out, failed = mcpRun(ctx, via, p.Arguments.Project, p.Arguments.Args, p.Arguments.Input)
		case p.Name == mcpConfirmTool && via == mcpStdio:
			out, failed = mcpConfirm(ctx, p.Arguments.Project, p.Arguments.Args)
		case p.Name == "image":
			content, out, failed = mcpImage(p.Arguments.Project, p.Arguments.mcpImageArgs)
		default:
			return nil, &mcpError{-32602, "no tool " + p.Name}
		}
		if content == nil {
			content = map[string]string{"type": "text", "text": out}
		}
		return map[string]any{"content": []map[string]string{content}, "isError": failed}, nil
	}
	return nil, &mcpError{-32601, "no method " + method}
}

// mcpRun runs one allowed swairm command in the project's main checkout as "human", as the board's actions do.
// input is its stdin. The bool is true when it failed.
func mcpRun(ctx context.Context, via mcpVia, project string, args []string, input string) (string, bool) {
	if len(args) == 0 {
		return `args is empty: ["help"] lists the commands`, true
	}
	run := args[0] == "run"
	if run && (len(args) != 3 || (args[1] != "--now" && args[1] != "--stop")) {
		return "NOT ALLOWED this form of run: " + mcpRunAllowed + "; never a new command", true
	}
	if !run && !slices.Contains(mcpCommands, args[0]) {
		return fmt.Sprintf("NOT ALLOWED %s: the commands are %s; %s", args[0], strings.Join(mcpCommands, ", "), mcpRunAllowed), true
	}
	for _, a := range args {
		if a == "--as" {
			return "NOT ALLOWED --as: commands run as the owner", true
		}
		if args[0] == "config" && strings.Contains(a, "=") {
			if via == mcpStdio {
				return "NOT ALLOWED config changes: config only reads here; " + mcpConfirmTool + " changes a setting, with the owner's agreement", true
			}
			return "NOT ALLOWED config changes: config only reads here", true
		}
	}
	r, msg := mcpRepo(project)
	if r == nil {
		return msg, true
	}
	if _, away := r.away(); run && !away { // a job that exists, by its exact name: one path element, so nothing outside the project's jobs (one built on another machine has its jobs there, which checks)
		name := args[2]
		_, err := r.job(name)
		if name == "" || name != nameRe.Replace(name) || strings.Contains(name, "..") || err != nil {
			return fmt.Sprintf(`NO JOB %q in %s: ["jobs"] lists its jobs`, name, r.Name()), true
		}
	}
	return mcpExec(ctx, r, args, input)
}

// mcpExec runs a command its caller has allowed.
func mcpExec(ctx context.Context, r *Repo, args []string, input string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, selfPath(), args...)
	// The owner's command, whoever started the daemon: no agent's identity (an agent's run --now is refused).
	cmd.Dir, cmd.Env, cmd.WaitDelay = r.Main, append(daemonEnv(), "SWAIRM_AS=human"), 5*time.Second
	cmd.Stdin = strings.NewReader(input)
	b, err := cmd.CombinedOutput()
	forget(r)
	if len(b) > 64<<10 {
		b = append([]byte("...\n"), b[len(b)-64<<10:]...)
	}
	out := string(b)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out + fmt.Sprintf("\nTIMEOUT after %s", mcpTimeout), true
	}
	if err != nil {
		return out + "\nFAILED " + err.Error(), true
	}
	return out, false
}

// mcpRepo finds a call's project; when it cannot, the text says why.
func mcpRepo(project string) (*Repo, string) {
	_, names, _ := repoByName("")
	if project == "" && len(names) > 1 {
		return nil, "name a project: " + strings.Join(names, ", ")
	}
	r, _, err := repoByName(project)
	if err != nil {
		return nil, fmt.Sprintf("%v: the projects are %s", err, strings.Join(names, ", "))
	}
	return r, ""
}

// mcpImage lists a project's newest pictures (no path, or a folder's path), or returns one as MCP image content:
// image files only, from the project's main checkout and the worktrees in it, never outside it (decisions 0073, 0074).
// Otherwise the text is the answer and the content nil. The bool is true when it failed.
func mcpImage(project string, a mcpImageArgs) (map[string]string, string, bool) {
	r, msg := mcpRepo(project)
	if r == nil {
		return nil, msg, true
	}
	root, err := filepath.EvalSymlinks(r.Main)
	if err != nil {
		return nil, "NO CHECKOUT " + err.Error(), true
	}
	inside := func(given string) (string, string, bool) { // the real path and its path from root, or the refusal
		p := given
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return "", "", false
		}
		rel, err := filepath.Rel(root, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return real, "", false
		}
		return real, rel, true
	}
	path := a.Path
	if path != "" {
		if real, _, ok := inside(path); ok {
			if info, err := os.Stat(real); err == nil && info.IsDir() {
				a.Dir, path = path, ""
			}
		}
	}
	if path == "" {
		dir := root
		if a.Dir != "" {
			real, _, ok := inside(a.Dir)
			if real == "" {
				return nil, "NO FOLDER " + a.Dir + ": leave dir out to list the whole project", true
			}
			if !ok {
				return nil, "NOT ALLOWED " + a.Dir + ": only folders inside the project", true
			}
			if info, err := os.Stat(real); err != nil || !info.IsDir() {
				return nil, "NO FOLDER " + a.Dir + ": pass it as path to see one image", true
			}
			dir = real
		}
		return nil, mcpImageList(root, dir, a), false
	}
	real, _, ok := inside(path)
	if real == "" {
		return nil, "NO IMAGE " + path + `: leave path out to list them`, true
	}
	if !ok {
		return nil, "NOT ALLOWED " + path + ": only images inside the project", true
	}
	if !slices.Contains(mcpImageExts, strings.ToLower(filepath.Ext(real))) {
		return nil, "NOT ALLOWED " + path + ": only " + strings.Join(mcpImageExts, " ") + " files", true
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return nil, "NO IMAGE " + path, true
	}
	if info.Size() > mcpImageMax {
		return nil, fmt.Sprintf("TOO BIG %s: %d bytes, the limit is %d; save a smaller copy", path, info.Size(), mcpImageMax), true
	}
	b, err := os.ReadFile(real)
	if err != nil {
		return nil, "NO IMAGE " + err.Error(), true
	}
	mime := http.DetectContentType(b)
	if !strings.HasPrefix(mime, "image/") {
		return nil, "NOT AN IMAGE " + path + ": its bytes are " + mime, true
	}
	return map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString(b), "mimeType": mime}, "", false
}

// mcpImageList: the images under dir (root or a folder in it) whose path from root holds every word of a.Query,
// newest first, one per line with its size and time, a.Offset skipped and at most a.Limit shown. It skips .git and
// node_modules, and stops looking after 200,000 entries so a huge tree cannot hang the call. A copy is left out
// when the list also has the same bytes at the path without its copy's prefix (mcpImageCopyOf).
func mcpImageList(root, dir string, a mcpImageArgs) string {
	type pic struct {
		rel  string
		size int64
		mod  time.Time
	}
	words := strings.Fields(strings.ToLower(a.Query))
	var pics []pic
	seen := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if seen++; seen > 200_000 {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !slices.Contains(mcpImageExts, strings.ToLower(filepath.Ext(p))) {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		low := strings.ToLower(filepath.ToSlash(rel))
		for _, w := range words {
			if !strings.Contains(low, w) {
				return nil
			}
		}
		if info, err := d.Info(); err == nil {
			pics = append(pics, pic{rel, info.Size(), info.ModTime()})
		}
		return nil
	})
	size := map[string]int64{}
	for _, x := range pics {
		size[x.rel] = x.size
	}
	pics = slices.DeleteFunc(pics, func(x pic) bool {
		orig, ok := mcpImageCopyOf(x.rel)
		return ok && size[orig] == x.size && sameBytes(filepath.Join(root, orig), filepath.Join(root, x.rel))
	})
	searched := ""
	if a.Query != "" {
		searched += fmt.Sprintf(" matching %q", a.Query)
	}
	if dir != root {
		rel, _ := filepath.Rel(root, dir)
		searched += " in " + filepath.ToSlash(rel)
	}
	if len(pics) == 0 {
		if searched == "" {
			return "NO IMAGES in this project"
		}
		return "NO IMAGES" + searched
	}
	sort.SliceStable(pics, func(i, j int) bool { return pics[i].mod.After(pics[j].mod) })
	limit, from := int(a.Limit), int(a.Offset)
	if limit == 0 {
		limit = mcpImagePage
	}
	limit = min(limit, mcpImagePageMax)
	if from >= len(pics) {
		return fmt.Sprintf("IMAGES %d%s, none past offset %d; offset 0 starts again", len(pics), searched, from)
	}
	to := min(len(pics), from+limit)
	next := "the last of them"
	if to < len(pics) {
		next = fmt.Sprintf("next: offset %d", to)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "IMAGES %d%s, showing %d-%d, newest first; %s; pass a path to see one\n", len(pics), searched, from+1, to, next)
	for _, x := range pics[from:to] {
		fmt.Fprintf(&b, "%s  %d KB  %s\n", filepath.ToSlash(x.rel), (x.size+1023)/1024, x.mod.Format("2006-01-02 15:04"))
	}
	return b.String()
}

// mcpImageCopyOf: for a path in a copy of the checkout kept in a hidden folder, such as a worktree
// (.worktrees/<name>/...) or a pinned copy, the path of the same file in the checkout itself.
func mcpImageCopyOf(rel string) (string, bool) {
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
	if len(parts) < 3 || len(parts[0]) < 2 || parts[0][0] != '.' {
		return "", false
	}
	return filepath.FromSlash(parts[2]), true
}

// sameBytes: whether two files hold the same bytes.
func sameBytes(a, b string) bool {
	x, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	y, err := os.ReadFile(b)
	return err == nil && bytes.Equal(x, y)
}
