package members

import (
	"slices"
	"sort"

	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/parser"
	"github.com/LukasSelin/doppel/internal/syntax"
)

// Lookup is what a corpus already holds for declarations somebody is about to
// write: `doppel query` with a struct on stdin.
//
// It is the pair list's question asked from one side. The list has to be worth
// reading by somebody who asked for nothing in particular, and it was not
// (examples/types.md). A lookup answers a person who has just said which fields
// they need.
type Lookup struct {
	Compared int // corpus declarations every probe was compared against
	Answers  []Answer
}

// Answer is one probe and the declarations that share its members.
type Answer struct {
	Probe parser.TypeUnit
	// Names is how many distinct member names the probe has. Under
	// Options.MinMembers it was not compared, which is not the same as having
	// no match.
	Names int
	// Matches is every declaration at or above the floor, closest first.
	Matches []Match
	// Convention says there are more of them than Options.Convention: the shape
	// is how this corpus writes such a declaration.
	Convention bool
}

// Match is one declaration of the corpus and what it has in common with the
// probe.
type Match struct {
	Type        parser.TypeUnit
	Overlap     float64
	Containment float64
	Shared      []SharedMember // in the probe's order and spelling
	OnlyProbe   []string
	OnlyMatch   []string
}

// SharedMember is a name both sides have, with the type each gives it.
type SharedMember struct {
	Name, ProbeType, MatchType string
}

// SameType reports whether the two sides give the member one type.
func (s SharedMember) SameType() bool { return s.ProbeType == s.MatchType }

// NewLookup compares every probe against every declaration of types.
//
// The probes join the population the names are weighed over, as a function
// probe joins the corpus it is scored against, and are never matches
// themselves. Which build compiles a probe is not known, so unlike Build this
// refuses no match for being in a test or behind a build tag: the caller has
// already chosen the population.
func NewLookup(types, probes []parser.TypeUnit, opt Options) Lookup {
	m := &Model{opt: opt}
	m.Types, _ = population(types, opt)
	out := Lookup{Compared: len(m.Types)}
	at := make([]int, len(probes)) // each probe's place in m.Types, -1 when it is too small
	for i, p := range probes {
		n := len(byName(p.Members))
		out.Answers = append(out.Answers, Answer{Probe: p, Names: n})
		at[i] = -1
		if n >= opt.MinMembers {
			at[i] = len(m.Types)
			m.Types = append(m.Types, p)
		}
	}
	m.bagNames()
	// One more declaration, with a name nothing else has. Without it a name
	// that every struct carries weighs ln(N/N) = 0, and an exact copy of the
	// only struct in a small tree would score 0/0 and go unmentioned.
	alone := []fingerprint.LabelCount{{Label: uint64(len(m.posts)), Count: 1}}
	m.weights = fingerprint.LabelWeights(append(slices.Clone(m.bags), alone))

	for i, probe := range at {
		if probe >= 0 {
			ms := m.matches(probe, out.Compared)
			out.Answers[i].Matches, out.Answers[i].Convention = ms, len(ms) > opt.Convention
		}
	}
	return out
}

// matches scores one probe against the first n declarations.
func (m *Model) matches(probe, n int) []Match {
	var pairs []Pair
	for j := range n {
		overlap, containment := fingerprint.WLOverlap(m.bags[probe], m.bags[j], m.weights)
		if overlap < m.opt.Floor {
			continue
		}
		p := Pair{AIdx: probe, BIdx: j, Overlap: overlap, Containment: containment}
		m.share(&p)
		pairs = append(pairs, p)
	}
	sort.SliceStable(pairs, func(i, j int) bool { return less(pairs[i], pairs[j]) })

	var out []Match
	mine := byName(m.Types[probe].Members)
	for _, p := range pairs {
		t := m.Types[p.BIdx]
		theirs := byName(t.Members)
		match := Match{
			Type: t, Overlap: p.Overlap, Containment: p.Containment,
			OnlyProbe: missing(m.Types[probe].Members, theirs),
			OnlyMatch: missing(t.Members, mine),
		}
		for _, s := range p.Shared {
			k := NameKey(s.Name)
			match.Shared = append(match.Shared, SharedMember{s.Name, mine[k].Type, theirs[k].Type})
		}
		out = append(out, match)
	}
	return out
}

// missing is the names in ms that other does not have, in declaration order.
func missing(ms []syntax.Member, other map[string]syntax.Member) []string {
	var out []string
	for _, mb := range ms {
		k := NameKey(mb.Name)
		if _, ok := other[k]; k != "" && !ok {
			out = append(out, mb.Name)
		}
	}
	return out
}
