// Package members compares declarations that are sets of named members — a
// struct's fields — and finds the ones that say the same thing twice.
//
// It exists because such a declaration is invisible to the function pipeline,
// and cannot be put through it. Code-shape collapses every identifier, which
// is what lets a renamed function match its copy; in a struct the names carry
// most of the meaning, so without them two structs with the same number of
// simply typed fields read as clones. And every number that pipeline prints is
// relative to the functions it read, so adding types to it moved the scores of
// functions nobody touched (docs/design/types.md has both measurements). Types
// are therefore a second population with their own weights, their own score and
// their own list.
//
// The score is member overlap: the corpus-weighted Jaccard over member names,
// where a name is worth ln(N/df) over the declarations that carry it. That is
// fingerprint.WLOverlap over fingerprint.LabelWeights with every count at 1,
// used as it stands, so the arithmetic and its cross-architecture guarantees
// are the ones code-shape already has.
//
// Everything else about a pair is evidence reported beside that number and
// never blended into it: how many of the shared members agree on their type,
// whether some function copies one into the other field by field, how many
// methods the two types have in common, and the kind those facts add up to.
//
// It has two uses. NewLookup answers `doppel query` for a struct on stdin, and
// is the only part a command reads. Build compares a whole corpus with itself,
// and is a measurement: that list failed the gate set for it
// (examples/types.md), so internal/bench runs it through TestTypes and no report
// or hook shows what it finds.
package members

import (
	"slices"
	"sort"
	"strings"

	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/parallel"
	"github.com/LukasSelin/doppel/internal/parser"
	"github.com/LukasSelin/doppel/internal/syntax"
)

// Options state what the claims "the same members" and "a boundary copy" mean.
// The zero value is not usable — call DefaultOptions.
type Options struct {
	// Floor is the member overlap a pair must reach. It is a stated guarantee
	// and is not calibrated: two unrelated structs usually share no name at
	// all, so the 99th percentile of random pairs sits near 0.1, which is no
	// claim about anything.
	Floor float64

	// Kind is the one sort of declaration a model compares. A corpus with
	// several is several models, each with its own weights: how unusual a
	// field name is among structs says nothing about how unusual a constant's
	// name is among const groups.
	Kind syntax.DeclKind

	// MinMembers is the fewest distinct member names a declaration needs
	// before it is compared.
	MinMembers int

	// TwinShape is the code-shape two methods, one on each type, must reach to
	// count as twins, and MinNodes the body size both need: one-line accessors
	// match each other whatever they are for.
	TwinShape float64
	MinNodes  int

	// CopiedShare is the fraction of the shared members one function must copy
	// across for the pair to read as copied.
	CopiedShare float64

	// Convention is how many matches a lookup may have before they say what a
	// codebase's habit is rather than what to reuse. Every kubernetes list type
	// is TypeMeta, ListMeta and Items; the next one matches 59 structs and
	// duplicates none of them. Build does not read it.
	Convention int

	// ForkNames reports the stem two names share once version markers are
	// stripped, which is what the diverged-copy kind rests on. Supplied by the
	// caller, because the rule is the function report's own and lives with it.
	// Nil means no pair is labelled a diverged copy.
	ForkNames func(a, b string) (stem string, ok bool)
}

// DefaultOptions are the shipped settings for structs, with no ForkNames rule.
func DefaultOptions() Options {
	return Options{
		Floor:       0.50,
		Kind:        syntax.DeclStruct,
		MinMembers:  3,
		TwinShape:   0.60,
		MinNodes:    16,
		CopiedShare: 0.5,
		Convention:  10,
	}
}

// The kinds a pair can carry. A kind annotates: it never filters a pair and
// never ranks one, the same contract the function report's kinds have.
const (
	// KindDivergedCopy is two declarations in one package or sibling packages
	// whose names agree once version markers are stripped.
	KindDivergedCopy = "diverged copy"

	// KindBoundaryCopy is a type kept apart on purpose, with a function that
	// carries values across: an API type beside the internal one, or a payload
	// type written out again so that a package need not import another.
	KindBoundaryCopy = "boundary copy"
)

// Member is one member name the two sides share.
type Member struct {
	Name     string // as side A spells it
	SameType bool   // the two qualified types are the same text
}

// Pair is two declarations of one kind whose member overlap reaches the floor.
// AIdx and BIdx index Model.Types, AIdx < BIdx.
type Pair struct {
	AIdx, BIdx  int
	Overlap     float64
	Containment float64  // how much of the smaller side the larger one has
	Mass        float64  // the shared names' summed surprisal, in nats
	Shared      []Member // in side A's declaration order
	SameTypes   int      // of Shared, how many agree on their type
	Copied      int      // the most shared members one function copies across
	CopiedBy    int      // that function's index into the units, -1 for none
	Twins       int      // method pairs at or above Options.TwinShape
	Kind        string   // KindDivergedCopy, KindBoundaryCopy or empty
	Stem        string   // a diverged copy's shared stem
}

// Key ranks a pair: what the two share, in nats, discounted by how much of
// either they do not. The form is the function report's, evidence mass times a
// similarity squared, and like that key it is never printed.
func (p Pair) Key() float64 { return float64(p.Mass*p.Overlap) * p.Overlap }

// Model is one corpus's declarations and the pairs and families among them.
type Model struct {
	// Types is every declaration that was compared: the population the names'
	// weights are counted over. It is in walk order, like the units.
	Types []parser.TypeUnit
	// Pairs is every pair at or above the floor, strongest first.
	Pairs    []Pair
	Families []Family
	Stats    Stats

	opt     Options
	bags    [][]fingerprint.LabelCount // per type, over positions in the sorted name list
	members [][]int32                  // aligned with bags: the member each entry came from
	weights *fingerprint.LabelIDF
	posts   [][]int32 // per name: the types carrying it, ascending
}

// Stats is the stage's own accounting.
type Stats struct {
	Declared int   // declarations of the model's kind, before MinMembers
	Skipped  []int // component sizes a family guard abandoned, ascending
}

// Build compares every pair of declarations of opt.Kind.
//
// units is the run's function population and wl its code-shape weights; they
// supply the evidence that needs functions, twin methods and field-by-field
// copies. A unit whose canonical tree has been released contributes no copies,
// so a pipeline that releases them calls Build first.
//
// Every pair is scored, not a retrieved subset: two declarations that share no
// name of any weight score exactly 0, so walking each name's postings visits
// every pair that could reach the floor.
func Build(types []parser.TypeUnit, units []parser.CodeUnit, wl *fingerprint.LabelIDF, opt Options) *Model {
	m := &Model{opt: opt}
	m.Types, m.Stats.Declared = population(types, opt)
	if len(m.Types) < 2 {
		return m
	}
	m.bagNames()
	m.weights = fingerprint.LabelWeights(m.bags)

	ev := newEvidence(units, wl, opt)
	perType := make([][]Pair, len(m.Types))
	parallel.BlocksWith(len(m.Types), typeBlock, minTypesPerWorker,
		func() []int32 { return make([]int32, len(m.Types)) },
		func(seen []int32, i int) { perType[i] = m.pairsOf(i, seen, ev) })
	for _, ps := range perType {
		m.Pairs = append(m.Pairs, ps...)
	}
	sort.SliceStable(m.Pairs, func(i, j int) bool { return less(m.Pairs[i], m.Pairs[j]) })
	m.Families, m.Stats.Skipped = families(m.Types, m.Pairs)
	return m
}

// typeBlock is how many consecutive declarations a worker claims at once, and
// minTypesPerWorker the size under which the pass stays sequential. A
// declaration costs a few microseconds to compare against the rest.
const (
	typeBlock         = 16
	minTypesPerWorker = 128
)

// less is the ranking, with the indices as a total order's last word.
func less(p, q Pair) bool {
	if a, b := p.Key(), q.Key(); a != b {
		return a > b
	}
	if p.Overlap != q.Overlap {
		return p.Overlap > q.Overlap
	}
	if p.AIdx != q.AIdx {
		return p.AIdx < q.AIdx
	}
	return p.BIdx < q.BIdx
}

// NameKey is a member name as it is compared: lower-case, without underscores,
// so EndpointID meets endpoint_id.
func NameKey(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "_", ""))
}

// byName is the members by their compared name. The first declared stands for
// any later one spelled the same but for case and underscores.
func byName(ms []syntax.Member) map[string]syntax.Member {
	out := make(map[string]syntax.Member, len(ms))
	for _, mb := range ms {
		k := NameKey(mb.Name)
		if _, dup := out[k]; k != "" && !dup {
			out[k] = mb
		}
	}
	return out
}

// population is the declarations of opt.Kind with enough distinct names to
// compare, and how many there were before the size rule.
func population(types []parser.TypeUnit, opt Options) (kept []parser.TypeUnit, declared int) {
	for _, t := range types {
		if t.Kind != opt.Kind {
			continue
		}
		declared++
		if len(byName(t.Members)) >= opt.MinMembers {
			kept = append(kept, t)
		}
	}
	return kept, declared
}

// bagNames turns every declaration into a label bag.
//
// Labels are positions in the sorted name list rather than hashes, so no two
// names can collide and the order a bag is summed in is the names' own.
func (m *Model) bagNames() {
	var names []string
	for _, t := range m.Types {
		for _, mb := range t.Members {
			if k := NameKey(mb.Name); k != "" {
				names = append(names, k)
			}
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)

	m.bags = make([][]fingerprint.LabelCount, len(m.Types))
	m.members = make([][]int32, len(m.Types))
	m.posts = make([][]int32, len(names))
	for i, t := range m.Types {
		// Two members that differ only in case or underscores are one name;
		// the first declared stands for both.
		first := make(map[int]int32, len(t.Members))
		ids := make([]int, 0, len(t.Members))
		for j, mb := range t.Members {
			k := NameKey(mb.Name)
			if k == "" {
				continue
			}
			id, _ := slices.BinarySearch(names, k)
			if _, dup := first[id]; !dup {
				first[id] = int32(j)
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		m.bags[i] = make([]fingerprint.LabelCount, len(ids))
		m.members[i] = make([]int32, len(ids))
		for j, id := range ids {
			m.bags[i][j] = fingerprint.LabelCount{Label: uint64(id), Count: 1}
			m.members[i][j] = first[id]
			m.posts[id] = append(m.posts[id], int32(i))
		}
	}
}

// pairsOf scores declaration i against every later one that shares a name of
// any weight. seen is one worker's mark per declaration, stamped with i+1 so
// that it never needs clearing.
func (m *Model) pairsOf(i int, seen []int32, ev *evidence) []Pair {
	var others []int
	for _, lc := range m.bags[i] {
		// A name every declaration carries weighs 0 and proves nothing.
		if m.weights.Weight(lc.Label) == 0 {
			continue
		}
		for _, j := range m.posts[lc.Label] {
			if int(j) > i && seen[j] != int32(i)+1 {
				seen[j] = int32(i) + 1
				others = append(others, int(j))
			}
		}
	}
	slices.Sort(others)

	var out []Pair
	for _, j := range others {
		overlap, containment := fingerprint.WLOverlap(m.bags[i], m.bags[j], m.weights)
		if overlap < m.opt.Floor || !parser.SameBuildTypes(m.Types[i], m.Types[j]) {
			continue
		}
		p := Pair{AIdx: i, BIdx: j, Overlap: overlap, Containment: containment, CopiedBy: -1}
		m.share(&p)
		ev.describe(&p, m.Types[i], m.Types[j])
		p.Kind, p.Stem = classify(p, m.Types[i], m.Types[j], m.opt)
		out = append(out, p)
	}
	return out
}

// share fills in the members both sides have, by one merge of the two bags.
func (m *Model) share(p *Pair) {
	a, b := m.bags[p.AIdx], m.bags[p.BIdx]
	type both struct{ a, b int32 }
	var hits []both
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i].Label < b[j].Label:
			i++
		case b[j].Label < a[i].Label:
			j++
		default:
			p.Mass += m.weights.Weight(a[i].Label)
			hits = append(hits, both{m.members[p.AIdx][i], m.members[p.BIdx][j]})
			i++
			j++
		}
	}
	slices.SortFunc(hits, func(x, y both) int { return int(x.a - y.a) })
	for _, h := range hits {
		ma, mb := m.Types[p.AIdx].Members[h.a], m.Types[p.BIdx].Members[h.b]
		same := ma.Type == mb.Type
		p.Shared = append(p.Shared, Member{Name: ma.Name, SameType: same})
		if same {
			p.SameTypes++
		}
	}
}
