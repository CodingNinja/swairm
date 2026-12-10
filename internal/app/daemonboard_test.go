package app

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The development binary's board is one port up, so its daemon never takes the installed one's; SWAIRM_PORT wins.
func TestPickBoardPort(t *testing.T) {
	for _, c := range []struct {
		setting int
		dev     bool
		env     string
		want    int
	}{
		{8770, false, "", 8770},
		{8770, true, "", 8771},
		{9000, true, "", 9001},
		{8770, true, "8772", 8772},
		{8770, false, "8772", 8772},
	} {
		if got := pickBoardPort(c.setting, c.dev, c.env); got != c.want {
			t.Errorf("pickBoardPort(%d, %v, %q) = %d, want %d", c.setting, c.dev, c.env, got, c.want)
		}
	}
}

// A daemon whose board port is taken when it starts supervises without a board, says why in daemon.json, status
// and doctor, and serves the board as soon as the port is free; it lets the port go when it stops.
func TestDaemonServesBoardOncePortIsFree(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	old := boardRetry
	boardRetry = 50 * time.Millisecond
	t.Cleanup(func() { boardRetry = old })
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := held.Addr().(*net.TCPAddr).Port
	stop := make(chan struct{})
	var log bytes.Buffer
	var mu sync.Mutex
	done := make(chan int)
	go func() { done <- runDaemon(&Env{Out: &lockedWriter{w: &log, mu: &mu}}, port, stop) }()
	stopped := false
	stopDaemon := func() {
		if !stopped {
			stopped = true
			close(stop)
			<-done
		}
	}
	defer stopDaemon()
	logged := func() string { mu.Lock(); defer mu.Unlock(); return log.String() }
	var info daemonInfo
	waitUntil(t, "daemon.json written", func() bool { info = daemonInfo{}; return readJSON(daemonFile(), &info) == nil && info.Pid != 0 })
	if info.Unserved == "" || info.Port != port {
		t.Fatalf("daemon.json must say the board is not served on %d: %+v", port, info)
	}
	if l := logged(); !strings.Contains(l, "no board: ") || strings.Contains(l, "board http") {
		t.Fatalf("the daemon's start line must say it has no board, not give its address:\n%s", l)
	}
	var out bytes.Buffer
	cmdDaemon(&Env{Out: &out}, []string{"--status"})
	if !strings.Contains(out.String(), "no board: ") {
		t.Fatalf("daemon --status must say there is no board: %s", out.String())
	}
	out.Reset()
	machineChecks(&Env{Out: &out}, false, func(string, ...any) {})
	if !strings.Contains(out.String(), "WARN the daemon serves no board") || !strings.Contains(out.String(), fmt.Sprintf("port %d", port)) {
		t.Fatalf("doctor must warn that the board is not served and name the port:\n%s", out.String())
	}

	held.Close()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitUntil(t, "board served once the port is free", func() bool {
		resp, err := http.Get(base + "/api/ping")
		if err == nil {
			resp.Body.Close()
		}
		return err == nil && resp.StatusCode == 200
	})
	waitUntil(t, "daemon.json without the error", func() bool { info = daemonInfo{}; return readJSON(daemonFile(), &info) == nil && info.Unserved == "" })
	if !strings.Contains(logged(), "BOARD served at "+base) {
		t.Fatalf("the daemon must say when its board comes up:\n%s", logged())
	}
	out.Reset()
	machineChecks(&Env{Out: &out}, false, func(string, ...any) {})
	if strings.Contains(out.String(), "serves no board") {
		t.Fatalf("doctor still warns after the board is served:\n%s", out.String())
	}
	stopDaemon()
	if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		t.Fatalf("the daemon must let its port go when it stops: %v", err)
	} else {
		ln.Close()
	}
}

// waitUntil fails the test if ok is not true within 10 seconds.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting: %s", what)
		}
	}
}
