package app

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
)

// The board's Settings window: every setting of the project's swairm.json and of the machine, with its help, its
// type, the value in effect and the value as written. Saving runs swairm config with the keys that changed, so the
// same checks and messages hold as on the command line.

// settingType tells the board how to edit a setting.
type settingType struct {
	Kind     string          `json:"kind"`               // text, int, bool, list, map, object
	Choices  []string        `json:"choices,omitempty"`  // text: the only values it takes
	Elem     *settingType    `json:"elem,omitempty"`     // map: its values' type
	Fields   []settingField  `json:"fields,omitempty"`   // object: its parts
	Keys     []string        `json:"keys,omitempty"`     // map: the keys swairm knows
	Checks   []notifyTag     `json:"checks,omitempty"`   // checks: the boxes, each with its group and what it means
	Profiles []notifyProfile `json:"profiles,omitempty"` // checks: named sets of boxes, picked in one click
}

type settingField struct {
	Key  string      `json:"key"`
	Type settingType `json:"type"`
}

type settingView struct {
	Key     string          `json:"key"`
	Machine bool            `json:"machine,omitempty"`
	Help    string          `json:"help"`
	Type    settingType     `json:"type"`
	Value   json.RawMessage `json:"value"`         // in effect
	Raw     json.RawMessage `json:"raw,omitempty"` // as written in its file; absent: its default
}

type settingsView struct {
	Repo     string        `json:"repo,omitempty"` // "" under All projects: the machine's settings only
	Notes    []string      `json:"notes,omitempty"`
	Settings []settingView `json:"settings"`
}

// settingChoices and settingKeys: the values a text setting takes, and the keys a map setting knows.
var (
	settingChoices = map[string][]string{"merge_strategy": mergeStrategies, "gate_mode": gateModes}
	settingKeys    = map[string][]string{"agent_models": {"builder", "reviewer", "conductor", "investigator", "answerer", "merger"}}
	// settingChecks: a list setting edited as boxes to tick, and the only values it takes.
	settingChecks   = map[string][]notifyTag{"notify_tags": notifyTags}
	settingProfiles = map[string][]notifyProfile{"notify_tags": notifyProfiles}
)

func typeOfSetting(t reflect.Type) settingType {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return settingType{Kind: "text"}
	case reflect.Int, reflect.Int64:
		return settingType{Kind: "int"}
	case reflect.Bool:
		return settingType{Kind: "bool"}
	case reflect.Slice:
		return settingType{Kind: "list"}
	case reflect.Map:
		e := typeOfSetting(t.Elem())
		return settingType{Kind: "map", Elem: &e}
	case reflect.Struct:
		st := settingType{Kind: "object"}
		for i := 0; i < t.NumField(); i++ {
			if k := jsonKey(t.Field(i)); k != "" {
				st.Fields = append(st.Fields, settingField{k, typeOfSetting(t.Field(i).Type)})
			}
		}
		return st
	}
	return settingType{Kind: "text"}
}

// settingHelp is each key's text in configHelp, its wrapped lines joined.
func settingHelp() map[string]string {
	help := map[string]string{}
	key := ""
	for _, l := range strings.Split(configHelp, "\n") {
		switch f := strings.Fields(l); {
		case len(f) == 0:
		case strings.HasPrefix(l, " ") && key != "":
			help[key] += " " + strings.TrimSpace(l)
		case len(f) > 1 && len(l) > 15 && l[14] == ' ':
			key = f[0]
			help[key] = strings.TrimSpace(l[len(f[0]):])
		default:
			key = ""
		}
	}
	return help
}

// settingsOf is what the Settings window shows: r nil is the machine's settings only.
func settingsOf(r *Repo) settingsView {
	v := settingsView{}
	notes := func(out string) {
		for _, l := range strings.Split(out, "\n") {
			for _, w := range []string{"BROKEN ", "UNKNOWN ", "IGNORED ", "NOTE "} {
				if strings.HasPrefix(l, w) {
					v.Notes = append(v.Notes, strings.TrimSpace(l))
				}
			}
		}
	}
	mraw, err := rawConfig(machineConfigFile())
	if err != nil {
		mraw = map[string]json.RawMessage{}
	}
	eff := effective(machineConfig())
	rraw := map[string]json.RawMessage{}
	var own *Repo
	if r != nil {
		c := *r // the cached repository serves other requests: read swairm.json as it is now on a copy
		c.Cfg = loadConfig(r.Main)
		own, v.Repo = &c, r.Name()
		if rraw, err = rawConfig(repoConfigFile(own)); err != nil {
			rraw = map[string]json.RawMessage{}
		}
		for k, x := range effective(own.Cfg) {
			eff[k] = x
		}
		if own.Cfg.Conduct == nil {
			eff["conduct"] = json.RawMessage("true")
		}
	}
	var buf strings.Builder
	showConfig(&Env{Out: &buf}, own, nil)
	notes(buf.String())
	help := settingHelp()
	for _, s := range settings() {
		if r == nil && !s.machine {
			continue
		}
		t := typeOfSetting(s.typ)
		t.Choices, t.Keys = settingChoices[s.key], settingKeys[s.key]
		if s.key == "spread" {
			t.Keys = peerNames()
		}
		if c, ok := settingChecks[s.key]; ok {
			t.Kind, t.Checks, t.Profiles = "checks", c, settingProfiles[s.key]
		}
		sv := settingView{Key: s.key, Machine: s.machine, Help: help[s.key], Type: t, Value: eff[s.key]}
		if s.machine {
			sv.Raw = mraw[s.key]
		} else {
			sv.Raw = rraw[s.key]
		}
		v.Settings = append(v.Settings, sv)
	}
	return v
}

// reopen replaces the board's cached repository with one that has read swairm.json again: the cached one keeps
// the settings it was opened with, and other requests may be reading them.
func reopen(r *Repo) {
	repoMu.Lock()
	for dir, c := range repoCache {
		if c == r {
			if nr, err := openRepo(dir); err == nil {
				repoCache[dir] = nr
			}
		}
	}
	repoMu.Unlock()
	forget(r)
}

// settingsRoutes: GET /api/config shows the settings, POST /api/config sets some as swairm config key=value does.
func settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, req *http.Request) {
		var r *Repo
		if n := req.URL.Query().Get("repo"); n != allRepos {
			var err error
			if r, _, err = repoByName(n); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(settingsOf(r))
	})
	mux.HandleFunc("POST /api/config", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Swairm") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Repo string   `json:"repo"`
			Set  []string `json:"set"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || len(in.Set) == 0 {
			http.Error(w, "repo and set (key=value, ...) are required", http.StatusBadRequest)
			return
		}
		var keys []string
		for _, s := range in.Set {
			k, _, ok := strings.Cut(s, "=")
			if !ok || k == "" || strings.HasPrefix(s, "-") {
				http.Error(w, "each change is key=value: "+s, http.StatusBadRequest)
				return
			}
			if callerOf(req).Name != "" && strings.HasPrefix(k, "rc") { // Remote Control is each machine's own to set
				http.Error(w, "forbidden: a machine sets its own "+k, http.StatusForbidden)
				return
			}
			keys = append(keys, k)
		}
		var r, own *Repo
		cwd := ""
		if in.Repo != allRepos {
			var err error
			if r, _, err = repoByName(in.Repo); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			c := *r
			own, cwd = &c, r.Main
		}
		var buf strings.Builder
		code := setConfig(&Env{Out: &buf, Cwd: cwd, As: "human"}, own, in.Set)
		out := strings.TrimSpace(buf.String())
		if code != 0 {
			http.Error(w, out, http.StatusConflict)
			return
		}
		if r != nil {
			r.event("SETTINGS %s (set on the board)", strings.Join(keys, ", "))
			reopen(r)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"out": out, "settings": settingsOf(r)})
	})
}
