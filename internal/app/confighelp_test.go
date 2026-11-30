package app

import (
	"reflect"
	"strings"
	"testing"
)

// swairm help config names every swairm.json key, so a new setting cannot go undocumented.
func TestHelpConfigNamesEveryKey(t *testing.T) {
	out, c := sw(t, t.TempDir(), "", "help", "config")
	if c != 0 {
		t.Fatalf("help config exit %d", c)
	}
	ty := reflect.TypeOf(Config{})
	for i := 0; i < ty.NumField(); i++ {
		k, _, _ := strings.Cut(ty.Field(i).Tag.Get("json"), ",")
		if k != "" && k != "-" && !strings.Contains(out, "\n"+k+" ") {
			t.Errorf("swairm help config does not explain %q", k)
		}
	}
}
