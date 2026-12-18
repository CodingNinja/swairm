package app

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The Week meter reads the plan's limits with Claude Code's login, never with an expired one, and keeps its last
// numbers when a read fails.
func TestPlanQuota(t *testing.T) {
	var hits atomic.Int32
	status := http.StatusOK
	body := `{"five_hour":null,"seven_day":{"utilization":67.0,"resets_at":"2026-12-06T01:00:00.201479+00:00"},"seven_day_opus":null}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("anthropic-beta") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	tok, exp := "tok", time.Now().Add(time.Hour)
	oldURL, oldLogin := quotaURL, claudeLogin
	quotaURL, claudeLogin = srv.URL, func() (string, time.Time) { return tok, exp }
	defer func() { quotaURL, claudeLogin, quotaNow = oldURL, oldLogin, nil }()

	now := time.Now()
	readQuota(now)
	q := usageFor("x").Quota
	if q == nil || q.Week == nil || q.Week.Used != 67 || q.Session != nil || q.Err != "" || !q.At.Equal(now) {
		t.Fatalf("first read: %+v", q)
	}
	if want := time.Date(2026, 12, 6, 1, 0, 0, 201479000, time.UTC); !q.Week.Resets.Equal(want) {
		t.Fatalf("resets %v, want %v", q.Week.Resets, want)
	}

	// The precise figure, to a tenth of a percent, where the reply has one.
	body = `{"five_hour":null,"seven_day":{"utilization":83.0,"utilization_precise":82.6,"resets_at":"2026-12-06T01:00:00+00:00"}}`
	readQuota(now)
	if q := quotaView(); q.Week == nil || q.Week.Used != 82.6 {
		t.Fatalf("with a precise figure: %+v", q)
	}

	// The five-hour limit, when the plan has one.
	body = `{"five_hour":{"utilization":12.5,"resets_at":"2026-11-30T14:00:00+00:00"},"seven_day":{"utilization":70,"resets_at":"2026-12-06T01:00:00+00:00"}}`
	readQuota(now)
	if q := quotaView(); q.Session == nil || q.Session.Used != 12.5 || q.Week.Used != 70 {
		t.Fatalf("with a session limit: %+v", q)
	}

	// A refused read keeps the numbers and says why.
	status = http.StatusTooManyRequests
	readQuota(now.Add(time.Minute))
	if q := quotaView(); q.Week.Used != 70 || !q.At.Equal(now) || q.Err == "" {
		t.Fatalf("after a refused read: %+v", q)
	}

	// An expired login is not sent: Claude Code renews it.
	status, exp = http.StatusOK, now.Add(-time.Minute)
	n := hits.Load()
	readQuota(now)
	if hits.Load() != n {
		t.Fatal("an expired login was sent")
	}
	if q := quotaView(); q.Week.Used != 70 || q.Err == "" {
		t.Fatalf("after an expired login: %+v", q)
	}

	// No login: no meter.
	tok = ""
	readQuota(now)
	if q := usageFor("x").Quota; q != nil {
		t.Fatalf("without a login: %+v", q)
	}
}
