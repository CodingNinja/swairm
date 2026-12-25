package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
)

// `swairm mcp --stdio` serves the MCP tools to a client on this machine, such as a Claude session, which starts it
// and speaks over its stdin and stdout: no address, no token, and the HTTP server stays as it is (decision 0093).

// mcpVia is the transport a call came over. Over HTTP the caller may be an agent in the cloud; over stdio it is a
// session on this machine, whose own approval prompt the owner answers.
type mcpVia int

const (
	mcpHTTP mcpVia = iota
	mcpStdio
)

// mcpConfirmTool runs what the owner agrees to with a tap. Only over stdio: the mark that asks for the tap is kept
// by the client, and an agent in the cloud may hold the HTTP address with a client that does not keep it.
const mcpConfirmTool = "swairm_confirm"

const mcpConfirmAllowed = `only ["config","key=value"] (one or more key=value; key= for the default) and ["rc","off"]`

var mcpConfirmEntry = map[string]any{
	"name": mcpConfirmTool,
	"description": "Change a project's or this machine's swairm settings, or turn Remote Control off, once the owner agrees: " +
		"they are asked each time. args is " + mcpConfirmAllowed + `. The swairm tool's ["config"] reads the settings, ["help","config"] explains them.`,
	"inputSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"project": map[string]any{"type": "string", "description": "the project's name, from projects; may be left out when there is one"},
			"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 2},
		},
		"required": []string{"args"},
	},
	// Claude Code then shows the whole question instead of a one-tap approve.
	"_meta": map[string]any{"anthropic/requiresUserInteraction": true},
}

// tools: what tools/list answers over this transport.
func (v mcpVia) tools() []map[string]any {
	if v == mcpStdio {
		return append(slices.Clone(mcpTools), mcpConfirmEntry)
	}
	return mcpTools
}

// mcpConfirm runs one of the commands that need the owner's agreement, which the client has asked for by now.
func mcpConfirm(ctx context.Context, project string, args []string) (string, bool) {
	ok := slices.Equal(args, []string{"rc", "off"})
	if len(args) > 1 && args[0] == "config" {
		ok = !slices.ContainsFunc(args[1:], func(a string) bool {
			return strings.HasPrefix(a, "-") || strings.Index(a, "=") < 1
		})
	}
	if !ok {
		return "NOT ALLOWED: " + mcpConfirmTool + " takes " + mcpConfirmAllowed, true
	}
	r, msg := mcpRepo(project)
	if r == nil {
		return msg, true
	}
	return mcpExec(ctx, r, args, "")
}

// dropCaches forgets the repositories and states this process has read. The daemon keeps them fresh for the board;
// a stdio server only reads them when asked, perhaps hours apart, and must not answer with the last time's.
func dropCaches() {
	repoMu.Lock()
	clear(repoCache)
	repoMu.Unlock()
	stateCache.Clear()
}

// serveMCPStdio answers one JSON-RPC message a line until in closes, each request on its own goroutine so a slow
// command holds up nothing, and returns once those already asked are answered. out carries replies only.
func serveMCPStdio(in io.Reader, out io.Writer) int {
	var mu sync.Mutex
	reply := func(id json.RawMessage, res any, rerr *mcpError) {
		mu.Lock()
		defer mu.Unlock()
		mcpWrite(out, id, res, rerr)
	}
	var asked sync.WaitGroup
	defer asked.Wait()
	lines := bufio.NewReader(in)
	for {
		line, err := lines.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var m mcpMessage
			if json.Unmarshal(line, &m) != nil || line[0] != '{' {
				reply(nil, nil, &mcpError{-32700, "one JSON-RPC message per line"})
			} else if len(m.ID) > 0 {
				asked.Go(func() {
					res, rerr := mcpCall(context.Background(), mcpStdio, m.Method, m.Params)
					reply(m.ID, res, rerr)
				})
			}
		}
		if err == io.EOF {
			return 0
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "swairm mcp --stdio:", err)
			return 1
		}
	}
}
