//go:build !windows

package app

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type jobProcess struct {
	parent, group int
	state, start  string
}

// Read identities as well as ancestry: after TERM, a parent can disappear and its PID can be reused.
func jobProcesses() (map[int]jobProcess, error) {
	b, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,lstart=").Output()
	if err != nil {
		return nil, fmt.Errorf("read job processes: %w", err)
	}
	ps := map[int]jobProcess{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 9 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		parent, e2 := strconv.Atoi(f[1])
		group, e3 := strconv.Atoi(f[2])
		if e1 == nil && e2 == nil && e3 == nil {
			ps[pid] = jobProcess{parent, group, f[3], strings.Join(f[4:], " ")}
		}
	}
	if len(ps) == 0 {
		return nil, fmt.Errorf("read job processes: ps returned no process identities")
	}
	return ps, nil
}

// stopJobProcess stops the whole job, including descendants in separate process groups or sessions.
// Capture them before signalling the runner: otherwise they become orphans and their ancestry is lost.
// Unlike stopPid (also used for daemon restarts), a job stop waits and kills survivors after a short grace.
func stopJobProcess(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("refusing to stop invalid job pid %d", pid)
	}
	ps, err := jobProcesses()
	if err != nil {
		return err
	}
	root, ok := ps[pid]
	if !ok {
		return nil
	}
	known := map[int]jobProcess{pid: root}
	groups := map[int]bool{}
	term := map[int]bool{}
	deadline := time.Now().Add(2 * time.Second)
	for {
		for group := range groups {
			if leader, exists := ps[group]; exists && leader.start != known[group].start {
				delete(groups, group) // the old group ended and its leader's PID was reused
			}
		}
		// Keep finding children while their parents still exist, plus members of groups this job started.
		for changed := true; changed; {
			changed = false
			for id, p := range ps {
				old, tracked := known[id]
				if tracked && old.start != p.start {
					continue
				}
				parent, child := known[p.parent]
				if !tracked && !groups[p.group] && !(child && ps[p.parent].start == parent.start) {
					continue
				}
				if id <= 1 || id == os.Getpid() {
					return fmt.Errorf("refusing to stop process %d in job tree", id)
				}
				if !tracked {
					known[id], changed = p, true
				}
				if p.group == id && !groups[id] {
					groups[id], changed = true, true
				}
			}
		}
		left := 0
		for id, old := range known {
			p, exists := ps[id]
			if !exists || p.start != old.start || strings.HasPrefix(p.state, "Z") {
				continue // a zombie has stopped; its parent or init will reap it
			}
			left++
			sig := syscall.SIGTERM
			if time.Now().After(deadline) {
				sig = syscall.SIGKILL
			} else if term[id] {
				continue
			}
			if err := syscall.Kill(id, sig); err != nil && err != syscall.ESRCH {
				return fmt.Errorf("stop job process %d: %w", id, err)
			}
			term[id] = true
		}
		if left == 0 {
			return nil
		}
		if time.Now().After(deadline.Add(2 * time.Second)) {
			return fmt.Errorf("job pid %d still has %d processes stopping", pid, left)
		}
		time.Sleep(50 * time.Millisecond)
		ps, err = jobProcesses()
		if err != nil {
			return err
		}
	}
}
