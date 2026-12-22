package cmd

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/LukasSelin/doppel/internal/parser"
)

// Three storage backends chosen by a custom tag, plus a copy of one of their
// methods in another package. The backends' pairs are refused and logged as
// such, including the ones between differently named functions; the copy next
// door is a duplicate somebody can merge, and stays.
func TestBuildTagAlternativesAreNotPaired(t *testing.T) {
	const body = `(xs []int, limit int) (int, error) {
	total := 0
	for i, x := range xs {
		if x < 0 {
			return 0, errors.New("negative")
		}
		if i > limit {
			break
		}
		total += x * i
	}
	return total, nil
}
`
	root := t.TempDir()
	write := func(path, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	backend := func(tag, extra string) string {
		return "//go:build " + tag + "\n\npackage store\n\nimport \"errors\"\n\nfunc Sum" + body + "\nfunc " + extra + body
	}
	write("store/a.go", backend("fast", "weigh"))
	write("store/b.go", backend("small", "score"))
	write("store/c.go", backend("!fast && !small", "rate"))
	write("other/other.go", "package other\n\nimport \"errors\"\n\nfunc Total"+body)
	// Unrelated bodies, so the shared labels are not corpus-universal.
	for _, name := range []string{"x", "y", "z", "w"} {
		write("fill/"+name+".go", "package fill\n\nfunc "+name+"(m map[string]string, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \""+name+"\"\n\t}\n\treturn v + k\n}\n")
	}

	p := Params{Threshold: 0.5, MinNodes: 16, ChannelK: 20, TestsMode: "exclude", Generated: "exclude", KeepDropped: true}
	res, err := analyze(root, p, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	file := func(i int) string { return parser.RelSlash(root, res.Units[i].File) }
	backends := map[string]bool{"store/a.go": true, "store/b.go": true, "store/c.go": true}
	across := func(a, b int) bool {
		return backends[file(a)] && backends[file(b)] && file(a) != file(b)
	}
	kept := 0
	for _, pr := range res.Pairs {
		a, b := pr.AIdx, pr.BIdx
		if across(a, b) {
			t.Errorf("%s (%s) paired with %s (%s): no build holds both", res.Units[a].Name, file(a), res.Units[b].Name, file(b))
		}
		if (file(a) == "other/other.go") != (file(b) == "other/other.go") {
			kept++
		}
	}
	if kept == 0 {
		t.Error("the copy in another package lost its pairs")
	}
	sameName, otherName := 0, 0
	for _, d := range res.Dropped {
		a, b := d.Pair.AIdx, d.Pair.BIdx
		if !across(a, b) {
			continue
		}
		if d.Reason != dropCrossBuildTarget {
			t.Errorf("%s against %s dropped as %q, want %q", res.Units[a].Name, res.Units[b].Name, d.Reason, dropCrossBuildTarget)
		}
		if res.Units[a].Name == res.Units[b].Name {
			sameName++
		} else {
			otherName++
		}
	}
	if sameName == 0 || otherName == 0 {
		t.Errorf("dropped %d same-named and %d differently named backend pairs, want some of each", sameName, otherName)
	}
}
