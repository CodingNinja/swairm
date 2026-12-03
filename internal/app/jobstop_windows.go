//go:build windows

package app

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func stopJobProcess(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("refusing to stop invalid job pid %d", pid)
	}
	// /T includes descendants; Process.Kill stops only the runner.
	out, err := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").CombinedOutput()
	if err != nil {
		return fmt.Errorf("stop job process tree: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
