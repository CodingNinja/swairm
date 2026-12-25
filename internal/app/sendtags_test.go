package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The newest release's tag comes with a project, so what reads git describe finds it on the machine that builds it.
func TestSendTakesTheReleaseTag(t *testing.T) {
	const from = "desk"
	do := func(dir string, args ...string) string {
		t.Helper()
		out, err := git(dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// stage packs the project in d for a machine that has the commits have, and stages it here at the folder to.
	// Both machines are this process, so the project goes by the other checkout's name.
	stage := func(d, to string, have []string, change func(*moveMeta)) moveMeta {
		t.Helper()
		r, err := openRepo(d)
		if err != nil {
			t.Fatal(err)
		}
		meta, file, err := r.pack("elsewhere", false, have)
		if err != nil {
			t.Fatal(err)
		}
		defer r.resume(meta.Move)
		os.Remove(file)
		meta.Name, meta.Rel, meta.Bundle = filepath.Base(to), homeRel(to), false
		if change != nil {
			change(&meta)
		}
		if file, err = r.writePack(&meta, have); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(file)
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := stageMove(from, f); err != nil {
			t.Fatal(err)
		}
		return meta
	}
	start := func(meta moveMeta) {
		t.Helper()
		if _, err := promoteMove(meta.Move); err != nil {
			t.Fatal(err)
		}
	}
	top, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", top) // a project that is new here lands below it
	place := func(name string) string { return filepath.Join(top, "swairm-projects", name) }

	d := namedRepo(t, "tagsender", `{"conduct": false}`)
	start(stage(d, place("untagged"), nil, nil))
	there := place("untagged")
	if rev(there, "main") != rev(d, "main") || do(there, "tag") != "" {
		t.Fatal("a project without tags should move as it is")
	}

	// An annotated tag, its message ending in a way a trimmed copy would lose, and an older one that stays behind.
	do(d, "tag", "v1.0")
	commitFile(t, d, "one.txt", "1\n")
	do(d, "tag", "-a", "--cleanup=verbatim", "-m", "release\n\n", "v1.1")
	commitFile(t, d, "two.txt", "2\n")
	first := place("firstsend")
	start(stage(d, first, nil, nil))
	if got := do(first, "describe", "--tags", "--abbrev=0"); got != "v1.1" || rev(first, "refs/tags/v1.1") != rev(d, "refs/tags/v1.1") || do(first, "tag") != "v1.1" {
		t.Fatalf("a first send brings the newest tag, as it is: %q of %q", got, do(first, "tag"))
	}
	do(first, "fsck", "--strict")

	// No commit is missing there: nothing is bundled, and the tag still arrives, of either kind.
	have := func(dir string) []string {
		r, err := openRepo(dir)
		if err != nil {
			t.Fatal(err)
		}
		return r.tips()
	}
	for name, cmds := range map[string][][]string{
		"rel/2.0": {{"tag", "rel/2.0"}},
		"v2.1":    {{"tag", "-a", "-m", "two", "v2.1"}},
		"v2.2":    {{"tag", "-a", "-m", "inner", "in"}, {"tag", "-a", "-m", "a tag of a tag", "v2.2", "in"}, {"tag", "-d", "in"}},
	} {
		for _, args := range cmds {
			do(d, args...)
		}
		meta := stage(d, first, have(first), nil)
		if meta.Bundle {
			t.Fatal("no commit is missing: there is nothing to bundle")
		}
		if rev(first, "refs/tags/"+name) != "" {
			t.Fatal("a move that may still be given up adds no tag")
		}
		start(meta)
		if want := rev(d, "refs/tags/"+name); want == "" || rev(first, "refs/tags/"+name) != want {
			t.Fatalf("%s should arrive when no commit is missing", name)
		}
		do(d, "tag", "-d", name) // the next one is on the same commit
	}
	do(first, "fsck", "--strict")

	// A tag of that name there stays where it is.
	do(d, "tag", "v3.0")
	do(first, "tag", "v3.0", "main~1")
	own := rev(first, "refs/tags/v3.0")
	start(stage(d, first, have(first), nil))
	if own == rev(d, "refs/tags/v3.0") || rev(first, "refs/tags/v3.0") != own {
		t.Fatal("a tag the receiver has is never moved")
	}

	// A move given up leaves no tag and the next one brings it.
	do(d, "tag", "v4.0")
	do(d, "tag", "-d", "v3.0")
	meta := stage(d, first, have(first), nil)
	r, _ := openRepo(first)
	r.dropStaged(meta.Move)
	if rev(first, "refs/tags/v4.0") != "" || do(first, "for-each-ref", "refs/swairm/incoming") != "" {
		t.Fatal("a move given up leaves nothing behind")
	}

	// What cannot be taken, and what a sender from before this sends, moves all the same.
	for name, tag := range map[string]*movedTag{
		"none":     nil,
		"bad name": {Name: "../heads/evil", SHA: rev(d, "main")},
		"no such":  {Name: "v5.0", SHA: strings.Repeat("1", 40)},
		"in way":   {Name: "rel", SHA: rev(d, "main")}, // rel/2.0 is there
		"broken":   {Name: "v5.1", SHA: strings.Repeat("2", 40), Objects: [][]byte{[]byte("no tag")}},
	} {
		before := do(first, "for-each-ref")
		start(stage(d, first, have(first), func(m *moveMeta) { m.Tag = tag }))
		if after := do(first, "for-each-ref"); after != before {
			t.Fatalf("%s: the references should be as before:\n%s\nnow\n%s", name, before, after)
		}
	}
	start(stage(d, first, have(first), nil))
	if rev(first, "refs/tags/v4.0") != rev(d, "refs/tags/v4.0") {
		t.Fatal("the tag of a move given up comes with the next one")
	}
}
