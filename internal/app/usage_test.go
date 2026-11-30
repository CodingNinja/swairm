package app

import (
	"net/http/httptest"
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
// once; the machine counts every process; only the last usageKeep samples are kept.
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
	for i := 0; i < usageKeep+5; i++ {
		recordUsage(p, 8192, map[string][]int{"one": {10}, "two": {20, 10}})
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
	if none := usageFor("gone"); none.Now[1] != 0 || none.Now[0] != 700 {
		t.Fatalf("unknown project: %v, want the machine and no share", none.Now)
	}
	w := httptest.NewRecorder()
	boardHandler().ServeHTTP(w, httptest.NewRequest("GET", "/api/usage?repo=one", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"now":[700,400,8192,300]`) {
		t.Fatalf("GET /api/usage: %d %s", w.Code, w.Body.String())
	}
}
