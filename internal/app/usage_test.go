package app

import (
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestVMStatUsedMB(t *testing.T) {
	out := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                    22025.
Pages wired down:                             440629.
Pages purgeable:                                 660.
"Translation faults":                   389872597759.
Anonymous pages:                              984664.
Pages occupied by compressor:                 351310.
`
	// (984664 - 660 + 440629 + 351310) pages of 16 KB
	if got, want := vmStatUsedMB(out), 1775943*16384>>20; got != want {
		t.Fatalf("used %d MB, want %d", got, want)
	}
	if vmStatUsedMB("") != 0 {
		t.Fatal("no output reads as unknown")
	}
}

// A project's share counts its agents, what they started and its jobs; every project's share counts each process
// once; the machine counts every process; only the last usageKeep samples are kept. The rows of what makes up a
// share add up to it: a job under an agent counts in the agent's row, and a job of its own has a row.
func TestUsageShares(t *testing.T) {
	usageMu.Lock()
	usageHist = nil
	usageMu.Unlock()
	// pid ppid pgid cpu rss(KB): agent 10 runs a build 11; agent 20 in another project; 30 is not swairm's
	p := parseProcs(`10 1 10 100 102400
11 10 11 300 204800
20 1 20 50 51200
30 1 30 250 1024
`)
	ag := func(pid int, name string) usageRoot { return usageRoot{pid, "agent", name, "T1"} }
	for i := 0; i < usageKeep+5; i++ {
		recordUsage(p, 8192, map[string][]usageRoot{"one": {ag(10, "b1"), {11, "job", "build", "T1"}, {99, "job", "gone", ""}},
			"two": {ag(20, "b2"), {10, "job", "check", "T2"}}})
	}
	cores := runtime.NumCPU()
	v := usageFor("one")
	if len(v.CPU) != usageKeep || len(v.SysCPU) != usageKeep {
		t.Fatalf("kept %d samples, want %d", len(v.CPU), usageKeep)
	}
	if v.Now != [4]int{700, 400, 8192, 300} {
		t.Fatalf("one: now %v, want machine 700%% and 400%% of a core, 8192 MB and 300 MB", v.Now)
	}
	if want := min(100, (100*400+cores*50)/(cores*100)); v.CPU[0] != want {
		t.Fatalf("one: cpu %d%% of the machine, want %d", v.CPU[0], want)
	}
	if all := usageFor(allRepos); all.Now[1] != 450 || all.Now[3] != 350 {
		t.Fatalf("every project: %v, want 450%% and 350 MB (agent 10 counted once)", all.Now)
	}
	if len(v.Parts) != 1 || v.Parts[0] != (usagePart{Kind: "agent", Name: "b1", For: "T1", CPU: 400, MB: 300, Procs: 2}) {
		t.Fatalf("one: parts %+v, want agent b1 with its build, and no row for the job under it or the one not running", v.Parts)
	}
	if two := usageFor("two"); len(two.Parts) != 2 || two.Parts[1].Name != "check" || two.Parts[1].CPU != 400 {
		t.Fatalf("two: parts %+v, want agent b2, then job check", two.Parts)
	}
	all := usageFor(allRepos)
	sum := 0
	for _, x := range all.Parts {
		sum += x.CPU
		if x.Repo == "" {
			t.Fatalf("every project: part %+v has no project", x)
		}
	}
	if sum != all.Now[1] {
		t.Fatalf("every project: parts add up to %d, the share is %d", sum, all.Now[1])
	}
	if none := usageFor("gone"); none.Now[1] != 0 || none.Now[0] != 700 {
		t.Fatalf("unknown project: %v, want the machine and no share", none.Now)
	}
	w := httptest.NewRecorder()
	boardHandler().ServeHTTP(w, httptest.NewRequest("GET", "/api/usage?repo=one", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"now":[700,400,8192,300]`) {
		t.Fatalf("GET /api/usage: %d %s", w.Code, w.Body.String())
	}
}

// A project's share also counts what works inside its folder without being under an agent or a job: the owner's
// own session and what it started (wherever that works), a build whose parent has ended. A process under another
// one in the folder is not listed again, one in a ticket's worktree is listed for the ticket, a folder registered
// inside another keeps its own, and a folder that only begins with the same letters is not the project's.
func TestUsageCountsProgramsInTheFolder(t *testing.T) {
	usageMu.Lock()
	usageHist = nil
	usageMu.Unlock()
	// pid ppid pgid cpu rss(KB)
	p := parseProcs(`10 1 10 100 102400
11 10 11 300 204800
40 1 40 20 51200
41 40 41 30 10240
42 40 42 5 1024
43 1 43 2 1024
50 1 50 60 20480
60 1 60 10 2048
70 1 70 250 1024
80 1 80 1 1024
`)
	at := map[int]procDir{
		10: {"/r/one/.worktrees/T1", "1.2.3"},  // an agent
		11: {"/r/one/.worktrees/T1/web", "sh"}, // its build
		40: {"/r/one", "1.2.3"},                // the owner's session of the agent's program
		41: {"/tmp/x", "browser"},              // what the session started, working elsewhere
		42: {"/r/one/docs", "sh"},
		43: {"/r/one", "1.2.3"},               // a second session
		50: {"/r/one/.worktrees/T1", "build"}, // left running by a hook: its parent has ended
		60: {"/r/one/inner/src", "sh"},        // a repository registered inside the first
		70: {"/elsewhere", "other"},
		80: {"/r/one-more", "other"},
		99: {"/r/one", "gone"}, // no longer running
	}
	got := programRoots(p, at, map[string]string{"/r/one": "one", "/r/one/inner": "inner"}, map[string]string{"1.2.3": "agent"})
	want := map[string][]usageRoot{
		"one":   {{10, "program", "agent", "T1"}, {40, "program", "agent", ""}, {43, "program", "agent", ""}, {50, "program", "build", "T1"}},
		"inner": {{60, "program", "sh", ""}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("programs %+v, want %+v", got, want)
	}
	roots := map[string][]usageRoot{"one": {{10, "agent", "b1", "T1"}}}
	for name, rs := range got {
		roots[name] = append(roots[name], rs...)
	}
	recordUsage(p, 8192, roots)
	v := usageFor("one")
	rows := []usagePart{
		{Kind: "agent", Name: "b1", For: "T1", CPU: 400, MB: 300, Procs: 2},
		{Kind: "program", Name: "agent", CPU: 57, MB: 62, Procs: 4}, // both sessions and what the first started, one row
		{Kind: "program", Name: "build", For: "T1", CPU: 60, MB: 20, Procs: 1},
	}
	if !reflect.DeepEqual(v.Parts, rows) {
		t.Fatalf("one: parts %+v, want %+v", v.Parts, rows)
	}
	if v.Now[1] != 517 || v.Now[3] != 382 {
		t.Fatalf("one: share %d%% and %d MB, want the rows' 517%% and 382 MB", v.Now[1], v.Now[3])
	}
	if all := usageFor(allRepos); all.Now[1] != 527 || all.Now[3] != 384 || len(all.Parts) != 4 {
		t.Fatalf("every project: %v with %d rows, want 527%%, 384 MB and 4 rows", all.Now, len(all.Parts))
	}
}

func TestParseLsofDirs(t *testing.T) {
	got := parseLsofDirs("p12\ncCode Helper (Plugin)\nfcwd\nn/r/one\np13\ncsh\nfcwd\nn/\np14\ncodd\nfcwd\nnno such place\n")
	want := map[int]procDir{12: {"/r/one", "Code Helper (Plugin)"}, 13: {"/", "sh"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read %+v, want %+v", got, want)
	}
}

// The working directory of a real process is read from the machine.
func TestReadDirsFindsARunningProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("working directories are read on macOS and Linux")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sleep", "60")
	c.Dir = dir
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	got := readDirs(readProcs())[c.Process.Pid]
	if got != (procDir{dir, "sleep"}) {
		t.Fatalf("pid %d: %+v, want it in %s as sleep", c.Process.Pid, got, dir)
	}
}
