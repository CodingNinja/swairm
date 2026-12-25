package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stdioReply is one line a stdio server wrote.
type stdioReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *mcpError       `json:"error"`
}

// A session on this machine starts `swairm mcp --stdio` anywhere and commands every project over the pipes: no
// token, no repository, requests side by side, and only replies on stdout until stdin closes.
func TestMCPStdio(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SWAIRM_HOME", home)
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "m1", "--title", "asked from here")
	r, _ := openRepo(d)

	// The commands it runs go through a stand-in whose doctor hangs until the test lets it go.
	bin, tmp := os.Getenv("SWAIRM_SELF"), t.TempDir()
	goOn, slow := filepath.Join(tmp, "go"), filepath.Join(tmp, "swairm")
	write(t, slow, "#!/bin/sh\nif [ \"$1\" = doctor ]; then while [ ! -e '"+goOn+"' ]; do sleep 0.02; done; echo slow-done; exit; fi\nexec '"+bin+"' \"$@\"\n")
	os.Chmod(slow, 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, bin, "mcp", "--stdio")
	c.Dir, c.Env = tmp, append(os.Environ(), "SWAIRM_SELF="+slow)
	in, _ := c.StdinPipe()
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(out)
	send := func(s string) { io.WriteString(in, s+"\n") }
	next := func(id string) string { // the next line on stdout, which must be the reply to id
		t.Helper()
		l, err := lines.ReadString('\n')
		var got stdioReply
		if err != nil || json.Unmarshal([]byte(l), &got) != nil || got.JSONRPC != "2.0" || string(got.ID) != id {
			t.Fatalf("want the reply to %s, got %q (%v)", id, l, err)
		}
		return l
	}
	run := func(id, args string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"swairm","arguments":{"project":"` + r.Name() + `","args":` + args + `}}}`
	}
	projects := `,"method":"tools/call","params":{"name":"projects","arguments":{}}}`

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	must(t, `"protocolVersion":"2025-06-18"`, next("1"), 0)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`) // no reply: the next line answers "two"
	send(`{"jsonrpc":"2.0","id":"two","method":"tools/list"}`)
	l := next(`"two"`)
	for _, name := range []string{"projects", "swairm", "image", "swairm_confirm"} {
		must(t, `"name":"`+name+`"`, l, 0)
	}
	send(`{"jsonrpc":"2.0","id":3` + projects)
	l = next("3")
	must(t, r.Name(), l, 0)
	must(t, `\"total\":1`, l, 0)
	send(run("4", `["ticket","show","m1"]`))
	l = next("4")
	must(t, "asked from here", l, 0)
	must(t, `"isError":false`, l, 0)

	for _, bad := range []string{`{"jsonrpc":`, `not json`, `[]`, `null`} {
		send(bad)
		must(t, `-32700`, next("null"), 0)
	}
	send("") // an empty line is nothing
	send(`{"jsonrpc":"2.0","id":5,"method":"nope"}`)
	must(t, `-32601`, next("5"), 0)

	// A ticket made outside this server is counted at the next ask: no state is kept from the last one.
	sw(t, d, "", "ticket", "new", "--id", "m2", "--title", "made meanwhile")
	send(run("6", `["doctor"]`)) // hangs
	send(`{"jsonrpc":"2.0","id":7` + projects)
	must(t, `\"total\":2`, next("7"), 0) // answered while 6 still runs

	in.Close() // what was asked is still answered, then it ends
	write(t, goOn, "")
	must(t, "slow-done", next("6"), 0)
	if rest, _ := io.ReadAll(lines); len(rest) != 0 {
		t.Fatalf("more on stdout than the replies: %q", rest)
	}
	if err := c.Wait(); err != nil {
		t.Fatalf("it must end well when stdin closes: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "mcp-token")); err == nil {
		t.Fatal("serving stdio turned the HTTP server on")
	}
}

// What needs the owner's tap is a tool of its own, marked so the client asks them, and only over stdio: it sets
// settings and takes nothing else, and the swairm tool still changes none.
func TestMCPConfirm(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "status") // registers the project
	list := func(via mcpVia) map[string]string {
		t.Helper()
		res, e := mcpCall(context.Background(), via, "tools/list", nil)
		if e != nil {
			t.Fatal(e)
		}
		by := map[string]string{}
		for _, tool := range res.(map[string]any)["tools"].([]map[string]any) {
			b, _ := json.Marshal(tool)
			by[tool["name"].(string)] = string(b)
		}
		return by
	}
	call := func(via mcpVia, tool, args string) (string, *mcpError) {
		t.Helper()
		res, e := mcpCall(context.Background(), via, "tools/call", json.RawMessage(`{"name":"`+tool+`","arguments":{"args":`+args+`}}`))
		b, _ := json.Marshal(res)
		return string(b), e
	}
	local, remote := list(mcpStdio), list(mcpHTTP)
	must(t, `"_meta":{"anthropic/requiresUserInteraction":true}`, local["swairm_confirm"], 0)
	if len(local) != 4 || len(remote) != 3 || remote["swairm_confirm"] != "" {
		t.Fatalf("over HTTP the tool is not listed: %v\n%v", local, remote)
	}
	for _, by := range []map[string]string{local, remote} {
		must(t, `"readOnlyHint":true`, by["projects"], 0)
		must(t, `"readOnlyHint":true`, by["image"], 0)
		if strings.Contains(by["swairm"], "readOnlyHint") {
			t.Fatal("the swairm tool changes things")
		}
	}
	cfg := func() string { return readFile(filepath.Join(d, "swairm.json")) }
	before := cfg()
	unchanged := func(what string) {
		t.Helper()
		if cfg() != before {
			t.Fatalf("%s changed a setting:\n%s", what, cfg())
		}
	}

	if _, e := call(mcpHTTP, "swairm_confirm", `["config","lanes=3"]`); e == nil || e.Code != -32602 {
		t.Fatalf("over HTTP it is no tool: %v", e)
	}
	unchanged("HTTP")
	for _, args := range []string{`[]`, `["config"]`, `["config","lanes"]`, `["config","lanes=3","gate"]`, `["config","=3"]`,
		`["config","--as","m1","lanes=3"]`, `["config","--as=m1"]`, `["config",""]`, `["rc"]`, `["rc","on"]`, `["rc","off","now"]`,
		`["run","--","echo","a=b"]`, `["status"]`, `["conduct","off"]`} {
		out, e := call(mcpStdio, "swairm_confirm", args)
		if e != nil || !strings.Contains(out, "NOT ALLOWED") || !strings.Contains(out, `"isError":true`) {
			t.Fatalf("%s: want a refusal, got %v %s", args, e, out)
		}
	}
	for _, via := range []mcpVia{mcpHTTP, mcpStdio} {
		out, _ := call(via, "swairm", `["config","lanes=3"]`)
		must(t, "NOT ALLOWED config changes", out, 0)
		if strings.Contains(out, "swairm_confirm") != (via == mcpStdio) {
			t.Fatalf("only over stdio the refusal names the tool that can: %s", out)
		}
		out, _ = call(via, "swairm", `["run","--","echo","hi"]`)
		must(t, "NOT ALLOWED this form of run", out, 0)
	}
	unchanged("a refused call")

	out, e := call(mcpStdio, "swairm_confirm", `["config","lanes=3","review_batch=4"]`)
	if e != nil || !strings.Contains(out, `"isError":false`) {
		t.Fatalf("a setting: %v %s", e, out)
	}
	if c := loadConfig(d); c.Lanes != 3 || c.ReviewBatch != 4 {
		t.Fatalf("not set: %s", cfg())
	}
	out, _ = call(mcpStdio, "swairm_confirm", `["rc","off"]`) // let through; what it does is the command's own
	if strings.Contains(out, "NOT ALLOWED") {
		t.Fatalf("rc off must reach the command: %s", out)
	}
}
