package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A ticket's effort and weight are the planner's guesses, never required: how long it takes to build, and how much
// CPU, memory or network it uses. Nothing schedules by them yet (IDEAS.md); they are kept so it can later start
// more small, light tickets than there are lanes when the machine is quiet (decision 0058).

// Effort is a ticket's estimated time to build: a duration such as "20m" or "2h". A bare number is minutes, in a
// file as on the command line.
type Effort string

func (e *Effort) UnmarshalJSON(b []byte) error {
	var n float64
	if json.Unmarshal(b, &n) == nil {
		*e = Effort(strconv.FormatFloat(n, 'f', -1, 64))
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("effort: a duration such as \"20m\" or a number of minutes")
	}
	*e = Effort(s)
	return nil
}

// Duration is the effort as a length of time, zero when none is given.
func (e Effort) Duration() time.Duration {
	d, _ := parseEffort(string(e))
	return d
}

func parseEffort(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, nil
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		s = strconv.FormatFloat(n, 'f', -1, 64) + "m"
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		if slices.Contains(effortLevels, s) {
			return 0, fmt.Errorf("REFUSED effort %q: how hard its agent thinks is effort_level (--effort-level %s); effort is how long it takes to build, such as 20m", s, s)
		}
		return 0, fmt.Errorf("REFUSED effort %q: how long it should take to build, such as 20m or 2h", s)
	}
	return d, nil
}

var weights = []string{"light", "medium", "heavy"}

// effortLevels are Claude Code's effort levels, a ticket's effort_level. Claude Code ignores any other word with
// only a warning in its log, so the agent would run at its default unseen: swairm refuses it instead.
var effortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// tidySizing checks a ticket's effort, effort level, weight and own context limit and writes them one way: effort
// as a duration, the effort level and weight in lower case, the limit as a number of tokens.
func tidySizing(t *Ticket) error {
	d, err := parseEffort(string(t.Effort))
	if err != nil {
		return err
	}
	t.EffortLevel = strings.ToLower(strings.TrimSpace(t.EffortLevel))
	if t.EffortLevel != "" && !slices.Contains(effortLevels, t.EffortLevel) {
		return fmt.Errorf("REFUSED effort_level %q: %s (how hard its agent thinks)", t.EffortLevel, strings.Join(effortLevels, ", "))
	}
	t.Effort = ""
	if d > 0 {
		t.Effort = Effort(effortString(d))
	}
	n, err := parseSize(string(t.MaxContext))
	if err != nil {
		return err
	}
	t.MaxContext = ""
	if n > 0 {
		t.MaxContext = Size(strconv.Itoa(n))
	}
	t.Weight = strings.ToLower(strings.TrimSpace(t.Weight))
	if t.Weight != "" && !strings.Contains(" "+strings.Join(weights, " ")+" ", " "+t.Weight+" ") {
		return fmt.Errorf("REFUSED weight %q: light, medium or heavy (how much CPU, memory or network it uses)", t.Weight)
	}
	return nil
}

// effortString is an effort in whole minutes: 45m, 2h, 1h30m.
func effortString(d time.Duration) string {
	m := int((d + time.Minute - 1) / time.Minute)
	switch {
	case m >= 60 && m%60 > 0:
		return fmt.Sprintf("%dh%dm", m/60, m%60)
	case m >= 60:
		return fmt.Sprintf("%dh", m/60)
	}
	return fmt.Sprintf("%dm", m)
}
