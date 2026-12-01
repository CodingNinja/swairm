package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The board turns a builder's swairm command into links to the ticket or job it names (swairmActs in board.html).
// The function is lifted out of the page and run with node; the test is skipped where node is not installed.
func TestBoardReadsSwairmCommands(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	page := string(boardHTML)
	i, j := strings.Index(page, "// swairm-links:begin"), strings.Index(page, "// swairm-links:end")
	if i < 0 || j < i {
		t.Fatal("the swairm-links block is missing from board.html")
	}
	// The two helpers it builds on: splitCommand (to its closing brace) and the one-line cwords.
	split := regexp.MustCompile(`(?s)function splitCommand\(.*?\n}\n`).FindString(page)
	cwords := regexp.MustCompile(`function cwords\(.*\n`).FindString(page)
	if split == "" || cwords == "" {
		t.Fatal("splitCommand or cwords not found in board.html")
	}
	cases := []struct {
		Cmd  string `json:"cmd"`
		Want string // verb:wait:items, joined by ;  ("" for no links)
	}{
		{`swairm wait ticket:foo && make test`, `wait:true:ticket foo`},
		{`cd x && /path/to/swairm --as b1 wait job:build ticket:t-2`, `wait:true:job build,ticket t-2`},
		{`swairm wait --for 30 landed:t-9`, `wait:true:ticket t-9`},
		{`FOO=1 env -i swairm wait job:"b 1"`, ``}, // a name with a space is no job name
		{`SWAIRM_AGENT=x swairm run --heavy --name build-3 -- make test`, `run:false:job build-3`},
		{`swairm run --bg --name "unit" -- go test ./... && swairm wait job:unit`, `run:false:job unit;wait:true:job unit`},
		{`swairm run --stop build-3`, `run:false:job build-3`},
		{`swairm start t-12 --force`, `start:false:ticket t-12`},
		{`swairm msg t-5 "wait job:nope && more"`, `msg:false:ticket t-5`},
		{`swairm ticket show t-7 | head`, `ticket:false:ticket t-7`},
		{`swairm wait msg question:b1`, ``},
		{`swairm run -- make test`, ``},
		{`make test && echo swairm wait job:x`, ``},
		{`echo "swairm wait job:x"`, ``},
		{`go test ./...`, ``},
		{``, ``},
	}
	script := split + cwords + page[i:j] + `
const cases=JSON.parse(process.argv[1]);
const out=cases.map(c=>swairmActs(c.cmd).map(a=>a.verb+':'+a.wait+':'+a.items.map(x=>x.k+' '+x.id).join(',')).join(';'));
console.log(JSON.stringify(out));
const v=swairmView('swairm run --name a -- x && swairm wait ticket:b');
console.log(v.verb+' '+v.items[0].say);
const w=swairmActs('swairm wait landed:t-1 job:j')[0].items.map(x=>x.say).join('|');
console.log(w);`
	in, _ := json.Marshal(cases)
	out, err := exec.Command(node, "-e", script, "--", string(in)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 {
		t.Fatalf("unexpected output:\n%s", out)
	}
	var got []string
	json.Unmarshal([]byte(lines[0]), &got)
	for k, c := range cases {
		if k >= len(got) || got[k] != c.Want {
			t.Errorf("%q: got %q, want %q", c.Cmd, got[k], c.Want)
		}
	}
	if lines[1] != "wait ticket b" && lines[1] != "wait b" {
		t.Errorf("a wait should come first in a chain: %q", lines[1])
	}
	if lines[2] != "t-1 to land|job j" {
		t.Errorf("plain words for the conditions: %q", lines[2])
	}
}

// A builder's latest shell command rides on the board state when it runs swairm (the board links what it names);
// a shell command that does not run swairm, and any other tool call, carry none.
func TestDoingKeepsSwairmCommands(t *testing.T) {
	line := func(name, input string) string {
		return `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"x","name":"` + name + `","input":` + input + `}]}}` + "\n"
	}
	run := func(log string) (string, string) {
		f := filepath.Join(t.TempDir(), "agent.log")
		write(t, f, log)
		_, what, cmd, _, _ := doing(f)
		return what, cmd
	}
	what, cmd := run(line("Bash", `{"command":"swairm wait ticket:foo && make test","description":"Wait for foo"}`))
	if what != "Wait for foo" || cmd != "swairm wait ticket:foo && make test" {
		t.Fatalf("swairm command: %q %q", what, cmd)
	}
	if _, cmd := run(line("Bash", `{"command":"go test ./..."}`)); cmd != "" {
		t.Fatalf("other command carried: %q", cmd)
	}
	if _, cmd := run(line("Read", `{"file_path":"/swairm/x"}`)); cmd != "" {
		t.Fatalf("a Read carried one: %q", cmd)
	}
}

// A job's description links its URLs: bare ones and markdown's autolinks in angle brackets, whose brackets go.
// mdInline is lifted out of the page and run with node, as above.
func TestBoardMarkdownLinksURLs(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	page := string(boardHTML)
	i, j := strings.Index(page, "// A URL: bare"), strings.Index(page, "function mdBlocks")
	esc := regexp.MustCompile(`esc=s=>[^\n]*\]\)\);`).FindString(page)
	if i < 0 || j < i || esc == "" {
		t.Fatal("mdInline, MD_URL or esc not found in board.html")
	}
	cases := map[string]string{
		`Endpoint: <http://127.0.0.1:8601>`:      `Endpoint: <a href="http://127.0.0.1:8601" target="_blank" rel="noreferrer">http://127.0.0.1:8601</a>`,
		`Desk: <https://127.0.0.1:8444/#/desk>.`: `Desk: <a href="https://127.0.0.1:8444/#/desk" target="_blank" rel="noreferrer">https://127.0.0.1:8444/#/desk</a>.`,
		`see https://a.b/c?x=1&y=2, then`:        `see <a href="https://a.b/c?x=1&amp;y=2" target="_blank" rel="noreferrer">https://a.b/c?x=1&amp;y=2</a>, then`,
		`bare 127.0.0.1:8601/api.`:               `bare <a href="http://127.0.0.1:8601/api" target="_blank" rel="noreferrer">127.0.0.1:8601/api</a>.`,
		`a <b> tag`:                              `a &lt;b&gt; tag`,
	}
	in, _ := json.Marshal(cases)
	script := "const " + esc + "\n" + page[i:j] + `
const c=JSON.parse(process.argv[1]);console.log(JSON.stringify(Object.fromEntries(Object.keys(c).map(k=>[k,mdInline(k)]))));`
	out, err := exec.Command(node, "-e", script, "--", string(in)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got map[string]string
	json.Unmarshal(out, &got)
	for k, want := range cases {
		if got[k] != want {
			t.Errorf("%q:\n got %s\nwant %s", k, got[k], want)
		}
	}
}

// The card counts a step's time from when the step began: a log that grows while the call runs (progress, hook
// output) does not restart it; the next step does.
func TestDoingSinceKeepsTheStepStart(t *testing.T) {
	f := filepath.Join(t.TempDir(), "agent.log")
	tool := func(id string) string {
		return `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":{"command":"sleep 99","description":"Wait"}}]}}` + "\n"
	}
	write(t, f, tool("a"))
	old := time.Now().Add(-90 * time.Second)
	os.Chtimes(f, old, old)
	_, _, _, _, s1 := doing(f)
	af, _ := os.OpenFile(f, os.O_APPEND|os.O_WRONLY, 0)
	af.WriteString(`{"type":"system","subtype":"progress"}` + "\n")
	af.Close()
	_, _, _, at, s2 := doing(f)
	if !s2.Equal(s1) || !at.After(s1) {
		t.Fatalf("log grew during the call: since %v -> %v (log grew %v)", s1, s2, at)
	}
	af, _ = os.OpenFile(f, os.O_APPEND|os.O_WRONLY, 0)
	af.WriteString(tool("b"))
	af.Close()
	if _, _, _, _, s3 := doing(f); !s3.After(s1) {
		t.Fatalf("a new step kept the old start: %v", s3)
	}
}
