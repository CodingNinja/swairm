package app

import (
	"slices"
	"testing"
)

func TestBoardName(t *testing.T) {
	s := func(v string) *string { return &v }
	for _, c := range []struct {
		set  *string
		dev  bool
		want string
	}{
		{nil, false, "swairm"}, {nil, true, "swairm-dev"},
		{s(""), false, ""}, {s("off"), true, ""}, {s("  "), false, ""},
		{s("board"), false, "board"}, {s("board"), true, "board-dev"},
	} {
		if got := boardName(c.set, c.dev); got != c.want {
			t.Errorf("boardName(%v, %v) = %q, want %q", c.set, c.dev, got, c.want)
		}
	}
}

func TestBerthArgs(t *testing.T) {
	want := []string{"/b/berth", "proxy", "swairm", "8770", "--desc", boardDescription, "--icon", boardIcon}
	if got := berthArgs("/b/berth", "swairm", 8770); !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	for _, c := range []struct {
		bin, name string
		port      int
	}{{"", "swairm", 8770}, {"/b/berth", "", 8770}, {"/b/berth", "swairm", 0}} {
		if got := berthArgs(c.bin, c.name, c.port); got != nil {
			t.Errorf("berthArgs(%v) = %v, want nothing", c, got)
		}
	}
}
