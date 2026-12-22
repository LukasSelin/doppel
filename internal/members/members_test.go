package members

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/parser"
)

// corpus parses files given as path, source, path, source, and adds filler
// structs with names of their own. A name's weight is ln(N/df), so a corpus of
// two alike structs has no information in it and scores every pair 0/0.
func corpus(t *testing.T, files ...string) ([]parser.TypeUnit, []parser.CodeUnit) {
	t.Helper()
	for i := range 8 {
		files = append(files, fmt.Sprintf("filler%d/f.go", i),
			fmt.Sprintf("package filler%d\ntype Filler struct{ F%dA, F%dB, F%dC int }", i, i, i, i))
	}
	var types []parser.TypeUnit
	var units []parser.CodeUnit
	for i := 0; i < len(files); i += 2 {
		f, err := parser.ParseSourceFile(files[i], []byte(files[i+1]))
		if err != nil {
			t.Fatalf("%s: %v", files[i], err)
		}
		types = append(types, f.Types...)
		units = append(units, f.Units...)
	}
	return types, units
}

func buildModel(types []parser.TypeUnit, units []parser.CodeUnit, opt Options) *Model {
	bags := make([][]fingerprint.LabelCount, len(units))
	for i := range units {
		bags[i] = units[i].Fingerprint.WL
	}
	return Build(types, units, fingerprint.LabelWeights(bags), opt)
}

func (m *Model) names(idx []int) string {
	var out []string
	for _, i := range idx {
		out = append(out, m.Types[i].Package+"."+m.Types[i].Name)
	}
	return strings.Join(out, " ")
}

func only(t *testing.T, m *Model) Pair {
	t.Helper()
	if len(m.Pairs) != 1 {
		t.Fatalf("got %d pairs, want 1", len(m.Pairs))
	}
	return m.Pairs[0]
}

func TestOverlapIsAWeightedJaccardOverNames(t *testing.T) {
	types, units := corpus(t,
		"a/a.go", "package a\ntype A struct { EndpointID string; Addr string; Port int; OnlyA bool }",
		"b/b.go", "package b\ntype B struct { endpoint_id string; addr []string; Port int; OnlyB bool; Port_ int }",
	)
	m := buildModel(types, units, DefaultOptions())
	p := only(t, m)
	n := float64(len(m.Types)) // 10 structs: the pair and eight fillers
	shared, single := 3*math.Log(n/2), math.Log(n)
	if want := shared / (shared + 2*single); math.Abs(p.Overlap-want) > 1e-12 {
		t.Errorf("overlap = %v, want %v", p.Overlap, want)
	}
	if want := shared / (shared + single); math.Abs(p.Containment-want) > 1e-12 {
		t.Errorf("containment = %v, want %v", p.Containment, want)
	}
	if math.Abs(p.Mass-shared) > 1e-12 {
		t.Errorf("mass = %v, want %v", p.Mass, shared)
	}
	want := []Member{{"EndpointID", true}, {"Addr", false}, {"Port", true}}
	if !reflect.DeepEqual(p.Shared, want) || p.SameTypes != 2 {
		t.Errorf("shared = %+v (%d same types), want %+v", p.Shared, p.SameTypes, want)
	}
}

// Two packages' []*Summary are two types however alike they are spelled.
func TestSameTypeNeedsTheSamePackage(t *testing.T) {
	src := "\ntype DiskUsage struct { Total int64; Reclaimable int64; Items []*Summary }"
	types, units := corpus(t, "c/a.go", "package container"+src, "i/a.go", "package image"+src)
	if p := only(t, buildModel(types, units, DefaultOptions())); p.Overlap != 1 || p.SameTypes != 2 {
		t.Errorf("overlap %v with %d same types, want 1 with 2", p.Overlap, p.SameTypes)
	}
}

// Nothing is retrieved by top-K here, so the claim is that no pair at the floor
// is missing. Checked against scoring every pair outright.
func TestEveryPairAtTheFloorIsFound(t *testing.T) {
	types, units := manyTypes(t, 160)
	m := buildModel(types, units, DefaultOptions())
	want := map[[2]int]float64{}
	for i := range m.Types {
		for j := i + 1; j < len(m.Types); j++ {
			if o, _ := fingerprint.WLOverlap(m.bags[i], m.bags[j], m.weights); o >= 0.50 {
				want[[2]int{i, j}] = o
			}
		}
	}
	got := map[[2]int]float64{}
	for _, p := range m.Pairs {
		got[[2]int{p.AIdx, p.BIdx}] = p.Overlap
	}
	if len(want) == 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("found %d pairs, scoring them all finds %d", len(got), len(want))
	}
}

// manyTypes is n structs drawing their fields from a small vocabulary.
func manyTypes(t *testing.T, n int) ([]parser.TypeUnit, []parser.CodeUnit) {
	t.Helper()
	var files []string
	for i := range n {
		var b strings.Builder
		fmt.Fprintf(&b, "package p%d\ntype T%d struct {\n", i%7, i)
		for f := range 3 + i%5 {
			fmt.Fprintf(&b, "\tF%d int\n", (i*i+f*(1+i%3))%41)
		}
		fmt.Fprintf(&b, "\tEverywhere int\n}\nfunc Make%d(v *Src) T%d { return T%d{Everywhere: v.Everywhere, F%d: v.F%d} }\n", i, i, i, (i*i)%41, (i*i)%41)
		files = append(files, fmt.Sprintf("p%d/t%d.go", i%7, i), b.String())
	}
	return corpus(t, files...)
}

func TestBuildDoesNotDependOnTheScheduler(t *testing.T) {
	types, units := manyTypes(t, 400)
	parallel := buildModel(types, units, DefaultOptions())
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	sequential := buildModel(types, units, DefaultOptions())
	if len(sequential.Pairs) == 0 || len(sequential.Families) == 0 {
		t.Fatal("the fixture finds nothing, so it proves nothing")
	}
	if !reflect.DeepEqual(parallel.Pairs, sequential.Pairs) || !reflect.DeepEqual(parallel.Families, sequential.Families) {
		t.Error("a parallel build and a sequential one disagree")
	}
}

func TestWhatIsNotCompared(t *testing.T) {
	alike := "struct { Ref string; Digest string; Offset int64 }"
	for _, c := range []struct {
		why   string
		files []string
	}{
		{"two fields", []string{"a/a.go", "package a\ntype A struct{ Ref, Digest string }", "b/b.go", "package b\ntype B struct{ Ref, Digest string }"}},
		{"three fields under two names", []string{"a/a.go", "package a\ntype A struct{ Ref, REF, Digest string }", "b/b.go", "package b\ntype B struct{ Ref, REF, Digest string }"}},
		{"two platforms", []string{"a/a_linux.go", "package a\ntype A " + alike, "b/b_windows.go", "package b\ntype B " + alike}},
		{"one name behind two build tags", []string{"a/a.go", "//go:build fast\n\npackage a\ntype A " + alike, "a/b.go", "//go:build !fast\n\npackage a\ntype A " + alike}},
	} {
		types, units := corpus(t, c.files...)
		if m := buildModel(types, units, DefaultOptions()); len(m.Pairs) != 0 {
			t.Errorf("%s: got %s", c.why, m.names([]int{m.Pairs[0].AIdx, m.Pairs[0].BIdx}))
		}
	}
}

const (
	status  = "package a\ntype status struct { Ref string; Offset int64; Total int64; Started string }\n"
	content = "package b\ntype content struct { Ref string; Offset int64; Total int64; Started string }\n"
)

func TestCopiedCountsOneFunctionsFieldByFieldCopy(t *testing.T) {
	for _, c := range []struct {
		why, body string
		want      int
	}{
		{"a keyed literal", "func f(s *status) content { return content{Ref: s.Ref, Offset: s.Offset, Total: s.Total} }", 3},
		{"the other way round, by pointer", "func f(s *b.content) *status { return &status{Ref: s.Ref, Offset: s.Offset} }", 2},
		{"through conversions and calls", "func f(s *status) content { return content{Ref: s.Ref.String(), Offset: int64(s.Offset)} }", 2},
		{"a qualified type", "func f(s *status) any { return b.content{Ref: s.Ref} }", 1},
		{"a literal of another type", "func f(s *status) other { return other{Ref: s.Ref, Offset: s.Offset, Total: s.Total} }", 0},
		{"another member's value", "func f(s *status) content { return content{Ref: s.Started, Offset: s.Total} }", 0},
		{"no selector", "func f(ref string) content { return content{Ref: ref} }", 0},
		// Nothing says what c is, so an assignment is not evidence.
		{"assignments", "func f(c *content, s *status) { c.Ref = s.Ref; c.Offset = s.Offset; c.Total = s.Total }", 0},
	} {
		types, units := corpus(t, "x/a.go", status+c.body, "y/b.go", content)
		p := only(t, buildModel(types, units, DefaultOptions()))
		if p.Copied != c.want {
			t.Errorf("%s: copied %d, want %d", c.why, p.Copied, c.want)
		}
		if (p.CopiedBy >= 0) != (c.want > 0) || (c.want > 0 && units[p.CopiedBy].Name != "f") {
			t.Errorf("%s: copied by %d", c.why, p.CopiedBy)
		}
		// With the trees released the evidence is absent, not wrong.
		for i := range units {
			units[i].Canonical = nil
		}
		if p := only(t, buildModel(types, units, DefaultOptions())); p.Copied != 0 || p.CopiedBy != -1 {
			t.Errorf("%s: %d copied by %d with no tree to read", c.why, p.Copied, p.CopiedBy)
		}
	}
}

// Every part of the boundary rule is a reason to say nothing.
func TestBoundaryCopy(t *testing.T) {
	const (
		half   = "func conv(s *status) content { return content{Ref: s.Ref, Offset: s.Offset} }\n"
		less   = "func conv(s *status) content { return content{Ref: s.Ref} }\n"
		method = `) Percent(scale int) int {
	if x.Total == 0 {
		return 0
	}
	for x.Offset > x.Total {
		x.Offset -= x.Total
	}
	return int(x.Offset) * scale / int(x.Total)
}
`
	)
	for _, c := range []struct {
		why, a, b, aPath, bPath string
		kind                    string
		twins                   int
	}{
		{"copied across a boundary", status + half, content, "x/a.go", "y/b.go", KindBoundaryCopy, 0},
		{"under half of it copied", status + less, content, "x/a.go", "y/b.go", "", 0},
		{"one package", status + half, strings.Replace(content, "package b", "package a", 1), "x/a.go", "x/b.go", "", 0},
		{"the behaviour copied too", status + half + "func (x *status" + method, content + "func (x *content" + method, "x/a.go", "y/b.go", "", 1},
	} {
		types, units := corpus(t, c.aPath, c.a, c.bPath, c.b)
		p := only(t, buildModel(types, units, DefaultOptions()))
		if p.Kind != c.kind || p.Twins != c.twins {
			t.Errorf("%s: kind %q with %d twins, want %q with %d", c.why, p.Kind, p.Twins, c.kind, c.twins)
		}
	}
}

func TestDivergedCopyNeedsTheRuleAndTheNeighbourhood(t *testing.T) {
	opt := DefaultOptions()
	opt.ForkNames = func(a, b string) (string, bool) { return "state", a == "state" && b == "stateOld" }
	src := "struct { Tmpl string; Writer string; Depth int }"
	at := func(aPath, bPath string, opt Options) Pair {
		types, units := corpus(t, aPath, "package a\ntype state "+src, bPath, "package b\ntype stateOld "+src)
		return only(t, buildModel(types, units, opt))
	}
	if p := at("t/a/a.go", "t/b/b.go", opt); p.Kind != KindDivergedCopy || p.Stem != "state" {
		t.Errorf("sibling packages: %q, stem %q", p.Kind, p.Stem)
	}
	if p := at("t/a/a.go", "u/b/b.go", opt); p.Kind != "" {
		t.Errorf("unrelated packages: %q", p.Kind)
	}
	if p := at("t/a/a.go", "t/b/b.go", DefaultOptions()); p.Kind != "" {
		t.Errorf("no rule given: %q", p.Kind)
	}
}

// familyCorpus is a clique of four, a chain hanging off it, and one pair of its
// own. The chain's far end shares nothing with the clique.
func familyCorpus(t *testing.T) *Model {
	types, units := corpus(t,
		"n/a.go", `package n
type A struct { Type int; Pos int; Tree int }
type B struct { Type int; Pos int; Tree int }
type C struct { Type int; Pos int; Tree int }
type D struct { Type int; Pos int; Tree int; Line int }
type E struct { Line int; Tree int; Pipe int; Cmds int; Type int }
type F struct { Pipe int; Cmds int; Line int; Else int }`,
		"p/a.go", "package p\ntype P struct { User string; Pass string; Token string; Realm string }",
		"q/a.go", "package q\ntype Q struct { User string; Pass string; Token string; Realm string }",
	)
	return buildModel(types, units, DefaultOptions())
}

func TestFamiliesAreCliques(t *testing.T) {
	m := familyCorpus(t)
	at := map[[2]int]float64{}
	for _, p := range m.Pairs {
		at[[2]int{p.AIdx, p.BIdx}] = p.Overlap
	}
	if len(m.Families) == 0 {
		t.Fatal("no family found")
	}
	for _, f := range m.Families {
		low := 1.0
		eachPair(f.Members, func(e [2]int) {
			if at[e] == 0 {
				t.Errorf("family %s holds a pair under the floor", m.names(f.Members))
			}
			low = min(low, at[e])
		})
		if f.MinEdge != low {
			t.Errorf("family %s states %v, its weakest pair is %v", m.names(f.Members), f.MinEdge, low)
		}
	}
	first := m.Families[0]
	if got := m.names(first.Members); got != "n.A n.B n.C n.D" {
		t.Errorf("strongest family = %s", got)
	}
	if want := []string{"Type", "Pos", "Tree"}; !slices.Equal(first.Shared, want) {
		t.Errorf("shared by all = %v, want %v", first.Shared, want)
	}
}

func TestRowsShowAFamilyOnce(t *testing.T) {
	m := familyCorpus(t)
	seen := map[[2]int]bool{}
	var got []string
	for _, r := range m.Rows(2) {
		ms := m.Members(r)
		got = append(got, m.names(ms))
		eachPair(ms, func(e [2]int) {
			if seen[e] {
				t.Errorf("%s appears twice", m.names(e[:]))
			}
			seen[e] = true
		})
	}
	if got[0] != "p.P q.Q" || got[1] != "n.A n.B n.C n.D" {
		t.Errorf("rows = %q", got)
	}
	// Uncapped, the rows between them hold every pair, folded or not.
	for name, rows := range map[string][]Row{"folded": m.Rows(0), "pairs": m.PairRows(0)} {
		held := map[[2]int]bool{}
		for _, r := range rows {
			eachPair(m.Members(r), func(e [2]int) { held[e] = true })
		}
		for _, p := range m.Pairs {
			if !held[[2]int{p.AIdx, p.BIdx}] {
				t.Errorf("%s: %s is in no row", name, m.names([]int{p.AIdx, p.BIdx}))
			}
		}
	}
	// Capped, no declaration is in more than two.
	for name, rows := range map[string][]Row{"folded": m.Rows(2), "pairs": m.PairRows(2)} {
		n := map[int]int{}
		for _, r := range rows {
			for _, i := range m.Members(r) {
				if n[i]++; n[i] > 2 {
					t.Errorf("%s: %s is in %d rows", name, m.names([]int{i}), n[i])
				}
			}
		}
	}
}

func TestTooFewTypes(t *testing.T) {
	if m := Build(nil, nil, nil, DefaultOptions()); len(m.Pairs)+len(m.Families)+len(m.Rows(2)) != 0 {
		t.Error("an empty corpus finds something")
	}
}
