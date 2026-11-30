//go:build windows

package app

import (
	"os"
	"os/exec"
	"time"
)

// Windows: untested preview. Locks are lock directories with a stale break after 10 minutes.
func withLock(path string, fn func() error) error {
	d := path + ".d"
	for {
		if err := os.Mkdir(d, 0o755); err == nil {
			break
		}
		if st, err := os.Stat(d); err == nil && time.Since(st.ModTime()) > 10*time.Minute {
			os.Remove(d)
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer os.Remove(d)
	return fn()
}

func tryLock(path string) (*os.File, bool) {
	f, err := os.OpenFile(path+".held", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false
	}
	return f, true
}

func detach(c *exec.Cmd) {}

func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p
	return true
}

func stopPid(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}
