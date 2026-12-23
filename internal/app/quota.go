package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// The header's Week meter: how much of the Claude plan's weekly limit is used, read every quotaEvery from the
// endpoint Claude Code's /usage reads, with the login Claude Code keeps (the macOS keychain, else
// .credentials.json in its config folder). Swairm only reads that login: an access token that has expired is never
// refreshed here, because refreshing replaces the tokens Claude Code holds; the meter keeps its last reading and
// says so until Claude Code renews the login. No login (an API key, another agent command, another machine): no
// meter. The endpoint is not a published API, so a reply it cannot read counts as a failed read
// (decision 0034).

// quotaWindow is one limit: how much of it is used and when it starts again.
type quotaWindow struct {
	Used   float64   `json:"used"` // percent
	Resets time.Time `json:"resets"`
}

// planQuota is the latest reading.
type planQuota struct {
	Week    *quotaWindow `json:"week"`
	Session *quotaWindow `json:"session,omitempty"` // the five-hour limit, when the plan has one
	At      time.Time    `json:"at"`                // when the numbers were read
	Err     string       `json:"err,omitempty"`     // why the latest read failed; the numbers are from At
}

var (
	quotaEvery   = 10 * time.Minute
	limitedEvery = time.Minute // while the account logged in waits for its usage limit (quotaLoop)
	quotaURL     = "https://api.anthropic.com/api/oauth/usage"
	quotaMu      sync.Mutex
	quotaNow     *planQuota

	errNoLogin = errors.New("no Claude login")
)

// claudeLogin is the access token Claude Code keeps and when it expires; "" when there is none.
var claudeLogin = func() (string, time.Time) {
	var raw []byte
	if runtime.GOOS == "darwin" {
		raw, _ = exec.Command("security", "find-generic-password", "-s", "Claude Code-credentials", "-w").Output()
	}
	if len(raw) == 0 {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			home, _ := os.UserHomeDir()
			dir = filepath.Join(home, ".claude")
		}
		raw, _ = os.ReadFile(filepath.Join(dir, ".credentials.json"))
	}
	var c struct {
		OAuth struct {
			Token     string `json:"accessToken"`
			ExpiresAt int64  `json:"expiresAt"` // milliseconds
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return "", time.Time{}
	}
	return c.OAuth.Token, time.UnixMilli(c.OAuth.ExpiresAt)
}

// quotaLoop reads the plan's limits until stop is closed, keeps each reading as the account's latest (noteReading),
// and writes every repository's rows of the token log (tokenlog.go) after a reading, at most every quotaEvery.
// While the account logged in waits for its usage limit it reads every limitedEvery, so that a limit reset the owner
// uses ends the wait within a minute (decision 0091).
func quotaLoop(stop chan struct{}) {
	var logged time.Time
	for {
		now := time.Now()
		readQuota(now)
		acct := claudeAccount()
		if q := quotaView(); q != nil && q.Err == "" && q.At.Equal(now) {
			noteReading(acct, *q)
		}
		if now.Sub(logged) >= quotaEvery {
			logTokens(now)
			logged = now
		}
		wait := quotaEvery
		if now.Before(readLimit(acct).Until) {
			wait = min(wait, limitedEvery)
		}
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		if quitting.Load() {
			return
		}
	}
}

// readQuota takes one reading. A failed read keeps the last numbers and says why.
func readQuota(now time.Time) {
	q, err := fetchQuota(now)
	quotaMu.Lock()
	defer quotaMu.Unlock()
	switch {
	case errors.Is(err, errNoLogin):
		quotaNow = nil
	case err != nil:
		if quotaNow != nil {
			quotaNow.Err = err.Error()
		}
	default:
		quotaNow = &q
	}
}

func fetchQuota(now time.Time) (planQuota, error) {
	tok, exp := claudeLogin()
	if tok == "" {
		return planQuota{}, errNoLogin
	}
	if !exp.IsZero() && exp.Before(now) {
		return planQuota{}, errors.New("the Claude login has expired; Claude Code renews it when it next runs")
	}
	req, err := http.NewRequest("GET", quotaURL, nil)
	if err != nil {
		return planQuota{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "swairm")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return planQuota{}, errors.New("Anthropic could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return planQuota{}, fmt.Errorf("Anthropic answered %s", resp.Status)
	}
	// utilization is a whole percent; utilization_precise, where the reply has it, is to a tenth. The token log
	// sets each reading beside the tickets then building, and a whole percent stays the same across most
	// ten-minute readings.
	type window struct {
		Utilization float64  `json:"utilization"`
		Precise     *float64 `json:"utilization_precise"`
		ResetsAt    string   `json:"resets_at"`
	}
	var in struct {
		FiveHour *window `json:"five_hour"`
		SevenDay *window `json:"seven_day"`
	}
	if json.NewDecoder(resp.Body).Decode(&in) != nil || in.SevenDay == nil {
		return planQuota{}, errors.New("the reply had no weekly limit")
	}
	win := func(w *window) *quotaWindow {
		if w == nil {
			return nil
		}
		t, _ := time.Parse(time.RFC3339Nano, w.ResetsAt)
		used := w.Utilization
		if w.Precise != nil {
			used = *w.Precise
		}
		return &quotaWindow{Used: used, Resets: t}
	}
	return planQuota{Week: win(in.SevenDay), Session: win(in.FiveHour), At: now}, nil
}

// quotaView is a copy of the latest reading for the board; nil when there is none.
func quotaView() *planQuota {
	quotaMu.Lock()
	defer quotaMu.Unlock()
	if quotaNow == nil {
		return nil
	}
	q := *quotaNow
	return &q
}
