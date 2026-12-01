package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPendingToolsAndRunUsage(t *testing.T) {
	cmd := "cd /tmp/x && python3 - <<'EOF'\nprint(1)\nEOF"
	in, _ := json.Marshal(map[string]string{"command": cmd, "description": "Run the shots script"})
	items := []txItem{
		{Kind: "tool", ID: "old", Name: "Bash", Input: json.RawMessage(`{"command":"sleep 1"}`)}, // cut off in an earlier turn
		{Kind: "text", Text: "Now the shots."},
		{Kind: "tool", ID: "a", Name: "Read", Summary: "/r/f.go", TS: 5},
		{Kind: "result", ID: "a"},
		{Kind: "tool", ID: "b", Name: "Bash", Input: in, TS: 7},
		{Kind: "tool", ID: "c", Name: "Grep", Summary: "foo"},
	}
	runs := pendingTools(items)
	if len(runs) != 2 || runs[0].ID != "b" || runs[0].Command != cmd || runs[0].What != "Run the shots script" || runs[0].TS != 7 || runs[1].What != "foo" {
		t.Fatalf("pending %+v", runs)
	}
	// agent 100; 101 a hook; 102 the command's shell (ps writes the heredoc's newlines as \012); 103 its python
	ps := `100 1 100 50 1024 claude -p go
101 100 101 1 2048 bash hooks/run.py
102 100 102 0.5 1024 /bin/bash -c source snap.sh && eval 'cd /tmp/x && python3 - <<'"'"'EOF'"'"'\012print(1)\012EOF' < /dev/null
103 102 102 150 204800 python3 -
`
	runUsage(runs, 100, parseCmdProcs(ps))
	if r := runs[0]; r.Procs != 2 || r.CPU != 151 || r.MB != 201 {
		t.Fatalf("usage %+v", r)
	}
	if runs[1].Procs != 0 {
		t.Fatalf("a Grep has no process: %+v", runs[1])
	}
	runUsage(runs, 100, nil) // ps could not run
}

// A call the stream log has and the session file does not yet still shows as running, with its command.
func TestStreamPending(t *testing.T) {
	stream := `{"type":"system","subtype":"init","session_id":"s"}
{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"a","name":"Bash","input":{"command":"ls"}}]},"parent_tool_use_id":null}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"x"}]},"parent_tool_use_id":null}
{"type":"assistant","message":{"id":"m2","content":[{"type":"tool_use","id":"b","name":"Bash","input":{"command":"swairm done x","description":"Ran swairm done"}}]},"parent_tool_use_id":null}
`
	runs := streamPending([]byte(stream))
	if len(runs) != 1 || runs[0].ID != "b" || runs[0].Command != "swairm done x" || runs[0].What != "Ran swairm done" {
		t.Fatalf("pending %+v", runs)
	}
	if runs := streamPending([]byte(strings.Repeat("x", 600<<10) + "\n" + stream)); len(runs) != 1 { // a long log: only its tail is read
		t.Fatalf("tail %+v", runs)
	}
}
