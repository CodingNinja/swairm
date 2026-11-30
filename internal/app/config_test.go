package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Every machine setting and every part of stuck is explained too, and swairm config lists every key it explains.
func TestConfigListsEverySetting(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	help, _ := sw(t, t.TempDir(), "", "help", "config")
	for _, ty := range []reflect.Type{reflect.TypeOf(MachineConfig{}), reflect.TypeOf(StuckCfg{})} {
		for i := 0; i < ty.NumField(); i++ {
			if k := jsonKey(ty.Field(i)); k != "" && !strings.Contains(help, k) {
				t.Errorf("swairm help config does not explain %q", k)
			}
		}
	}
	d := newRepo(t, "")
	out, c := sw(t, d, "", "config")
	must(t, "CONFIG swairm.json", out, c)
	if n := len(settings()); n != reflect.TypeOf(Config{}).NumField()+reflect.TypeOf(MachineConfig{}).NumField() {
		t.Errorf("settings() has %d keys: some key is missing from swairm help config", n)
	}
	for _, s := range settings() {
		if !strings.Contains(out, "\n"+s.key+" ") {
			t.Errorf("swairm config does not list %q:\n%s", s.key, out)
		}
	}
	must(t, "lanes           3", out, c)
	must(t, "heavy_slots     3", out, c)
	must(t, "machine default", out, c)
}

// swairm config key=value writes the repository's swairm.json, keeps the keys it does not know, and a key= puts the
// default back; a part of an object setting is set alone. The running supervisor sees the change.
func TestConfigSetsRepositorySettings(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"lanes": 2, "custom": {"x": 1}, "stuck": {"save": 90}}`)
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	out, c := sw(t, d, "", "config", "lanes=5", "stuck.job=45", "shared=a.lock, gen/**", "env.GOFLAGS=-mod=mod", "base=1")
	must(t, "SET lanes=5 (swairm.json)", out, c)
	must(t, `SET stuck.job=45`, out, c)
	must(t, "NEXT commit swairm.json", out, c)
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(filepath.Join(d, "swairm.json"))), &m); err != nil {
		t.Fatal(err)
	}
	if m["custom"] == nil || m["lanes"] != 5.0 || m["base"] != "1" {
		t.Fatalf("swairm.json lost or mistyped a key: %v", m)
	}
	cfg := loadConfig(d)
	if cfg.Lanes != 5 || cfg.Stuck.Job != 45 || cfg.Stuck.Save != 90 || cfg.Env["GOFLAGS"] != "-mod=mod" ||
		!reflect.DeepEqual(cfg.Shared, []string{"a.lock", "gen/**"}) {
		t.Fatalf("settings not in effect: %+v", cfg)
	}
	// The daemon keeps r open: it rereads swairm.json once it has changed.
	os.Chtimes(filepath.Join(d, "swairm.json"), time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	r.freshConfig()
	if r.Cfg.Lanes != 5 {
		t.Fatalf("an open repository did not reread swairm.json: lanes %d", r.Cfg.Lanes)
	}

	out, c = sw(t, d, "", "config", "lanes=", "stuck.job=")
	must(t, "UNSET lanes (swairm.json): back to its default", out, c)
	out, c = sw(t, d, "", "config", "lanes", "stuck")
	must(t, "lanes           3", out, c)
	if strings.Contains(out, `"job":45`) || !strings.Contains(out, `"save":90`) {
		t.Fatalf("stuck.job= should drop only job:\n%s", out)
	}

	// A wrong type changes nothing; an unknown key or part is refused; a value that cannot be used is pointed out.
	before := readFile(filepath.Join(d, "swairm.json"))
	out, c = sw(t, d, "", "config", "max_tries=6", "lanes=many")
	must(t, "BAD lanes: wants a whole number", out, c)
	if c == 0 || readFile(filepath.Join(d, "swairm.json")) != before {
		t.Fatalf("a bad value must change nothing (exit %d)", c)
	}
	out, c = sw(t, d, "", "config", "lane=4")
	must(t, `UNKNOWN setting "lane"`, out, c)
	out, c = sw(t, d, "", "config", "stuck.jobs=4")
	must(t, "stuck has no part", out, c)
	out, c = sw(t, d, "", "config", "gate_at=25:00")
	must(t, "NOTE gate_at=\"25:00\" cannot be used: in effect 03:00", out, c)
	out, c = sw(t, d, "", "config")
	must(t, "UNKNOWN custom in swairm.json: ignored", out, c)
}

// A machine setting goes to the machine's config.json, whatever repository it is set from, and also outside one.
func TestConfigSetsMachineSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SWAIRM_HOME", home)
	t.Setenv("SWAIRM_PORT", "")
	d := newRepo(t, `{"board_port": 9000}`)
	out, c := sw(t, d, "", "config", "heavy_slots=5", "board_port=8800")
	must(t, "SET heavy_slots=5 (machine)", out, c)
	if strings.Contains(out, "NEXT commit") {
		t.Fatalf("a machine setting has nothing to commit:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(d, "swairm.json")); err != nil || strings.Contains(readFile(filepath.Join(d, "swairm.json")), "heavy") {
		t.Fatalf("a machine setting must not go to swairm.json")
	}
	if m := machineConfig(); m.HeavySlots != 5 || m.BoardPort != 8800 || boardPort() != 8800 {
		t.Fatalf("machine settings not in effect: %+v", m)
	}
	out, c = sw(t, d, "", "config")
	must(t, "IGNORED board_port in swairm.json: a machine setting", out, c)
	outside := t.TempDir()
	out, c = sw(t, outside, "", "config")
	must(t, "heavy_slots     5", out, c)
	if strings.Contains(out, "lanes") {
		t.Fatalf("outside a repository only machine settings show:\n%s", out)
	}
	out, c = sw(t, outside, "", "config", "lanes=4")
	must(t, "a repository setting", out, c)
	out, c = sw(t, outside, "", "config", "heavy_slots=", "board_port=")
	must(t, "UNSET heavy_slots (machine)", out, c)
	if _, err := os.Stat(filepath.Join(home, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("an empty machine config.json should be removed")
	}
}
