package app

// Remote Control on the board: what the header's Phone control shows, and its On, Off and Try again. It is the
// machine's, so it is the same whatever project is shown. A reply holds no e-mail, token or log: only what the
// server's record holds, which never does (rcserver.go).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// boardRC is the little of it every board state carries, so the header asks nothing of its own.
type boardRC struct {
	Phase   string `json:"phase"`
	Link    string `json:"link,omitempty"`
	Waiting int    `json:"waiting,omitempty"` // events in the queue for a session to be told of
}

// boardRCFull is GET /api/rc, for the control's popover.
type boardRCFull struct {
	boardRC
	Name     string    `json:"name"` // what to look for in the Claude app's Code tab
	Why      string    `json:"why,omitempty"`
	Fix      string    `json:"fix,omitempty"`
	Sessions int       `json:"sessions"`
	Watching bool      `json:"watching"` // a session is watching for what to tell the phone
	Tells    bool      `json:"tells"`    // rc_after lets a session be told at all
	Retry    time.Time `json:"retry,omitzero"`
	Machine  string    `json:"machine"`

	Also []rcMachine `json:"also,omitempty"` // the paired machines' own, as of the daemon's last look (rcpeer.go)
}

func rcBoard() boardRC {
	st := rcNow()
	b := boardRC{Phase: st.Phase}
	if st.Phase == rcOn {
		b.Link = rcLink()
	}
	if st.Phase != rcOff {
		b.Waiting = rcEventsWaiting()
	}
	return b
}

func rcEventsWaiting() (n int) {
	_ = withLock(rcEventLock(), func() error {
		for _, f := range listJSON(rcEventDir()) {
			var ev rcEvent
			if readJSON(f, &ev) != nil {
				continue
			}
			if _, state := rcLine(ev); state != rcDrop {
				n++
			}
		}
		return nil
	})
	return n
}

func rcBoardFull() boardRCFull {
	st := rcNow()
	out := boardRCFull{boardRC: rcBoard(), Name: rcName(), Why: st.Why, Fix: st.Fix, Retry: st.Retry,
		Tells: machineConfig().RCAfter >= 0, Machine: machineName()}
	if st.Name != "" {
		out.Name = st.Name
	}
	if st.Phase != rcOff {
		for _, s := range rcSessions() {
			out.Sessions++
			out.Watching = out.Watching || s.Watching
		}
	}
	return out
}

func rcRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/rc", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		out := rcBoardFull()
		if callerOf(req).Name == "" { // a paired machine asks each one itself
			out.Also = rcPeersBoard()
		}
		json.NewEncoder(w).Encode(out)
	})
	// {"on": true|false} is swairm rc on|off without a terminal; {"retry": true} tries again now.
	mux.HandleFunc("POST /api/rc", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if callerOf(req).Name != "" {
			http.Error(w, "forbidden: a machine turns its own Remote Control on and off", http.StatusForbidden)
			return
		}
		var in struct {
			On    *bool `json:"on"`
			Retry bool  `json:"retry"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.On == nil && !in.Retry {
			http.Error(w, "on or retry is required", http.StatusBadRequest)
			return
		}
		var buf bytes.Buffer
		e := &Env{Out: &buf, Cwd: machineHome(), As: "human"}
		code := 0
		switch {
		case in.Retry:
			if err := rcRetry(); err != nil {
				code = e.fail(err)
				break
			}
			ensureDaemon()
			e.say("RETRYING")
		case *in.On:
			code = cmdRC(e, []string{"on"})
		default:
			code = cmdRC(e, []string{"off"})
		}
		out, _, _ := strings.Cut(strings.TrimSpace(buf.String()), "\n")
		// NEEDS YOU is an answer, not a failure: the page then shows what is needed.
		if code != 0 && !strings.HasPrefix(out, "NEEDS YOU") {
			http.Error(w, out, http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"out": out})
	})
}
