package bench

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LukasSelin/doppel/internal/analyzer"
	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/members"
	"github.com/LukasSelin/doppel/internal/parser"
)

// The type readings use the function labels' vocabulary, so that one schema and
// one validator serve both. These are the three words a type pair is read as.
const (
	readAct      = "act"      // class merge or refactor
	readBoundary = "boundary" // the same, kept apart on purpose: blocker "design"
	readLeave    = "leave"    // class false_positive
)

func typeReading(l Label) string {
	switch {
	case l.Class == "false_positive":
		return readLeave
	case l.Blocker != "":
		return readBoundary
	}
	return readAct
}

// typeLabels is the committed readings for one corpus, keyed as pairKey keys
// them with both sides pinned to a file; nil when nobody has read it.
func typeLabels(t *testing.T, corpus string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "examples", "labels", "types", corpus+".labels.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	lf, err := ParseLabels(data)
	if err != nil {
		t.Fatalf("%s: %v", corpus, err)
	}
	out := make(map[string]string, len(lf.Labels))
	for _, l := range lf.Labels {
		if l.AFile == "" || l.BFile == "" {
			t.Fatalf("%s: %s: a type reading pins both files", corpus, l.Pair())
		}
		out[pairKey(sideID(l.A, l.AFile), sideID(l.B, l.BFile))] = typeReading(l)
	}
	return out
}

// TestTypeLabels is the offline half: the committed readings parse, and pin
// both sides to a file.
func TestTypeLabels(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repoRoot(t), "examples", "labels", "types", "*.labels.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no committed type readings: %v", err)
	}
	for _, p := range paths {
		if got := typeLabels(t, strings.TrimSuffix(filepath.Base(p), ".labels.json")); len(got) == 0 {
			t.Errorf("%s holds no readings", p)
		}
	}
}

type typeCorpus struct {
	name, root string
	units      []parser.CodeUnit
	model      *members.Model
	read       map[string]string
}

// TestTypes lists what the struct population finds on every fetched corpus,
// with the committed readings beside it. It asserts nothing.
//
//	DOPPEL_BENCH_TYPES=1 go test ./internal/bench/ -v -run TestTypes$
//
// DOPPEL_BENCH_TYPES_EXTRA is an OS path list of further corpus roots, matched
// to a labels file by base name: doppel's own readings are of commit 0e1b1b8,
// so they are scored against a worktree of it in a directory named doppel.
//
// Two lists are printed, both down to the gateRows-th row that is not labelled
// a boundary copy, which is where the gate in examples/types.md is read: the
// pairs, at most two per struct, and the same ranking with each family shown
// once. A family row reads as the best reading any pair inside it has.
//
// DOPPEL_BENCH_TYPES_SHEET=<dir> also writes <corpus>.md there, a reading sheet
// for somebody who should not see the ranking: the rows of both lists in an
// order that says nothing about rank, source and nothing else.
func TestTypes(t *testing.T) {
	if os.Getenv("DOPPEL_BENCH_TYPES") != "1" {
		t.Skip("set DOPPEL_BENCH_TYPES=1 to list the struct population's pairs")
	}
	sep := map[string]*separation{}
	for _, tc := range typeCorpora(t) {
		kinds := map[string]int{}
		for _, p := range tc.model.Pairs {
			kinds[p.Kind]++
		}
		t.Logf("[%s] %d structs, %d compared, %d pairs (%d boundary copies, %d diverged copies), %d families",
			tc.name, tc.model.Stats.Declared, len(tc.model.Types), len(tc.model.Pairs),
			kinds[members.KindBoundaryCopy], kinds[members.KindDivergedCopy], len(tc.model.Families))
		tc.list(t, "pairs", tc.model.PairRows(typeRowsPerStruct))
		tc.list(t, "families once", tc.model.Rows(typeRowsPerStruct))
		for _, p := range tc.model.Pairs {
			r := tc.reading(p)
			if r == "" {
				continue
			}
			if sep[r] == nil {
				sep[r] = &separation{}
			}
			sep[r].add(p)
		}
		if dir := os.Getenv("DOPPEL_BENCH_TYPES_SHEET"); dir != "" {
			if err := os.WriteFile(filepath.Join(dir, tc.name+".md"), []byte(tc.sheet(t)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, r := range []string{readAct, readBoundary, readLeave} {
		if s := sep[r]; s != nil {
			t.Logf("read %-8s %2d pairs: twins %2d, copied %2d, labelled boundary copy %2d", r, s.n, s.twins, s.copied, s.boundary)
		}
	}
}

const (
	typeRowsPerStruct = 2
	gateRows          = 20
)

// separation counts, for the pairs of one reading, how many carry each piece of
// evidence the boundary-copy rule is made of.
type separation struct{ n, twins, copied, boundary int }

func (s *separation) add(p members.Pair) {
	s.n++
	if p.Twins > 0 {
		s.twins++
	}
	if 2*p.Copied >= len(p.Shared) {
		s.copied++
	}
	if p.Kind == members.KindBoundaryCopy {
		s.boundary++
	}
}

func typeCorpora(t *testing.T) []typeCorpus {
	t.Helper()
	type target struct{ name, root string }
	var targets []target
	for _, c := range Corpora {
		if !Present(c) {
			continue
		}
		root, err := Path(c)
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, target{c.Name, root})
	}
	for _, root := range filepath.SplitList(os.Getenv("DOPPEL_BENCH_TYPES_EXTRA")) {
		targets = append(targets, target{filepath.Base(root), root})
	}
	if len(targets) == 0 {
		t.Skip("no corpora fetched and no DOPPEL_BENCH_TYPES_EXTRA")
	}
	var out []typeCorpus
	for _, tg := range targets {
		units, types, err := LoadAll(tg.root, PopExclude)
		if err != nil {
			t.Fatalf("%s: %v", tg.name, err)
		}
		bags := make([][]fingerprint.LabelCount, len(units))
		for i := range units {
			bags[i] = units[i].Fingerprint.WL
		}
		opt := members.DefaultOptions()
		opt.ForkNames = analyzer.ForkNames
		out = append(out, typeCorpus{
			name: tg.name, root: tg.root, units: units,
			model: members.Build(types, units, fingerprint.LabelWeights(bags), opt),
			read:  typeLabels(t, tg.name),
		})
	}
	return out
}

func (tc *typeCorpus) side(i int) (name, file string) {
	u := tc.model.Types[i]
	return u.Package + "." + u.Name, parser.RelSlash(tc.root, u.File)
}

func (tc *typeCorpus) reading(p members.Pair) string {
	an, af := tc.side(p.AIdx)
	bn, bf := tc.side(p.BIdx)
	return tc.read[pairKey(sideID(an, af), sideID(bn, bf))]
}

// rowReading is a row's reading, and for a family how many of its pairs have
// one: the best of them, because a family holding one pair worth acting on is
// worth opening.
func (tc *typeCorpus) rowReading(r members.Row) string {
	if r.Family < 0 {
		return tc.reading(tc.model.Pairs[r.Pair])
	}
	got := map[string]int{}
	for _, p := range tc.model.Pairs {
		if tc.inside(p, r) {
			got[tc.reading(p)]++
		}
	}
	for _, want := range []string{readAct, readBoundary, readLeave} {
		if got[want] > 0 {
			return want
		}
	}
	return ""
}

func (tc *typeCorpus) inside(p members.Pair, r members.Row) bool {
	ms := tc.model.Members(r)
	return slices.Contains(ms, p.AIdx) && slices.Contains(ms, p.BIdx)
}

func (tc *typeCorpus) labelledBoundary(r members.Row) bool {
	if r.Family >= 0 {
		return tc.model.Families[r.Family].Kind == members.KindBoundaryCopy
	}
	return tc.model.Pairs[r.Pair].Kind == members.KindBoundaryCopy
}

// gated cuts a list at its gateRows-th row that is not a labelled boundary.
func (tc *typeCorpus) gated(rows []members.Row) []members.Row {
	n := 0
	for i, r := range rows {
		if !tc.labelledBoundary(r) {
			if n++; n == gateRows {
				return rows[:i+1]
			}
		}
	}
	return rows
}

func (tc *typeCorpus) list(t *testing.T, title string, rows []members.Row) {
	t.Helper()
	rows = tc.gated(rows)
	var b strings.Builder
	counts := map[string]int{}
	gate := 0
	for i, r := range rows {
		p := tc.model.Pairs[r.Pair]
		var names []string
		for _, m := range tc.model.Members(r) {
			n, _ := tc.side(m)
			names = append(names, n)
		}
		what := p.Kind
		if r.Family >= 0 {
			f := tc.model.Families[r.Family]
			what = strings.TrimSpace(fmt.Sprintf("family, every pair >= %.2f %s", f.MinEdge, f.Kind))
		}
		read := tc.rowReading(r)
		if read == "" {
			read = "unread"
		}
		mark := " "
		if !tc.labelledBoundary(r) {
			mark = "*"
			gate++
			counts[read]++
		}
		fmt.Fprintf(&b, "\n%s%3d %-8s %.2f of %2d names, types %2d, copied %2d, twins %2d  %s  %s",
			mark, i+1, read, p.Overlap, len(p.Shared), p.SameTypes, p.Copied, p.Twins, strings.Join(names, " "), what)
	}
	t.Logf("[%s] %s: the first %d rows not labelled %s (*): %d act, %d boundary, %d leave, %d unread%s",
		tc.name, title, gate, members.KindBoundaryCopy, counts[readAct], counts[readBoundary], counts[readLeave], counts["unread"], b.String())
}

// sheet is every pair of both gated lists as source, in name order, with no
// score, no kind and no rank: what somebody should read whose answer is meant
// not to follow the tool's.
func (tc *typeCorpus) sheet(t *testing.T) string {
	t.Helper()
	var rows []members.Row
	seen := map[string]bool{}
	for _, list := range [][]members.Row{tc.model.PairRows(typeRowsPerStruct), tc.model.Rows(typeRowsPerStruct)} {
		for _, r := range tc.gated(list) {
			if id := fmt.Sprint(tc.model.Members(r)); !tc.labelledBoundary(r) && !seen[id] {
				seen[id] = true
				rows = append(rows, r)
			}
		}
	}
	title := func(r members.Row) string {
		var ids []string
		for _, m := range tc.model.Members(r) {
			ids = append(ids, sideID(tc.side(m)))
		}
		return strings.Join(ids, " | ")
	}
	slices.SortFunc(rows, func(x, y members.Row) int { return strings.Compare(title(x), title(y)) })

	var b strings.Builder
	for i, r := range rows {
		fmt.Fprintf(&b, "## %d. %s\n\n", i+1, title(r))
		for _, m := range tc.model.Members(r) {
			u := tc.model.Types[m]
			_, file := tc.side(m)
			fmt.Fprintf(&b, "`%s:%d`\n\n```go\n%s\n```\n\n", file, u.StartLine, declSource(t, u))
		}
	}
	return b.String()
}

// declSource is a struct declaration as written, its doc comment included.
func declSource(t *testing.T, u parser.TypeUnit) string {
	t.Helper()
	data, err := os.ReadFile(u.File)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	from := u.StartLine - 1
	for from > 0 && strings.HasPrefix(strings.TrimSpace(lines[from-1]), "//") {
		from--
	}
	depth, to := 0, u.StartLine-1
	for ; to < len(lines); to++ {
		code, _, _ := strings.Cut(lines[to], "//")
		depth += strings.Count(code, "{") - strings.Count(code, "}")
		if depth == 0 {
			break
		}
	}
	return strings.Join(lines[from:min(to+1, len(lines))], "\n")
}
