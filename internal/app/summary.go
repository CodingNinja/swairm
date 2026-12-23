package app

import (
	"bytes"
	"cmp"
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

// One-line task descriptions for the board's Build view, and a description for each feature that has none of its
// own. On a Mac with Apple Intelligence the daemon asks the on-device model (a small Swift helper it compiles once)
// in the background, a few at a time. A ticket's line is kept until its title or brief changes. A feature's is
// written from its title and its tickets' titles, kept in the epic's record marked as the model's, and written
// again when they change (a ticket added, moved, retitled or cancelled); a brief a person gives is never touched.
// Until then (or on a machine without the model) the board says there is none yet. Nothing leaves the machine.

//go:embed summarize.swift
var summarizeSrc []byte

const (
	summaryBatch = 4 // tickets per run of the helper: the model takes seconds to half a minute each
	featureBatch = 2 // features per run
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

// featureText is what a feature's AI description is written from, and its key: the feature's name and the titles
// of its tickets that are not cancelled. A feature with no tickets has nothing to describe ("").
func featureText(ep Epic, ts []*Ticket) (key, text string) {
	var titles []string
	for _, t := range ts {
		if t.State != Cancelled && t.Epic != "" && strings.EqualFold(t.Epic, ep.ID) {
			titles = append(titles, "- "+oneLine(t.Title, 200))
		}
	}
	if len(titles) == 0 {
		return "", ""
	}
	sort.Strings(titles)
	name := ep.Title
	if name == "" {
		name = ep.ID
	}
	text = clip("Feature name: "+name+"\n\nTicket titles:\n"+strings.Join(titles, "\n"), 6000)
	h := sha256.Sum256([]byte(text))
	return "f" + hex.EncodeToString(h[:8]), text
}

type featureJob struct{ id, name, key, text string }

// featureBrief tidies what the model wrote for a feature: no repeat of its name in front ("The Contracts feature
// lets" becomes "Lets"), at most two sentences and 40 words.
func featureBrief(s, name string) string {
	s = oneLine(s, 4000)
	n := strings.TrimSpace(name)
	for _, p := range []string{"the " + n + " feature", n + " feature", "the " + n, n} {
		if n == "" || len(p) > len(s) || !strings.EqualFold(s[:len(p)], p) {
			continue
		}
		rest := strings.TrimLeft(s[len(p):], " :,-–—")
		if l := strings.ToLower(rest); rest != "" && !strings.HasPrefix(l, "is ") && !strings.HasPrefix(l, "are ") {
			s = strings.ToUpper(rest[:1]) + rest[1:]
		}
		break
	}
	var out []string
	words := 0
	for _, sent := range strings.SplitAfter(s, ". ") {
		w := len(strings.Fields(sent))
		if len(out) == 2 || len(out) > 0 && words+w > 40 {
			break
		}
		out = append(out, sent)
		words += w
	}
	s = strings.TrimSpace(strings.Join(out, ""))
	if f := strings.Fields(s); len(f) > 40 {
		s = strings.TrimRight(strings.Join(f[:40], " "), ",;:") + "…"
	}
	return s
}

// needFeatureBrief is the features whose description the model should write: those with none first (in the order
// they were made), then those whose AI description was written from other tickets.
func (r *Repo) needFeatureBrief(n int) []featureJob {
	ts := r.all()
	var fresh, stale []featureJob
	for _, ep := range r.epics(ts) {
		if ep.BriefBy != "ai" && strings.TrimSpace(ep.Brief) != "" {
			continue // a person's
		}
		key, text := featureText(ep, ts)
		if key == "" || key == ep.BriefFrom {
			continue
		}
		if ep.Brief == "" {
			fresh = append(fresh, featureJob{ep.ID, cmp.Or(ep.Title, ep.ID), key, text})
		} else {
			stale = append(stale, featureJob{ep.ID, cmp.Or(ep.Title, ep.ID), key, text})
		}
	}
	q := append(fresh, stale...)
	return q[:min(n, len(q))]
}

// saveFeatureBriefs writes the model's descriptions into the epics' records, unless a person gave one meanwhile.
// When the model gave nothing, an earlier AI description stays and the feature is not asked again until its
// tickets change.
func (r *Repo) saveFeatureBriefs(asked []featureJob, got map[string]string) {
	for _, j := range asked {
		withLock(r.p("epics", j.id+".lock"), func() error {
			var cur Epic
			if readJSON(r.epicFile(j.id), &cur) != nil {
				cur = Epic{ID: j.id, Created: time.Now()}
			}
			if cur.BriefBy != "ai" && strings.TrimSpace(cur.Brief) != "" {
				return nil
			}
			if s := featureBrief(got[j.key], j.name); s != "" {
				cur.Brief = s
			}
			cur.BriefBy, cur.BriefFrom = "ai", j.key
			return writeJSON(r.epicFile(j.id), cur)
		})
	}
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
			if err != nil || awayDir(dir) { // one built on another machine is described there
				continue
			}
			todo, feats := r.needSummary(summaryBatch), r.needFeatureBrief(featureBatch)
			if len(todo) == 0 && len(feats) == 0 {
				continue
			}
			var in []helperItem
			for _, t := range todo {
				in = append(in, helperItem{summaryKey(t), "", clip("Title: "+t.Title+"\n\nBrief:\n"+t.Brief, 6000)})
			}
			for _, f := range feats {
				in = append(in, helperItem{f.key, "feature", f.text})
			}
			got, err := runHelper(bin, in)
			if err != nil {
				e.say("WARN AI descriptions: %v", err)
				wait = time.Hour
				break
			}
			if len(todo) > 0 {
				r.saveSummaries(todo, got)
			}
			r.saveFeatureBriefs(feats, got)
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

// helperItem is one thing for the model to describe: a ticket (kind "") or a feature.
type helperItem struct {
	ID   string `json:"id"`
	Kind string `json:"kind,omitempty"`
	Text string `json:"text"`
}

// runHelper describes the items, keyed by their ids.
func runHelper(bin string, in []helperItem) (map[string]string, error) {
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
