package members

import (
	"slices"
	"sort"

	"github.com/LukasSelin/doppel/internal/clique"
	"github.com/LukasSelin/doppel/internal/parser"
	"github.com/LukasSelin/doppel/internal/syntax"
)

// Family is three or more declarations every two of which reach the floor.
//
// It is a maximal clique for the reason internal/family gives: member overlap
// is not transitive, and a chain of resemblances can end at two types with
// nothing in common. Unlike a function family it needs no completed edges,
// because every pair was scored.
type Family struct {
	Members []int // ascending, into Model.Types
	MinEdge float64
	// Shared is the names every member of the family has, as the first member
	// spells them, in its declaration order.
	Shared []string
	// Kind is the kind every two members carry, when they all carry one.
	Kind string
	key  float64 // the strongest pair inside, which is what places the family
}

const (
	minFamily = 3
	// maxComponent and maxSearch bound the enumeration, as the function
	// families' do. A component past either is recorded in Stats.Skipped.
	maxComponent = 256
	maxSearch    = 200000
)

// pairGraph is the scored pairs as clique's adjacency view.
type pairGraph struct {
	pairs map[[2]int]int // ascending index pair -> position in Pairs
	adj   map[int][]int
}

func (g pairGraph) edge(a, b int) (int, bool) {
	if a > b {
		a, b = b, a
	}
	i, ok := g.pairs[[2]int{a, b}]
	return i, ok
}

func (g pairGraph) Has(a, b int) bool     { _, ok := g.edge(a, b); return ok }
func (g pairGraph) Neighbors(a int) []int { return g.adj[a] }

func families(types []parser.TypeUnit, pairs []Pair) ([]Family, []int) {
	g := pairGraph{pairs: make(map[[2]int]int, len(pairs)), adj: map[int][]int{}}
	for i, p := range pairs {
		g.pairs[[2]int{p.AIdx, p.BIdx}] = i
		g.adj[p.AIdx] = append(g.adj[p.AIdx], p.BIdx)
		g.adj[p.BIdx] = append(g.adj[p.BIdx], p.AIdx)
	}
	for _, ns := range g.adj {
		slices.Sort(ns)
	}

	var out []Family
	var skipped []int
	for _, comp := range clique.Components(len(types), g.Neighbors) {
		if len(comp) < minFamily {
			continue
		}
		if len(comp) > maxComponent {
			skipped = append(skipped, len(comp))
			continue
		}
		cliques, ok := clique.Maximal(g, comp, maxSearch)
		if !ok {
			skipped = append(skipped, len(comp))
			continue
		}
		for _, c := range cliques {
			if len(c) >= minFamily {
				out = append(out, describeFamily(g, types, pairs, c))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.key != b.key {
			return a.key > b.key
		}
		if len(a.Members) != len(b.Members) {
			return len(a.Members) > len(b.Members)
		}
		return slices.Compare(a.Members, b.Members) < 0
	})
	sort.Ints(skipped)
	return out, skipped
}

func describeFamily(g pairGraph, types []parser.TypeUnit, pairs []Pair, members []int) Family {
	f := Family{Members: members, MinEdge: 1}
	for i, a := range members {
		for _, b := range members[i+1:] {
			at, _ := g.edge(a, b)
			p := pairs[at]
			f.MinEdge = min(f.MinEdge, p.Overlap)
			f.key = max(f.key, p.Key())
			if i == 0 && b == members[1] {
				f.Kind = p.Kind
			} else if f.Kind != p.Kind {
				f.Kind = ""
			}
		}
	}
	for _, mb := range types[members[0]].Members {
		k := NameKey(mb.Name)
		if k == "" || slices.ContainsFunc(f.Shared, func(s string) bool { return NameKey(s) == k }) {
			continue
		}
		everywhere := true
		for _, m := range members[1:] {
			if !slices.ContainsFunc(types[m].Members, func(o syntax.Member) bool { return NameKey(o.Name) == k }) {
				everywhere = false
				break
			}
		}
		if everywhere {
			f.Shared = append(f.Shared, mb.Name)
		}
	}
	return f
}
