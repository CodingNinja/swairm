package app

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An agent that ends because the API cannot be reached puts its ticket back without counting a try, does not
// pause launching, and nothing more starts until a connection to the API succeeds.
func TestOfflineAgentCostsNoTry(t *testing.T) {
	dir := t.TempDir()
	launches := filepath.Join(dir, "launches")
	fake := filepath.Join(dir, "fake-claude")
	write(t, fake, `#!/bin/bash
echo x >> `+launches+`
cat <<'EOF'
{"type":"result","total_cost_usd":0,"result":"API Error: Can't reach the API server — check your internet or DNS (ENOTFOUND)"}
EOF
exit 1
`)
	os.Chmod(fake, 0o755)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := ln.Addr().String()
	ln.Close() // nothing listens there now: the network is "down"
	oldAddr, oldRetry := apiAddr, netRetry
	apiAddr, netRetry = down, 0
	defer func() { apiAddr, netRetry = oldAddr, oldRetry }()

	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "o", "--title", "offline")
	out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "0.05")
	must(t, "OFFLINE", out, c)
	if strings.Contains(out, "PAUSED") {
		t.Fatalf("an offline ending must not pause launching:\n%s", out)
	}
	b, _ := os.ReadFile(launches)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Fatalf("want 1 launch while offline, got %d:\n%s", n, out)
	}
	r, _ := openRepo(d)
	tk, _ := r.load("o")
	if tk.State != Open || tk.Attempts != 0 || tk.NotBefore.After(time.Now()) {
		t.Fatalf("want the ticket open, no try counted, no back-off: %s attempts %d not before %v", tk.State, tk.Attempts, tk.NotBefore)
	}

	// The network comes back: the next check finds it and launching resumes.
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	apiAddr = up.Addr().String()
	var o bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &o}, 1)
	if err != nil {
		t.Fatal(err)
	}
	s.netDown = true
	if !s.online() {
		t.Fatalf("online() false with the API reachable")
	}
	must(t, "ONLINE again", o.String(), 0)

	// Other API errors are not network failures.
	if offlineResult("API Error: 529 overloaded") || offlineResult("ENOTFOUND in my test output") {
		t.Fatal("only an API error naming a network failure counts as offline")
	}
}
