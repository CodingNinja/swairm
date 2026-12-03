package app

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// Check output belongs to an attempt, so a retry never overwrites its transcript.
type checkLogRun struct {
	ID     string         `json:"id"`
	TS     int64          `json:"ts"`
	Commit string         `json:"commit"`
	Pid    int            `json:"pid"`
	Checks []checkLogStep `json:"checks"`
}

type checkLogStep struct {
	Check
	State     string `json:"state"`
	Started   int64  `json:"started,omitempty"`
	Ended     int64  `json:"ended,omitempty"`
	Exit      int    `json:"exit"`
	Log       string `json:"log,omitempty"`
	Output    string `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (r *Repo) agentCheckLogs(a Agent) []checkLogRun {
	if a.Ticket == "" {
		return nil
	}
	files, _ := filepath.Glob(r.p("runs", a.Ticket, "attempt-*", "run.json"))
	var runs []checkLogRun
	for _, f := range files {
		var run checkLogRun
		if readJSON(f, &run) != nil || run.TS < a.Started.UnixMilli() || !a.Ended.IsZero() && run.TS > a.Ended.UnixMilli() {
			continue
		}
		for i := range run.Checks {
			c := &run.Checks[i]
			if (c.State == "running" || c.State == "pending") && !alive(run.Pid) {
				c.State = "interrupted"
			}
			if c.Log == "" {
				continue
			}
			c.Output, c.Truncated = checkLogTail(filepath.Join(filepath.Dir(f), c.Log))
		}
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].TS < runs[j].TS })
	return runs
}

// Poll only the tail; the full output remains available through the log link.
func checkLogTail(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", false
	}
	off := max(0, fi.Size()-64<<10)
	b, _ := io.ReadAll(io.NewSectionReader(f, off, fi.Size()-off))
	if off > 0 {
		for len(b) > 0 && b[0]&0xC0 == 0x80 {
			b = b[1:]
		}
	}
	return string(b), off > 0
}

func newCheckLogRun(t *Ticket, commit, dir string) checkLogRun {
	run := checkLogRun{ID: filepath.Base(dir), TS: time.Now().UnixMilli(), Commit: commit, Pid: os.Getpid()}
	for i, c := range t.Accept {
		state, log := "pending", ""
		if c.Run == "" {
			state = "manual"
		} else {
			log = strconv.Itoa(i+1) + ".log"
		}
		run.Checks = append(run.Checks, checkLogStep{Check: c, State: state, Log: log})
	}
	return run
}
