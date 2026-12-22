package members

import "slices"

// Row is one line of the list a reader gets: a family shown once, or a pair on
// its own.
type Row struct {
	Pair   int // into Model.Pairs: the row's strongest pair, which places it
	Family int // into Model.Families, -1 for a pair on its own
}

// Members is the row's declarations, ascending, into Model.Types.
func (m *Model) Members(r Row) []int {
	if r.Family >= 0 {
		return m.Families[r.Family].Members
	}
	p := m.Pairs[r.Pair]
	return []int{p.AIdx, p.BIdx}
}

// Rows is the pairs in rank order with each family folded into one row, and no
// declaration in more than perType of them (0 for no cap).
//
// A pair stands for the largest family it belongs to, because eleven parse-tree
// nodes with one set of fields are one finding and not fifty-five. Maximal
// cliques overlap, so the cap applies to families too: without it, those same
// nodes come back in every other clique they are part of. A pair both of whose
// sides already share a shown row is not repeated.
func (m *Model) Rows(perType int) []Row { return m.rows(perType, true) }

// PairRows is Rows without the folding: every pair is its own row.
func (m *Model) PairRows(perType int) []Row { return m.rows(perType, false) }

func (m *Model) rows(perType int, fold bool) []Row {
	var out []Row
	shown := make([]int, len(m.Types))
	fits := func(members []int) bool {
		return perType <= 0 || !slices.ContainsFunc(members, func(t int) bool { return shown[t] >= perType })
	}
	covered := map[[2]int]bool{}
	of := map[[2]int][]int{} // pair -> the families holding it, largest first
	if fold {
		for f, fam := range m.Families {
			eachPair(fam.Members, func(e [2]int) { of[e] = append(of[e], f) })
		}
		for _, fs := range of {
			slices.SortStableFunc(fs, func(x, y int) int {
				return len(m.Families[y].Members) - len(m.Families[x].Members)
			})
		}
	}
	for i, p := range m.Pairs {
		e := [2]int{p.AIdx, p.BIdx}
		if covered[e] {
			continue
		}
		row := Row{Pair: i, Family: -1}
		for _, f := range of[e] {
			if fits(m.Families[f].Members) {
				row.Family = f
				break
			}
		}
		members := m.Members(row)
		if !fits(members) {
			continue
		}
		for _, t := range members {
			shown[t]++
		}
		eachPair(members, func(e [2]int) { covered[e] = true })
		out = append(out, row)
	}
	return out
}

func eachPair(members []int, visit func([2]int)) {
	for i, a := range members {
		for _, b := range members[i+1:] {
			visit([2]int{a, b})
		}
	}
}
