package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// One-line task descriptions for the board's Build view. On a Mac with Apple Intelligence the daemon asks the
// on-device model (a small Swift helper it compiles once) to describe each ticket the Build view shows, a few at
// a time, in the background, and keeps each answer until the title or brief changes. Until then (or on a machine
// without the model) the tile says it is waiting for one. Nothing leaves the machine.

//go:embed summarize.swift
var summarizeSrc []byte

const (
	summaryBatch = 4 // tickets per run of the helper: the model takes seconds to half a minute each
)

var errNoModel = errors.New("Apple's on-device model is not available (Apple Intelligence off, or not macOS 26)")

func summaryKey(t *Ticket) string {
	h := sha256.Sum256([]byte(t.Title + "\n" + t.Brief))
	return hex.EncodeToString(h[:8])
}

func (r *Repo) summaries() map[string]string {
	m := map[string]string{}
	readJSON(r.p("summaries.json"), &m)
	return m
}

// needSummary is the queue of unfinished tickets with no description yet: building and in review first, then
// ready, then the rest, each by priority.
func (r *Repo) needSummary(n int) []*Ticket {
	ts := r.all()
	idx := byID(ts)
	have := r.summaries()
	rank := func(t *Ticket) int {
		switch shown(t, idx) {
		case Building, InReview:
			return 0
		case "ready":
			return 1
		}
		return 2
	}
	var q []*Ticket
	for _, t := range ts {
		if _, ok := have[summaryKey(t)]; !ok && strings.TrimSpace(t.Brief) != "" && t.State != Landed && t.State != Cancelled {
			q = append(q, t)
		}
	}
	sort.SliceStable(q, func(i, j int) bool {
		if a, b := rank(q[i]), rank(q[j]); a != b {
			return a < b
		}
		return prio(q[i]) < prio(q[j])
	})
	return q[:min(n, len(q))]
}

// saveSummaries adds new descriptions and drops those of briefs that changed or tickets that are gone. A ticket
// the model gave nothing for is kept as "" so it is not asked again.
func (r *Repo) saveSummaries(asked []*Ticket, got map[string]string) {
	f := r.p("summaries.json")
	withLock(f+".lock", func() error {
		keep := map[string]bool{}
		for _, t := range r.all() {
			keep[summaryKey(t)] = true
		}
		m := r.summaries()
		for _, t := range asked {
			k := summaryKey(t)
			m[k] = oneLine(got[k], 300)
		}
		for k := range m {
			if !keep[k] {
				delete(m, k)
			}
		}
		return writeJSON(f, m)
	})
}

// summarizeLoop runs in the daemon: a few tickets each pass, one helper at a time for the whole machine.
func summarizeLoop(e *Env, stop chan struct{}) {
	if runtime.GOOS != "darwin" || os.Getenv("SWAIRM_NO_SUMMARY") != "" {
		return
	}
	wait := 15 * time.Second
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		wait = 30 * time.Second
		bin, err := summarizerBin()
		if err != nil {
			e.say("WARN no AI task descriptions: %v", err)
			wait = time.Hour
			continue
		}
		for dir := range registeredRepos() {
			r, err := openRepoQuiet(dir)
			if err != nil {
				continue
			}
			todo := r.needSummary(summaryBatch)
			if len(todo) == 0 {
				continue
			}
			got, err := runSummarizer(bin, todo)
			if err != nil {
				e.say("WARN task descriptions: %v", err)
				wait = time.Hour
				break
			}
			r.saveSummaries(todo, got)
		}
	}
}

// summarizerBin compiles the helper into the machine directory, again whenever its source changes.
func summarizerBin() (string, error) {
	dir := filepath.Join(machineHome(), "bin")
	bin := filepath.Join(dir, "swairm-summarize")
	h := sha256.Sum256(summarizeSrc)
	stamp := hex.EncodeToString(h[:8])
	if b, err := os.ReadFile(bin + ".src"); err == nil && strings.TrimSpace(string(b)) == stamp {
		if _, err := os.Stat(bin); err == nil {
			return bin, nil
		}
	}
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		return "", fmt.Errorf("no swiftc (install the Xcode command line tools)")
	}
	os.MkdirAll(dir, 0o755)
	src := filepath.Join(dir, "summarize.swift")
	if err := os.WriteFile(src, summarizeSrc, 0o644); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	tmp := fmt.Sprintf("%s.tmp%d", bin, os.Getpid())
	if out, err := exec.CommandContext(ctx, swiftc, "-O", "-parse-as-library", "-o", tmp, src).CombinedOutput(); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("compiling the summary helper: %v %s", err, lastLines(string(out), 3))
	}
	if err := os.Rename(tmp, bin); err != nil {
		return "", err
	}
	os.WriteFile(bin+".src", []byte(stamp+"\n"), 0o644)
	return bin, nil
}

// runSummarizer describes the tickets, keyed by summaryKey.
func runSummarizer(bin string, ts []*Ticket) (map[string]string, error) {
	type item struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	var in []item
	for _, t := range ts {
		in = append(in, item{summaryKey(t), clip("Title: "+t.Title+"\n\nBrief:\n"+t.Brief, 6000)})
	}
	b, _ := json.Marshal(in)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, bin)
	c.Stdin = bytes.NewReader(b)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if c.ProcessState != nil && c.ProcessState.ExitCode() == 2 {
		return nil, errNoModel
	}
	if err != nil {
		return nil, fmt.Errorf("summary helper: %v %s", err, lastLines(stderr.String(), 2))
	}
	got := map[string]string{}
	if err := json.Unmarshal(out, &got); err != nil {
		return nil, fmt.Errorf("summary helper output: %v", err)
	}
	return got, nil
}
