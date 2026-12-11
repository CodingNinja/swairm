package app

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
