package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Context limits. An agent is told to wrap up at a context size and stopped at a larger one (decision 0010). The
// size is the repository's max_context unless the agent's ticket says otherwise: the ticket's own max_context comes
// first, then type_context for its type (decision 0068). The stop grows or shrinks with it, and a raised limit
// raises the ticket's token budget by the same share: a ticket that holds more reads more on every turn.
//
// Each hand-over of the ticket multiplies its limit and its budget by handover_grow (default 4): every fresh agent
// reads the ticket and its files again, and a ticket handed over five times paid for that five times. The limit
// still holds up to three quarters of the model's window; the budget grows regardless (decision 0080).
//
// A limit above the repository's holds only on a model that can take it. The agent command reports a model's
// context window when a run ends; swairm keeps the last one it saw for each model (windows.json) and lets a ticket
// raise its limit to three quarters of it, which leaves room to hand over before the model is full. On a model
// that has not ended a run here, the repository's limit stays.

// Size is a context size in tokens on a ticket: a number, or one written short ("300k", "1.2m"). Kept as written
// until the ticket is tidied, so a ticket file with a value that cannot be read still loads.
type Size string

func (s *Size) UnmarshalJSON(b []byte) error {
	var n float64
	if json.Unmarshal(b, &n) == nil {
		*s = Size(strconv.FormatFloat(n, 'f', -1, 64))
		return nil
	}
	var str string
	if err := json.Unmarshal(b, &str); err != nil {
		return fmt.Errorf("max_context: a context size in tokens, such as 300000 or \"300k\"")
	}
	*s = Size(str)
	return nil
}

// MarshalJSON writes the size as a number.
func (s Size) MarshalJSON() ([]byte, error) {
	if n := s.Tokens(); n > 0 {
		return []byte(strconv.Itoa(n)), nil
	}
	return json.Marshal(string(s))
}

// Tokens is the size as a count, zero when none is given or it cannot be read.
func (s Size) Tokens() int {
	n, _ := parseSize(string(s))
	return n
}

// minTicketContext: the least a ticket's own limit can be. An agent holds tens of thousands of tokens before its
// first step, so a smaller limit (300 typed for 300k) would end every agent as it starts.
const minTicketContext = 50_000

func parseSize(s string) (int, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "" {
		return 0, nil
	}
	mul := 1.0
	switch {
	case strings.HasSuffix(v, "k"):
		mul, v = 1e3, strings.TrimSuffix(v, "k")
	case strings.HasSuffix(v, "m"):
		mul, v = 1e6, strings.TrimSuffix(v, "m")
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || n*mul < minTicketContext || n*mul > 1e9 {
		return 0, fmt.Errorf("REFUSED max_context %q: a context size in tokens, at least %d, such as 300000 or 300k", s, minTicketContext)
	}
	return int(n * mul), nil
}

// windowShare: a raised limit is at most this share of the model's context window (3 of 4). The default 150k is
// that share of a 200k window.
const windowShareNum, windowShareDen = 3, 4

// compactWindow is the context size every agent is started with as the point where the agent command may shorten
// the conversation by itself. The command cuts it to the model's own window, so swairm's limits always act first,
// whatever the ticket's limit.
const compactWindow = 1_000_000

// ctxLimits is what holds for one agent: the context size at which it is told to wrap up, the one at which it is
// stopped, and its ticket's token budget. Asked is the limit its ticket or type asks for when the model cut it.
type ctxLimits struct {
	Max, Stop, Tokens int
	Asked, Window     int
}

// limits are the limits for an agent on ticket t (nil: an agent with no ticket) whose model has the given context
// window (0: not known).
func (c *Config) limits(t *Ticket, window int) ctxLimits {
	l := ctxLimits{Max: c.MaxContext, Tokens: c.TokenWarn, Window: window}
	grow := 1
	if t != nil {
		for k, n := range c.TypeContext {
			if n > 0 && t.Type != "" && slug(k) == t.Type {
				l.Max = n
			}
		}
		if n := t.MaxContext.Tokens(); n > 0 {
			l.Max = n
		}
		for i := 0; i < t.HandOvers && grow < 1<<20; i++ {
			grow *= max(c.HandoverGrowth, 1)
		}
	}
	room := max(c.MaxContext, window/windowShareDen*windowShareNum)
	if l.Max > room { // only the ticket's own ask is reported as cut, not its growth
		l.Asked, l.Max = l.Max, room
	}
	if l.Max > c.MaxContext {
		l.Tokens = scale(c.TokenWarn, l.Max, c.MaxContext)
	}
	l.Tokens *= grow
	l.Max = min(l.Max*grow, room)
	l.Stop = scale(c.StopContext, l.Max, c.MaxContext)
	return l
}

func scale(v, num, den int) int { return int(int64(v) * int64(num) / int64(max(den, 1))) }

// cutWhy says why a ticket's limit does not hold in full.
func (l ctxLimits) cutWhy(model string) string {
	if l.Asked == 0 {
		return ""
	}
	if l.Window == 0 {
		return fmt.Sprintf("its ticket asks for %dk, which holds once a run on %s has ended here and reported its context window", l.Asked/1000, cmp.Or(model, "its model"))
	}
	return fmt.Sprintf("its ticket asks for %dk, but %s holds %dk and a limit is at most three quarters of that", l.Asked/1000, cmp.Or(model, "its model"), l.Window/1000)
}

// limitNote says, as a ticket's own limit is set, how much of it holds: nothing above three quarters of the
// model's context window does. The model is the ticket's, else the builders'; a name the recorded windows do not
// list (an alias such as "sonnet") is judged by the largest window a model has reported in the repository.
func (r *Repo) limitNote(t *Ticket) string {
	asked := t.MaxContext.Tokens()
	if asked <= r.Cfg.MaxContext {
		return ""
	}
	r.seedWindows()
	wins := r.windows()
	if len(wins) == 0 {
		return fmt.Sprintf("NOTE max_context %dk holds once a run has ended here and reported its model's context window; until then %dk stays", asked/1000, r.Cfg.MaxContext/1000)
	}
	model := cmp.Or(t.Model, r.Cfg.Models["builder"])
	w, which := wins[model], model
	if w == 0 {
		which = "the largest model seen here"
		for _, n := range wins {
			w = max(w, n)
		}
	}
	if room := max(r.Cfg.MaxContext, w/windowShareDen*windowShareNum); asked > room {
		return fmt.Sprintf("NOTE max_context %dk holds up to %dk: three quarters of the %dk context window of %s", asked/1000, room/1000, w/1000, which)
	}
	return ""
}

// limitsEvery: how often a running agent's limits are read again, so a change to its ticket or to the settings
// reaches it while it runs.
const limitsEvery = 10 * time.Second

// limits are a running agent's limits. An agent already told to wrap up stays told.
func (s *supervisor) limits(x *running) ctxLimits {
	if !x.limAt.IsZero() && time.Since(x.limAt) < limitsEvery {
		return x.lim
	}
	var t *Ticket
	if x.a.Ticket != "" {
		if got, err := s.r.load(x.a.Ticket); err == nil {
			t = got
		}
	}
	x.lim, x.limAt = s.r.limitsFor(t, x.a.Model), time.Now()
	return x.lim
}

func (r *Repo) windowsFile() string { return r.p("windows.json") }

// windows is each model's context window as the agent command last reported it at the end of a run.
func (r *Repo) windows() map[string]int {
	m := map[string]int{}
	readJSON(r.windowsFile(), &m)
	return m
}

// limitsFor are the limits for an agent on ticket t running the model.
func (r *Repo) limitsFor(t *Ticket, model string) ctxLimits {
	c := r.Cfg
	return c.limits(t, r.windows()[model])
}

// learnWindows keeps the context windows a run just reported, one for each model it used.
func (r *Repo) learnWindows(seen map[string]int) {
	m, changed := r.windows(), false
	for model, n := range seen {
		if model != "" && n > 0 && m[model] != n {
			m[model], changed = n, true
		}
	}
	if changed {
		writeJSON(r.windowsFile(), m)
	}
}

// modelUse is one model's part of a run's closing usage.
type modelUse struct {
	ContextWindow int `json:"contextWindow"`
}

// windowOf picks the model's context window from a run's closing usage, which lists every model the run used.
func windowOf(usage map[string]modelUse, model string) int {
	if u, ok := usage[model]; ok {
		return u.ContextWindow
	}
	if len(usage) == 1 {
		for _, u := range usage {
			return u.ContextWindow
		}
	}
	return 0
}

// seedLogs: how many ended runs' logs are read, at most, to find the models' windows when none is recorded.
const seedLogs = 40

// seedWindows reads the models' windows from the ended runs already on disk, newest first, when a repository has
// none recorded, so a limit set today holds on a model that ran yesterday. A run's closing usage names its models,
// so a record written before agents' models were kept serves as well. The supervisor does it as it starts, and so
// does the command that sets a limit, which may run before any supervisor has.
func (r *Repo) seedWindows() {
	if len(r.windows()) > 0 {
		return
	}
	as := r.allAgents()
	sort.SliceStable(as, func(i, j int) bool { return as[i].Started.After(as[j].Started) })
	found, read := map[string]int{}, 0
	for _, a := range as {
		if a.Ended.IsZero() || found[a.Model] > 0 {
			continue
		}
		if read++; read > seedLogs {
			break
		}
		for m, n := range logWindows(a.Log) {
			if found[m] == 0 {
				found[m] = n
			}
		}
	}
	r.learnWindows(found)
}

// logWindows are the context windows an ended run's log reports: its last lines hold the usage.
func logWindows(log string) map[string]int {
	st, err := os.Stat(log)
	if err != nil {
		return nil
	}
	x := &running{a: &Agent{Log: log}, off: max(0, st.Size()-1<<20)}
	x.readLog()
	return x.wins
}
