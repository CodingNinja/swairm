//go:build !windows

package app

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A real build-shaped process tree. Run before TestMain so helpers do not build another swairm binary.
func init() {
	role := os.Getenv("SWAIRM_JOB_STOP_TEST_HELPER")
	if role == "" {
		return
	}
	dir := os.Getenv("SWAIRM_JOB_STOP_TEST_DIR")
	if role == "detached" || role == "grandchild" {
		signal.Ignore(syscall.SIGTERM)
	}
	spawn := func(child string, session bool) {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "SWAIRM_JOB_STOP_TEST_HELPER="+child)
		if session {
			detach(c)
		}
		if err := c.Start(); err != nil {
			panic(err)
		}
		go c.Wait()
	}
	switch role {
	case "root":
		spawn("ordinary", false)
		spawn("detached", true)
	case "detached":
		spawn("grandchild", false)
	}
	if err := os.WriteFile(filepath.Join(dir, role+".pid"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		panic(err)
	}
	for {
		time.Sleep(time.Hour)
	}
}

func TestJobStopCleansProcessTree(t *testing.T) {
	for _, action := range []string{"cli", "board", "restart"} {
		t.Run(action, func(t *testing.T) {
			d := newRepo(t, "")
			r := mustRepo(t, d)
			pids := filepath.Join(d, "pids")
			os.MkdirAll(pids, 0o755)
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			// An unrelated process must survive every stop.
			unrelated := exec.Command("sleep", "120")
			if err := unrelated.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { unrelated.Process.Kill(); unrelated.Wait() }()
			var runners []int
			defer func() {
				for _, pid := range runners {
					syscall.Kill(pid, syscall.SIGKILL)
				}
				files, _ := filepath.Glob(filepath.Join(pids, "*.pid"))
				for _, f := range files {
					b, _ := os.ReadFile(f)
					if pid, _ := strconv.Atoi(string(b)); pid > 1 {
						syscall.Kill(pid, syscall.SIGKILL)
					}
				}
			}()
			j, err := r.startJob("tree", []string{self}, d, false, "", "main", "", "",
				"SWAIRM_JOB_STOP_TEST_HELPER=root", "SWAIRM_JOB_STOP_TEST_DIR="+pids)
			if err != nil {
				t.Fatal(err)
			}
			runners = append(runners, j.Pid)
			old := map[int]string{j.Pid: "runner"}
			for _, role := range []string{"root", "ordinary", "detached", "grandchild"} {
				deadline := time.Now().Add(10 * time.Second)
				for {
					b, _ := os.ReadFile(filepath.Join(pids, role+".pid"))
					if pid, _ := strconv.Atoi(string(b)); pid > 1 {
						old[pid] = role
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s did not start", role)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			switch action {
			case "cli":
				out, c := sw(t, d, "", "run", "--stop", "tree")
				if c != 0 || !strings.Contains(out, "STOPPED job:tree") {
					t.Fatalf("stop: %d %s", c, out)
				}
			case "board":
				if out := r.stopJobByOwner(j); out != "STOPPED job:tree" {
					t.Fatal(out)
				}
			case "restart":
				if _, err := r.restartJobByOwner(j); err != nil {
					t.Fatal(err)
				}
				next, _ := r.job("tree")
				runners = append(runners, next.Pid)
				defer func() { sw(t, d, "", "run", "--stop", "tree") }()
				if next.Pid == j.Pid || !next.running() {
					t.Fatal("restart did not launch a new runner")
				}
			}
			ps, err := jobProcesses()
			if err != nil {
				t.Fatal(err)
			}
			for pid, role := range old {
				if p, ok := ps[pid]; ok && !strings.HasPrefix(p.state, "Z") {
					t.Errorf("%s process %d survived %s", role, pid, action)
				}
			}
			if !alive(unrelated.Process.Pid) {
				t.Fatal("stopped an unrelated process")
			}
			if action != "restart" {
				ended, _ := r.job("tree")
				if ended.Ended.IsZero() || ended.Exit == 0 || ended.running() {
					t.Fatalf("stop did not record a failed end: %+v", ended)
				}
			}
		})
	}
}

func TestJobStopRejectsUnsafePIDs(t *testing.T) {
	for _, pid := range []int{-1, 0, 1, os.Getpid()} {
		t.Run(fmt.Sprint(pid), func(t *testing.T) {
			if err := stopJobProcess(pid); err == nil {
				t.Fatal("unsafe pid accepted")
			}
		})
	}
}
