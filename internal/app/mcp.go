package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
// this, never the board's API (decision 0072).

// mcpVersions: the protocol versions it speaks; a client asking for another gets the newest.
var mcpVersions = []string{"2025-03-26", "2025-06-18", "2025-11-25"}

// mcpTimeout ends a command that hangs; the owner's commands return in seconds.
var mcpTimeout = 2 * time.Minute

// mcpCommands: what a remote agent may run, the owner's commands and the role cards. Not run (any shell command), the builder's own
// (start, save, done, ask, wait, inbox), the machine's (daemon, install, board) or a config change.
var mcpCommands = []string{"status", "ticket", "tickets", "epic", "epics", "focus", "review", "msg", "answer",
	"confirm", "followup", "jobs", "activity", "tokens", "gate", "doctor", "conduct", "config", "role", "help", "version"}

// mcpImageMax: the largest picture the image tool returns, so its base64 stays within the 5 MB a model takes per
// image. Not a setting: the model's limit sets it.
const mcpImageMax = 3_750_000

// mcpImageExts: the files the image tool lists and returns; nothing else in a project leaves through it.
var mcpImageExts = []string{".png", ".jpg", ".jpeg", ".gif", ".webp"}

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
	case len(args) == 1 && args[0] == "--new":
		os.Remove(f)
	case len(args) > 0:
		e.say("usage: swairm mcp [--new | off]")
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
	var in struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in); err != nil {
		mcpReply(w, nil, nil, &mcpError{-32700, "one JSON-RPC message per request"})
		return
	}
	if len(in.ID) == 0 { // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, rerr := mcpCall(req.Context(), in.Method, in.Params)
	mcpReply(w, in.ID, res, rerr)
}

func mcpReply(w http.ResponseWriter, id json.RawMessage, res any, rerr *mcpError) {
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		out["error"] = rerr
	} else {
		out["result"] = res
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

var mcpTools = []map[string]any{
	{
		"name":        "projects",
		"description": "The swairm projects on this machine: each one's name, builder lanes, ticket counts and open questions.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		"name": "swairm",
		"description": "Run one swairm command in a project as its owner, and get its output. args is the command line after " +
			`"swairm", one word per item: ["status"], ["ticket","list"], ["ticket","show","m1-02"], ["ticket","new","--title","Add login"], ` +
			`["answer","3","yes"], ["review","m1-02","accept"], ["conduct","on","--lanes","2"], ["conduct","off"]. ["help"] lists every command. ` +
			`To plan: ["role","planner"] says how, then ["ticket","import","-"] with the plan's JSON as input imports it in one call ` +
			`(["ticket","schema"] gives every key; ["ticket","new","-"] takes one ticket the same way). ` +
			"Allowed: " + strings.Join(mcpCommands, ", ") + " (config only reads).",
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
			"images in the project's checkout and its worktrees. With path, as listed: that image, to look at.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": map[string]any{"type": "string", "description": "the project's name, from projects; may be left out when there is one"},
				"path":    map[string]any{"type": "string", "description": "an image's path from the list, relative to the project"},
			},
		},
	},
}

func mcpCall(ctx context.Context, method string, params json.RawMessage) (any, *mcpError) {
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
		return map[string]any{"tools": mcpTools}, nil
	case "tools/call":
		var p struct {
			Name      string `json:"name"`
			Arguments struct {
				Project string   `json:"project"`
				Args    []string `json:"args"`
				Input   string   `json:"input"`
				Path    string   `json:"path"`
			} `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &mcpError{-32602, err.Error()}
		}
		var out string
		var failed bool
		var content map[string]string // the reply when it is not out's text
		switch p.Name {
		case "projects":
			_, names, _ := repoByName("")
			b, _ := json.Marshal(projects(names))
			out = string(b)
		case "swairm":
			out, failed = mcpRun(ctx, p.Arguments.Project, p.Arguments.Args, p.Arguments.Input)
		case "image":
			content, out, failed = mcpImage(p.Arguments.Project, p.Arguments.Path)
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
func mcpRun(ctx context.Context, project string, args []string, input string) (string, bool) {
	if len(args) == 0 {
		return `args is empty: ["help"] lists the commands`, true
	}
	if !slices.Contains(mcpCommands, args[0]) {
		return fmt.Sprintf("NOT ALLOWED %s: the commands are %s", args[0], strings.Join(mcpCommands, ", ")), true
	}
	for _, a := range args {
		if a == "--as" {
			return "NOT ALLOWED --as: commands run as the owner", true
		}
		if args[0] == "config" && strings.Contains(a, "=") {
			return "NOT ALLOWED config changes: config only reads here", true
		}
	}
	r, msg := mcpRepo(project)
	if r == nil {
		return msg, true
	}
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, selfPath(), args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = r.Main, append(os.Environ(), "SWAIRM_AS=human"), 5*time.Second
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

// mcpImage lists a project's newest pictures (path empty), or returns one as MCP image content: image files only,
// from the project's main checkout and the worktrees in it, never outside it (decision 0073). Otherwise the text
// is the answer and the content nil. The bool is true when it failed.
func mcpImage(project, path string) (map[string]string, string, bool) {
	r, msg := mcpRepo(project)
	if r == nil {
		return nil, msg, true
	}
	root, err := filepath.EvalSymlinks(r.Main)
	if err != nil {
		return nil, "NO CHECKOUT " + err.Error(), true
	}
	if path == "" {
		return nil, mcpImageList(root), false
	}
	p := path
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil, "NO IMAGE " + path + `: leave path out to list them`, true
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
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

// mcpImageList: the newest 40 images under root, one per line with its size and time, skipping .git and
// node_modules; it stops looking after 200,000 entries so a huge tree cannot hang the call.
func mcpImageList(root string) string {
	type pic struct {
		rel  string
		size int64
		mod  time.Time
	}
	var pics []pic
	seen := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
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
		if info, err := d.Info(); err == nil {
			rel, _ := filepath.Rel(root, p)
			pics = append(pics, pic{rel, info.Size(), info.ModTime()})
		}
		return nil
	})
	if len(pics) == 0 {
		return "NO IMAGES in this project"
	}
	sort.Slice(pics, func(i, j int) bool { return pics[i].mod.After(pics[j].mod) })
	var b strings.Builder
	fmt.Fprintf(&b, "IMAGES %d, newest first; pass a path to see one\n", len(pics))
	for _, x := range pics[:min(len(pics), 40)] {
		fmt.Fprintf(&b, "%s  %d KB  %s\n", x.rel, (x.size+1023)/1024, x.mod.Format("2006-01-02 15:04"))
	}
	return b.String()
}
