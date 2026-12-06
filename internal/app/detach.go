package app

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Work a job detached from itself. A test started its project's pipeline, which starts each chained run with
// setsid and lets its starter exit, so the run's parent became pid 1 and it sat in a session of its own: neither a
// descendant of the job nor in its process group. The job's own tree waited on a pipe at 0% CPU, the stuck watcher
// reported a 35-minute heavy job at "cpu 0%", and its investigator tried to stop it; only a permission check kept
// 35 minutes of work alive.
//
// The environment is the one thing that survives setsid, a double fork and re-parenting, so a job's command runs
// with jobPidVar set to the job's pid (cmdJobChild). A process whose parent is gone (pid 1, or not in the snapshot)
// and whose environment carries the mark is counted with that job, with everything under it, wherever usage, the
// board, the load accounting and the watcher add a job up. Only such orphans are read, each once while it runs.

// jobPidVar names the job a process belongs to by the job's pid.
const jobPidVar = "SWAIRM_JOB_PID"

type markSeen struct {
	start time.Time // when the process started, to tell a reused pid apart
	job   int       // the job pid its environment names; 0 for none
}

var (
	marksMu sync.Mutex
	marked  = map[int]markSeen{} // every orphan read so far that still runs, by pid

	// envMarks reads the jobPidVar of each pid (0 where it has none or cannot be read). A variable so a test can
	// count the reads.
	envMarks = readEnvMarks
)

// detached are the orphans that carry root's mark and started no earlier than root: a reused pid never adopts a
// run that outlived an earlier job.
func (p *procTable) detached(root int) []int {
	p.marksOnce.Do(p.readMarks)
	var out []int
	ra, rok := p.age[root]
	for _, pid := range p.marks[root] {
		if a, ok := p.age[pid]; !rok || !ok || a <= ra+1 {
			out = append(out, pid)
		}
	}
	return out
}

// readMarks fills marks from the orphans in the snapshot, reading only those not read before. A process whose age
// ps did not print is skipped: without its start a reused pid could not be told apart.
func (p *procTable) readMarks() {
	p.marks = map[int][]int{}
	marksMu.Lock()
	defer marksMu.Unlock()
	var unread []int
	now := map[int]time.Time{}
	for pid, pp := range p.parent {
		a, ok := p.age[pid]
		if pid <= 1 || !ok {
			continue
		}
		if _, there := p.cpu[pp]; pp != 1 && there {
			continue
		}
		start := p.at.Add(-time.Duration(a * float64(time.Second)))
		now[pid] = start
		if m, ok := marked[pid]; ok && absDur(m.start.Sub(start)) < 2*time.Second {
			continue
		}
		unread = append(unread, pid)
	}
	if len(unread) > 0 {
		got := envMarks(unread)
		for _, pid := range unread {
			marked[pid] = markSeen{start: now[pid], job: got[pid]}
		}
	}
	for pid, m := range marked {
		if _, ok := now[pid]; !ok {
			delete(marked, pid)
		} else if m.job > 1 {
			p.marks[m.job] = append(p.marks[m.job], pid)
		}
	}
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// readEnvMarks reads the mark from each process's environment: /proc on Linux, one ps -E call elsewhere (macOS
// shows the environment of the user's own processes after the command).
func readEnvMarks(pids []int) map[int]int {
	out := map[int]int{}
	if runtime.GOOS == "linux" {
		for _, pid := range pids {
			b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			for _, kv := range bytes.Split(b, []byte{0}) {
				if v, ok := bytes.CutPrefix(kv, []byte(jobPidVar+"=")); ok {
					out[pid], _ = strconv.Atoi(string(v))
				}
			}
		}
		return out
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	b, _ := exec.Command("ps", "-E", "-ww", "-o", "pid=,command=", "-p", strings.Join(list, ",")).Output()
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		for _, w := range f[1:] {
			if v, ok := strings.CutPrefix(w, jobPidVar+"="); ok {
				out[pid], _ = strconv.Atoi(v)
			}
		}
	}
	return out
}
