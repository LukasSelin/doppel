package members

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/LukasSelin/doppel/internal/parser"
)

func parseTypes(t *testing.T, path, src string) []parser.TypeUnit {
	t.Helper()
	f, err := parser.ParseSourceFile(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return f.Types
}

func TestLookupSaysWhatTheTwoSidesShareAndDoNot(t *testing.T) {
	types, _ := corpus(t,
		"far/far.go", "package far\ntype Far struct { Total int; X1, X2, X3, X4 bool }",
		"near/near.go", "package near\ntype Status struct { Total int; ref string; Offset int; Action string; Extra bool }",
	)
	probe := parseTypes(t, "query.go", "package query\ntype Draft struct { Ref string; Offset int64; Total int; Action string; Mine bool }")
	l := NewLookup(types, probe, DefaultOptions())
	if l.Compared != 10 || len(l.Answers) != 1 || len(l.Answers[0].Matches) != 1 {
		t.Fatalf("compared %d, answers %+v; want 10 compared and one match", l.Compared, l.Answers)
	}
	m := l.Answers[0].Matches[0]
	if m.Type.Name != "Status" || m.Overlap < 0.5 || m.Overlap >= 1 {
		t.Errorf("match = %s at %v", m.Type.Name, m.Overlap)
	}
	want := []SharedMember{{"Ref", "string", "string"}, {"Offset", "int64", "int"}, {"Total", "int", "int"}, {"Action", "string", "string"}}
	if !reflect.DeepEqual(m.Shared, want) {
		t.Errorf("shared = %+v, want %+v", m.Shared, want)
	}
	if fmt.Sprint(m.OnlyProbe, m.OnlyMatch) != "[Mine] [Extra]" {
		t.Errorf("only here %v, only there %v", m.OnlyProbe, m.OnlyMatch)
	}
}

// ln(N/df) is 0 for a name every struct carries, so without help an exact copy
// of the only struct in a tree would score 0/0. Tests are a population a caller
// can choose, so a match in a test file is still a match.
func TestLookupFindsACopyInATreeWithOneStruct(t *testing.T) {
	src := "\ntype T struct { A, B, C int }"
	types := parseTypes(t, "a/a_test.go", "package a"+src)
	l := NewLookup(types, parseTypes(t, "query.go", "package query"+src), DefaultOptions())
	if ms := l.Answers[0].Matches; len(ms) != 1 || ms[0].Overlap != 1 {
		t.Errorf("matches = %+v, want the copy at 1", ms)
	}
}

func TestLookupTellsTooSmallFromNoMatch(t *testing.T) {
	types, _ := corpus(t)
	probes := parseTypes(t, "query.go", "package query\ntype Two struct { F0A, F0B int }\ntype New struct { P, Q, R int }")
	l := NewLookup(types, probes, DefaultOptions())
	if l.Answers[0].Names != 2 || l.Answers[1].Names != 3 {
		t.Errorf("names = %d and %d, want 2 and 3", l.Answers[0].Names, l.Answers[1].Names)
	}
	for _, a := range l.Answers {
		if len(a.Matches) != 0 {
			t.Errorf("%s matched %+v", a.Probe.Name, a.Matches)
		}
	}
}

// Probes are looked up together and never answer each other.
func TestLookupCallsManyMatchesAConvention(t *testing.T) {
	var files []string
	for i := range 11 {
		files = append(files, fmt.Sprintf("p%d/l.go", i), fmt.Sprintf("package p%d\ntype List struct { TypeMeta, ListMeta, Items int }", i))
	}
	probe := parseTypes(t, "query.go", "package query\ntype L1 struct { TypeMeta, ListMeta, Items int }\ntype L2 struct { TypeMeta, ListMeta, Items int }")
	for _, c := range []struct {
		n    int
		want bool
	}{{10, false}, {11, true}} {
		types, _ := corpus(t, slices.Clone(files[:2*c.n])...)
		for _, a := range NewLookup(types, probe, DefaultOptions()).Answers {
			if len(a.Matches) != c.n || a.Convention != c.want {
				t.Errorf("%d alike: %d matches, convention %v; want %v", c.n, len(a.Matches), a.Convention, c.want)
			}
		}
	}
}
