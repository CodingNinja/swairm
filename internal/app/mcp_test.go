package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A remote agent commands a project over MCP: off until swairm mcp makes the token, the token in the address or a
// Bearer header, the owner's commands run, the others refused.
func TestMCPCommandsAProject(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir()) // a machine of its own: only this test's repository is registered
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "m1", "--title", "asked from afar")
	r, _ := openRepo(d)
	srv := httptest.NewServer(mcpHandler())
	defer srv.Close()
	post := func(path, auth, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if code, _ := post("/mcp/x", "", ping); code != 404 {
		t.Fatalf("no token yet: want 404, got %d", code)
	}
	out, code := sw(t, d, "", "mcp")
	must(t, "MCP http://127.0.0.1:", out, code)
	tok := mcpToken()
	if len(tok) != 64 || !strings.Contains(out, "/mcp/"+tok) {
		t.Fatalf("token %q not in %q", tok, out)
	}
	if code, _ := post("/mcp/wrong", "", ping); code != 404 {
		t.Fatalf("wrong token: want 404, got %d", code)
	}
	at := "/mcp/" + tok
	code, body := post(at, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	must(t, `"protocolVersion":"2025-06-18"`, body, code)
	must(t, `"name":"swairm"`, body, code)
	if code, _ := post(at, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Fatalf("a notification: want 202, got %d", code)
	}
	code, body = post("/mcp", tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`) // the Bearer form
	must(t, `"name":"projects"`, body, code)
	must(t, `"name":"swairm"`, body, code)
	code, body = post(at, "", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"projects","arguments":{}}}`)
	must(t, r.Name(), body, code)
	code, body = post(at, "", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"swairm","arguments":{"project":"`+r.Name()+`","args":["ticket","show","m1"]}}}`)
	must(t, "asked from afar", body, code)
	must(t, `"isError":false`, body, code)
	// A whole plan in one call, as stdin; the planner's card to write it.
	code, body = post(at, "", `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"swairm","arguments":{"args":["ticket","import","-"],"input":"[{\"id\":\"p1\",\"title\":\"planned afar\"},{\"id\":\"p2\",\"title\":\"and its sibling\",\"deps\":[\"p1\"]}]"}}}`)
	must(t, `"isError":false`, body, code)
	if _, err := r.load("p2"); err != nil {
		t.Fatalf("import over MCP made no p2: %v\n%s", err, body)
	}
	code, body = post(at, "", `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"swairm","arguments":{"args":["role","planner"]}}}`)
	must(t, `"isError":false`, body, code)
	for _, args := range []string{`["run","--","echo","hi"]`, `["config","gate=true"]`, `["status","--as","m1"]`, `[]`} {
		code, body = post(at, "", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"swairm","arguments":{"args":`+args+`}}}`)
		must(t, `"isError":true`, body, code)
	}
	code, body = post(at, "", `{"jsonrpc":"2.0","id":6,"method":"nope"}`)
	must(t, `-32601`, body, code)
	out, code = sw(t, d, "", "mcp", "off")
	must(t, "MCP OFF", out, code)
	if code, _ := post(at, "", ping); code != 404 {
		t.Fatalf("turned off: want 404, got %d", code)
	}
}

// The image tool lists a project's pictures, its worktrees' included, and returns one as image content; nothing
// outside the project, and nothing that is not an image, leaves through it.
func TestMCPImage(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, "")
	sw(t, d, "", "status") // registers the project
	sw(t, d, "", "mcp")
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	shot := buf.Bytes()
	write := func(rel string, b []byte) {
		t.Helper()
		p := filepath.Join(d, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".worktrees/m1/test-results/login.png", shot)
	write("site/img/board.png", shot)
	write("node_modules/pkg/icon.png", shot)
	write("fake.png", []byte("password=secret"))
	write(".env", []byte("password=secret"))
	outside := filepath.Join(t.TempDir(), "elsewhere.png")
	os.WriteFile(outside, shot, 0o644)
	os.Symlink(outside, filepath.Join(d, "link.png"))
	srv := httptest.NewServer(mcpHandler())
	defer srv.Close()
	call := func(args string) (int, string) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"image","arguments":` + args + `}}`
		resp, err := http.Post(srv.URL+"/mcp/"+mcpToken(), "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, body := call(`{}`)
	must(t, "IMAGES", body, code)
	must(t, ".worktrees/m1/test-results/login.png", body, code)
	must(t, "site/img/board.png", body, code)
	if strings.Contains(body, "node_modules") {
		t.Fatalf("listed node_modules: %s", body)
	}
	code, body = call(`{"path":".worktrees/m1/test-results/login.png"}`)
	must(t, `"type":"image"`, body, code)
	must(t, `"mimeType":"image/png"`, body, code)
	must(t, `"data":"`+base64.StdEncoding.EncodeToString(shot)+`"`, body, code)
	must(t, `"isError":false`, body, code)
	for _, path := range []string{".env", "fake.png", "link.png", "../" + filepath.Base(d) + "/.env", outside, "gone.png"} {
		code, body = call(`{"path":"` + path + `"}`)
		must(t, `"isError":true`, body, code)
		if strings.Contains(body, `"type":"image"`) || strings.Contains(body, "secret") {
			t.Fatalf("%s leaked: %s", path, body)
		}
	}
}

// The image tool's list narrows by words and folder, pages past the first page, says what it searched when
// nothing matches, and lists a picture once when a hidden copy of the checkout holds the same bytes.
func TestMCPImageList(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, "")
	sw(t, d, "", "status") // registers the project
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	shot := buf.Bytes()
	buf.Reset()
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 3)))
	other := buf.Bytes()
	at := time.Now().Add(-time.Hour)
	write := func(rel string, b []byte) {
		t.Helper()
		p := filepath.Join(d, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute) // each one newer than the last
		os.Chtimes(p, at, at)
	}
	for i := range 45 {
		write(fmt.Sprintf("shots/run-%02d.png", i), shot)
	}
	write("art/review/x-07/Layers-Night.png", shot)
	write("art/review/x-07/layers-day.png", shot)
	write(".kept/k1/art/review/x-07/Layers-Night.png", shot)    // the same bytes: listed once
	write(".kept/k1/art/review/x-07/layers-day.png", other)     // other bytes: both listed
	write(".worktrees/w1/art/review/x-07/layers-day.png", shot) // a worktree's same copy: listed once
	write("art/notes.txt", []byte("not a picture"))
	list := func(a mcpImageArgs) string {
		t.Helper()
		content, out, failed := mcpImage("", a)
		if content != nil || failed {
			t.Fatalf("%+v: want a list, got failed=%v %s", a, failed, out)
		}
		return out
	}
	lines := func(out string) []string { return strings.Split(strings.TrimSpace(out), "\n")[1:] }

	// The first page: count, range and how to get the next.
	out := list(mcpImageArgs{})
	first := strings.SplitN(out, "\n", 2)[0]
	if first != "IMAGES 48, showing 1-40, newest first; next: offset 40; pass a path to see one" {
		t.Fatalf("first line: %s", first)
	}
	if n := len(lines(out)); n != 40 {
		t.Fatalf("want 40 lines, got %d:\n%s", n, out)
	}
	// Copies: the same bytes once, at the checkout's path; other bytes both.
	all := list(mcpImageArgs{Limit: 100})
	for _, want := range []string{"art/review/x-07/Layers-Night.png", "art/review/x-07/layers-day.png", ".kept/k1/art/review/x-07/layers-day.png"} {
		must(t, "\n"+want+"  ", all, 0)
	}
	for _, gone := range []string{".kept/k1/art/review/x-07/Layers-Night.png", ".worktrees/w1/"} {
		if strings.Contains(all, gone) {
			t.Fatalf("listed the copy %s:\n%s", gone, all)
		}
	}
	// The next page, and past the end.
	out = list(mcpImageArgs{Offset: 40, Limit: 5})
	must(t, "IMAGES 48, showing 41-45, newest first; next: offset 45;", out, 0)
	must(t, "shots/run-03.png", lines(out)[4], 0) // after the 3 newest art and run-44 to run-08
	out = list(mcpImageArgs{Offset: 45})
	must(t, "IMAGES 48, showing 46-48, newest first; the last of them;", out, 0)
	must(t, "none past offset 60", list(mcpImageArgs{Offset: 60}), 0)
	// A stated maximum on limit.
	if n := len(lines(list(mcpImageArgs{Limit: 100000}))); n != 48 {
		t.Fatalf("limit over the maximum: want all 48, got %d", n)
	}
	// Words, case ignored, every one needed; the count is of the matches.
	out = list(mcpImageArgs{Query: "layers NIGHT"})
	must(t, `IMAGES 1 matching "layers NIGHT", showing 1-1`, out, 0)
	must(t, "art/review/x-07/Layers-Night.png", out, 0)
	out = list(mcpImageArgs{Query: "kept layers"}) // the copies alone: nothing to fold them into
	must(t, "IMAGES 2 matching", out, 0)
	must(t, ".kept/k1/art/review/x-07/Layers-Night.png", out, 0)
	// A folder, as dir or as path.
	for _, a := range []mcpImageArgs{{Dir: "art/review"}, {Path: "art/review"}, {Path: "art/review/"}} {
		out = list(a)
		must(t, "IMAGES 2 in art/review, showing 1-2", out, 0)
		if strings.Contains(out, "shots/") || strings.Contains(out, ".kept/") {
			t.Fatalf("%+v listed outside the folder:\n%s", a, out)
		}
	}
	out = list(mcpImageArgs{Dir: "art", Query: "day", Limit: 1})
	must(t, `IMAGES 1 matching "day" in art, showing 1-1, newest first; the last of them;`, out, 0)
	// Nothing found: one line naming what was searched.
	out = list(mcpImageArgs{Query: "sunset", Dir: "art/review"})
	if out != `NO IMAGES matching "sunset" in art/review` {
		t.Fatalf("no match: %q", out)
	}
	// A file that is not an image is still refused; a folder outside the project or missing is not listed.
	for path, want := range map[string]string{"art/notes.txt": "NOT ALLOWED", "..": "NOT ALLOWED", "nowhere": "NO IMAGE"} {
		_, out, failed := mcpImage("", mcpImageArgs{Path: path})
		if !failed || !strings.HasPrefix(out, want) {
			t.Fatalf("%s: want %s, got failed=%v %s", path, want, failed, out)
		}
	}
	for dir, want := range map[string]string{"..": "NOT ALLOWED", "nowhere": "NO FOLDER", "art/notes.txt": "NO FOLDER"} {
		_, out, failed := mcpImage("", mcpImageArgs{Dir: dir})
		if !failed || !strings.HasPrefix(out, want) {
			t.Fatalf("dir %s: want %s, got failed=%v %s", dir, want, failed, out)
		}
	}
	// Over MCP: the arguments arrive, limit and offset as numbers or strings, and the description names them.
	for _, args := range []string{`{"query":"run","offset":40,"limit":2}`, `{"query":"run","offset":"40","limit":"2"}`} {
		res, e := mcpCall(context.Background(), mcpHTTP, "tools/call", json.RawMessage(`{"name":"image","arguments":`+args+`}`))
		b, _ := json.Marshal(res)
		if e != nil || !strings.Contains(string(b), `IMAGES 45 matching \"run\", showing 41-42`) {
			t.Fatalf("%s: %v %s", args, e, b)
		}
	}
	desc := mcpTools[2]["description"].(string)
	props := mcpTools[2]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	for _, arg := range []string{"query", "dir", "offset", "limit"} {
		must(t, " "+arg+" ", desc, 0)
		if props[arg] == nil {
			t.Fatalf("no %s in the image tool's schema", arg)
		}
	}
}

// Over MCP the owner starts a queued job now and stops a job, by the name of one that exists, and the answer is the
// CLI's; every other form of run is refused, so a remote session never starts a new command on this machine.
func TestMCPJobControl(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	load(t, 0.1, 0.1)
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "config", "heavy_slots=1")
	out, _ := sw(t, d, "", "run", "--bg", "--heavy", "--name", "hog", "--", "sleep 30")
	must(t, "STARTED job:hog", out, 0)
	defer sw(t, d, "", "run", "--stop", "hog")
	r, _ := openRepo(d)
	r.register()
	out, _ = sw(t, d, "", "run", "--bg", "--heavy", "--name", "late", "--", "echo ran-late")
	must(t, "STARTED job:late", out, 0)
	defer sw(t, d, "", "run", "--stop", "late")
	for i := 0; ; i++ {
		if j, _ := r.job("late"); j.Queued != "" {
			break
		}
		if i == 500 {
			t.Fatal("late must wait for the one heavy slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
	jobs := func() int { e, _ := os.ReadDir(r.p("jobs")); return len(e) }
	before := jobs()
	call := func(args ...string) (string, bool) {
		t.Helper()
		return mcpRun(context.Background(), mcpHTTP, r.Name(), args, "")
	}
	for _, args := range [][]string{
		{"run", "--", "echo", "x"}, {"run", "echo", "x"}, {"run", "--bg", "--", "echo", "x"},
		{"run", "--daemon", "--name", "srv", "--", "echo", "x"}, {"run", "--name", "hog", "--", "echo", "x"},
		{"run", "--name", "new", "--", "echo", "x"}, {"run", "--heavy", "--", "echo", "x"},
		{"run", "--quiet", "--", "echo", "x"}, {"run", "--desc", "d", "--name", "hog"},
		{"run", "--name", "hog", "--daemon"}, {"run", "--now"}, {"run", "--stop"}, {"run"},
		{"run", "--now", "late", "--", "echo", "x"}, {"run", "--stop", "hog", "echo"}, {"run", "--for", "1", "hog"},
	} {
		out, failed := call(args...)
		if !failed || !strings.HasPrefix(out, "NOT ALLOWED") || !strings.Contains(out, "run --now NAME") || !strings.Contains(out, "run --stop NAME") {
			t.Fatalf("%q: want a refusal naming the two forms, got %q", args, out)
		}
	}
	out, failed := call("daemon")
	if !failed || !strings.Contains(out, "NOT ALLOWED daemon") || !strings.Contains(out, "run --now NAME") {
		t.Fatalf("the list of commands names the two forms of run: %q", out)
	}
	if n := jobs(); n != before {
		t.Fatalf("a refused run started a job: %d job files, was %d", n, before)
	}
	for _, name := range []string{"nojob", "../hog", "a/b", "--stop"} {
		out, failed := call("run", "--now", name)
		if !failed || !strings.HasPrefix(out, "NO JOB") || strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.Contains(out, `["jobs"]`) {
			t.Fatalf("unknown job %q: want one line pointing at jobs, got %q", name, out)
		}
	}
	out, failed = call("run", "--now", "late")
	if failed || !strings.Contains(out, "STARTED job:late now, without a heavy slot") {
		t.Fatalf("run --now over MCP: %v %q", failed, out)
	}
	must(t, "RAN NOW job:late by the owner", readFile(r.p("events.log")), 0)
	out, failed = call("run", "--stop", "hog")
	if failed || !strings.Contains(out, "STOPPED job:hog") {
		t.Fatalf("run --stop over MCP: %v %q", failed, out)
	}
	if j, _ := r.job("hog"); j.running() {
		t.Fatal("hog still runs after run --stop over MCP")
	}
	for _, tool := range mcpTools {
		if tool["name"] == "swairm" && !strings.Contains(tool["description"].(string), `["run","--now","NAME"]`) {
			t.Fatalf("the description names the two forms: %s", tool["description"])
		}
	}
}
