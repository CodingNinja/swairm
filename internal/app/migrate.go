package app

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed kitexport.py
var kitExport []byte

// kitDirs are where the old bash/Python kit may live (before and after the move-in).
func kitDirs() []string {
	h, _ := os.UserHomeDir()
	return []string{filepath.Join(h, ".claude", "skills", "swairm", "kit"), filepath.Join(h, ".claude", "swairm-kit-archive", "kit")}
}

var tierModel = map[string]string{"easy": "haiku", "standard": "sonnet", "hard": "opus", "extreme": "opus"}

// modelFor turns a kit tier name into a model; anything else passes through.
func modelFor(m string) string {
	if v, ok := tierModel[m]; ok {
		return v
	}
	return m
}

// kitJobs lists the kit's job supervisors still alive in this repository (they hide from ps as "Python -").
func (r *Repo) kitJobs() []string {
	var out []string
	es, _ := os.ReadDir(filepath.Join(r.Common, "agent-jobs"))
	for _, d := range es {
		var pid int
		if _, err := fmt.Sscan(readFile(filepath.Join(r.Common, "agent-jobs", d.Name(), "sup.pid")), &pid); err == nil && alive(pid) {
			out = append(out, fmt.Sprintf("%s (pid %d)", d.Name(), pid))
		}
	}
	return out
}

// cmdMigrate moves a repository from the kit: tickets with their exact states, open questions, worktrees kept,
// the kit's commit hook removed. It changes nothing in the kit's own state, so it can be run again.
func cmdMigrate(e *Env, r *Repo, args []string) int {
	kit, dry := "", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--finish":
			return migrateFinish(e, r)
		case "--kit":
			if i+1 < len(args) {
				kit = args[i+1]
				i++
			}
		case "--dry-run":
			dry = true
		default:
			return e.usage("migrate [--dry-run] [--kit DIR]   ·   migrate --finish (delete the kit backup once you have checked)")
		}
	}
	if kit == "" {
		for _, d := range kitDirs() {
			if fileExists(filepath.Join(d, "_lib.py")) {
				kit = d
				break
			}
		}
	}
	if kit == "" {
		return e.fail(fmt.Errorf("the old kit was not found (looked in %s); pass --kit", strings.Join(kitDirs(), ", ")))
	}
	if fileExists(r.p("migrated")) && !dry {
		e.say("ALREADY MIGRATED (%s). Running it again would overwrite newer state.", readFile(r.p("migrated")))
		return 0
	}
	if !fileExists(filepath.Join(r.Common, "swairm")) {
		e.say("NOTHING to migrate: no kit state in %s", r.Common)
		return 0
	}
	if jobs := r.kitJobs(); len(jobs) > 0 {
		e.say("BUSY the kit's jobs still run here: %s. Stop them (kill the pids) and run migrate again.", strings.Join(jobs, ", "))
		if !dry {
			return 1
		}
	}
	tmp, err := os.MkdirTemp("", "swairm-migrate")
	if err != nil {
		return e.fail(err)
	}
	defer os.RemoveAll(tmp)
	script := filepath.Join(tmp, "kitexport.py")
	os.WriteFile(script, kitExport, 0o644)
	c := exec.Command("python3", script, kit)
	c.Dir = r.Main
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return e.fail(fmt.Errorf("kit export failed: %v %s", err, lastLines(errb.String(), 8)))
	}
	var ex struct {
		Base      string           `json:"base"`
		Tickets   []map[string]any `json:"tickets"`
		Questions []map[string]any `json:"questions"`
	}
	if err := json.Unmarshal(out.Bytes(), &ex); err != nil {
		return e.fail(fmt.Errorf("kit export: %v", err))
	}
	count := map[string]int{}
	var oldCmds []string
	for _, raw := range ex.Tickets {
		b, _ := json.Marshal(raw)
		var t Ticket
		if err := json.Unmarshal(b, &t); err != nil {
			e.say("SKIP %v: %v", raw["id"], err)
			continue
		}
		if t.Model == "" {
			t.Model = str(raw["tier"])
		}
		t.Model = modelFor(t.Model)
		if t.Milestone == "" {
			t.Milestone = strings.ToUpper(strings.SplitN(t.ID, "-", 2)[0])
		}
		for _, k := range []string{"kit_state", "kit_landed", "kit_bounces", "kit_why", "kit_branch", "kit_handoff", "src", "slug", "type", "size", "relates", "spec", "know", "gate", "covers", "tests_for"} {
			if v, ok := raw[k]; !ok || v == nil || v == "" || v == false || fmt.Sprint(v) == "[]" || fmt.Sprint(v) == "0" {
				delete(t.Extra, k)
			}
		}
		for _, k := range []string{"kit_state", "kit_landed", "kit_bounces", "kit_why", "kit_branch", "kit_handoff"} {
			delete(t.Extra, k)
		}
		ks := str(raw["kit_state"])
		switch ks {
		case "landed":
			t.State, t.Commit = Landed, str(raw["kit_landed"])
		case "cancelled":
			t.State = Cancelled
		case "held", "escalated":
			t.State = Hold
			t.HoldReason = "held in the kit"
			if why := str(raw["hold"]); why != "" && why != "true" {
				t.HoldReason = "held in the kit: " + why
			}
		case "submitted", "accepted":
			t.State = InReview
		default: // ready, backlog, building, blocked, bounced: open; a kept worktree is resumed by the next builder
			t.State = Open
		}
		if n, _ := raw["kit_bounces"].(float64); n > 0 {
			t.Bounces = int(n)
			if why := str(raw["kit_why"]); why != "" && ks == "bounced" {
				t.Bounce = why
			}
		}
		for _, k := range []string{"hold", "hold_by", "last_attempt"} {
			if v := str(raw[k]); v != "" && v != "false" && t.State != Landed && t.State != Cancelled {
				t.Log = append(t.Log, Note{At: time.Now(), Text: "kit " + k + ": " + v})
			}
		}
		if raw["kit_handoff"] == true && t.State != Landed {
			t.Log = append(t.Log, Note{At: time.Now(), Text: "migrated from the kit: read handoffs/" + t.ID + ".md first"})
		}
		count[t.State]++
		if t.State != Landed && t.State != Cancelled && kitWords.MatchString(t.Brief) {
			oldCmds = append(oldCmds, t.ID)
		}
		if dry {
			continue
		}
		if err := r.addTicket(&t, true); err != nil {
			e.say("SKIP %s: %v", t.ID, err)
		} else if t.State == Landed {
			r.update(t.ID, func(x *Ticket) error { x.State, x.Commit = Landed, t.Commit; return nil })
		} else {
			r.update(t.ID, func(x *Ticket) error { x.State = t.State; return nil })
		}
	}
	nq := 0
	for _, q := range ex.Questions {
		to := str(q["to"])
		switch to {
		case "po":
			to = "human"
		case "pm", "architect", "senior", "git", "lead", "leaddev", "qa":
			to = "conductor"
		}
		if !dry {
			n, _ := r.next("question")
			writeJSON(r.p("questions", fmt.Sprintf("%06d.json", n)), Question{N: n, At: time.Now(), From: str(q["from"]), To: to,
				Text: str(q["text"]), Default: str(q["default"])})
		}
		nq++
	}
	hooks := mustGit(r.Main, "config", "core.hooksPath")
	if strings.Contains(hooks, "swairm/kit") && !dry {
		git(r.Main, "config", "--unset", "core.hooksPath")
	}
	verb := "MIGRATED"
	if dry {
		verb = "WOULD MIGRATE"
	}
	e.say("%s %s: %d tickets (%d landed, %d open, %d review, %d hold, %d cancelled), %d open questions%s",
		verb, r.Name(), len(ex.Tickets), count[Landed], count[Open], count[InReview], count[Hold], count[Cancelled], nq,
		map[bool]string{true: "; the kit's commit hook removed"}[strings.Contains(hooks, "swairm/kit") && !dry])
	if len(oldCmds) > 0 {
		e.say("CHECK %d open tickets name old kit commands or roles in their brief (rewrite them): %s", len(oldCmds), strings.Join(oldCmds, " "))
	}
	if dry {
		return 0
	}
	r.event("MIGRATED from the kit: %d tickets", len(ex.Tickets))
	r.fillLandedAt(r.landedWithoutTime())
	os.WriteFile(r.p("migrated"), []byte(time.Now().Format(time.RFC3339)), 0o644)
	r.removeKitTraces(e)
	if err := os.Rename(filepath.Join(r.Common, "swairm"), filepath.Join(r.Common, "swairm-kit-old")); err != nil {
		e.say("WARN could not move the kit state aside: %v", err)
	} else {
		e.say("BACKUP the kit's state is in %s until swairm migrate --finish", filepath.Join(r.Common, "swairm-kit-old"))
	}
	r.suggestConfig(e)
	return 0
}

var kitWords = regexp.MustCompile(`\b(architect|senior|steward|ask --to|swairm (scope|tell|claim|submit|accept)|job (start|wait|watch)|tools/agents)\b`)

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// removeKitTraces deletes what the kit left in the repository outside its state dir.
func (r *Repo) removeKitTraces(e *Env) {
	n := 0
	es, _ := os.ReadDir(filepath.Join(r.Main, ".worktrees"))
	for _, d := range es {
		wt := filepath.Join(r.Main, ".worktrees", d.Name())
		if strings.HasPrefix(d.Name(), "_gate-") || d.Name() == "_gate" && !fileExists(r.p("gate.json")) {
			if _, err := git(r.Main, "worktree", "remove", "--force", wt); err == nil {
				n++
			}
			continue
		}
		for _, f := range []string{".agent-task", ".agent-scope", ".agent-ask", ".land.log"} {
			if os.Remove(filepath.Join(wt, f)) == nil {
				n++
			}
		}
	}
	ex := filepath.Join(r.Common, "info", "exclude")
	if b, err := os.ReadFile(ex); err == nil {
		var keep []string
		for _, l := range strings.Split(string(b), "\n") {
			switch strings.TrimSpace(l) {
			case ".agent-task", ".agent-scope", ".agent-ask", ".land.log", "/.agent-task", "/.agent-scope", "/.agent-ask", "/.land.log":
				n++
				continue
			}
			keep = append(keep, l)
		}
		os.WriteFile(ex, []byte(strings.Join(keep, "\n")), 0o644)
	}
	// The kit's state outside .git/swairm, including the older vendored kit's.
	old, _ := filepath.Glob(filepath.Join(r.Common, "land-*.first.log"))
	wtJobs, _ := filepath.Glob(filepath.Join(r.Common, "worktrees", "*", "agent-jobs"))
	for _, f := range append(append(old, wtJobs...), "agent-jobs", "agent-inbox", "agent-pause", "agent-red", "agent-land.msg") {
		if !filepath.IsAbs(f) {
			f = filepath.Join(r.Common, f)
		}
		if fileExists(f) && os.RemoveAll(f) == nil {
			n++
		}
	}
	git(r.Main, "worktree", "prune")
	e.say("REMOVED %d kit files, gate checkouts and exclude lines", n)
}

// suggestConfig writes the new swairm.json next to the state (the team commits it): kit-only keys dropped.
func (r *Repo) suggestConfig(e *Env) {
	var old map[string]any
	if readJSON(filepath.Join(r.Main, "swairm.json"), &old) != nil {
		return
	}
	nw := map[string]any{}
	if v := str(old["full_gate"]); v != "" {
		nw["gate"] = v
	} else if v := str(old["gate"]); v != "" {
		nw["gate"] = v
	}
	var shared []string
	for _, k := range []string{"union", "regenerate"} {
		if l, ok := old[k].([]any); ok {
			for _, x := range l {
				if m, ok := x.(map[string]any); ok {
					shared = append(shared, str(m["glob"]))
				} else {
					shared = append(shared, str(x))
				}
			}
		}
	}
	if len(shared) > 0 {
		nw["shared"] = shared
	}
	for _, k := range []string{"brief_common", "know_cmd", "base", "stale_minutes"} {
		if v, ok := old[k]; ok {
			nw[k] = v
		}
	}
	p := r.p("swairm.json.new")
	writeJSON(p, nw)
	e.say("CONFIG suggested new swairm.json (kit-only keys dropped): %s", p)
	if b, _ := json.Marshal(nw["brief_common"]); kitWords.Match(b) || bytes.Contains(b, []byte("swairm job")) || bytes.Contains(b, []byte("slot run")) {
		e.say("CHECK its brief_common still names old kit commands or roles: rewrite it")
	}
}

func migrateFinish(e *Env, r *Repo) int {
	old := filepath.Join(r.Common, "swairm-kit-old")
	if !fileExists(r.p("migrated")) {
		e.say("REFUSED this repository has not been migrated yet: swairm migrate")
		return 1
	}
	if !fileExists(old) {
		e.say("DONE nothing left of the kit here")
		return 0
	}
	if err := os.RemoveAll(old); err != nil {
		return e.fail(err)
	}
	e.say("FINISHED the kit's old state is deleted")
	return 0
}

func (r *Repo) landedWithoutTime() []*Ticket {
	var out []*Ticket
	for _, t := range r.all() {
		if t.State == Landed && t.LandedAt.IsZero() && t.Commit != "" {
			out = append(out, t)
		}
	}
	return out
}

// fillLandedAt sets each ticket's landing time from its commit's date.
func (r *Repo) fillLandedAt(ts []*Ticket) {
	when := map[string]time.Time{}
	out, _ := git(r.Main, "log", "--all", "--format=%H %cI")
	for _, l := range strings.Split(out, "\n") {
		if h, d, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			if at, err := time.Parse(time.RFC3339, d); err == nil {
				when[h] = at
			}
		}
	}
	for _, t := range ts {
		at, ok := when[t.Commit]
		if !ok {
			for h, a := range when { // a short sha
				if strings.HasPrefix(h, t.Commit) {
					at, ok = a, true
					break
				}
			}
		}
		if ok {
			r.update(t.ID, func(x *Ticket) error { x.LandedAt = at; return nil })
		}
	}
}
