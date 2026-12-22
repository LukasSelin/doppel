package members

import (
	"path/filepath"
	"slices"

	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/parallel"
	"github.com/LukasSelin/doppel/internal/parser"
	"github.com/LukasSelin/doppel/internal/syntax"
)

// evidence is what the function population says about the types: which methods
// each has, and which functions build one from another.
type evidence struct {
	units   []parser.CodeUnit
	wl      *fingerprint.LabelIDF
	opt     Options
	methods map[typeSite][]int
	// builds lists, per type name, the functions whose body fills in a value of
	// a type so named from same-named members of something else.
	builds map[string][]build
}

// typeSite is where a type is declared. Go allows one type of a name in a
// package, and a package is one directory.
type typeSite struct{ dir, pkg, name string }

// build is one function's copies into one named type: the member names, as
// NameKey spells them, sorted.
type build struct {
	unit  int
	names []string
}

func newEvidence(units []parser.CodeUnit, wl *fingerprint.LabelIDF, opt Options) *evidence {
	ev := &evidence{units: units, wl: wl, opt: opt, methods: map[typeSite][]int{}, builds: map[string][]build{}}
	for i := range units {
		u := &units[i]
		if u.ReceiverType == "" || u.Fingerprint.Nodes < opt.MinNodes {
			continue
		}
		at := typeSite{filepath.Dir(u.File), u.Package, parser.ReceiverTypeName(u.ReceiverType)}
		ev.methods[at] = append(ev.methods[at], i)
	}

	copied := make([]map[string][]string, len(units))
	parallel.Blocks(len(units), 64, 256, func(i int) { copied[i] = copies(units[i].Canonical) })
	for i, byType := range copied {
		for name, members := range byType {
			// Appended in unit order per name, whichever order the names of one
			// unit come out of the map in.
			ev.builds[name] = append(ev.builds[name], build{unit: i, names: members})
		}
	}
	return ev
}

// describe fills in a pair's twin methods and its best field-by-field copy.
func (ev *evidence) describe(p *Pair, a, b parser.TypeUnit) {
	for _, x := range ev.methods[siteOf(a)] {
		for _, y := range ev.methods[siteOf(b)] {
			if fingerprint.Similarity(ev.units[x].Fingerprint, ev.units[y].Fingerprint, ev.wl).Score >= ev.opt.TwinShape {
				p.Twins++
			}
		}
	}

	keys := make([]string, len(p.Shared))
	for i, s := range p.Shared {
		keys[i] = NameKey(s.Name)
	}
	names := []string{a.Name}
	if b.Name != a.Name {
		names = append(names, b.Name)
	}
	for _, name := range names {
		for _, bl := range ev.builds[name] {
			n := 0
			for _, k := range keys {
				if _, ok := slices.BinarySearch(bl.names, k); ok {
					n++
				}
			}
			// Ties go to the earlier function, so the one named is the same on
			// every run and whichever side declares the name.
			if n > p.Copied || (n == p.Copied && n > 0 && bl.unit < p.CopiedBy) {
				p.Copied, p.CopiedBy = n, bl.unit
			}
		}
	}
}

func siteOf(t parser.TypeUnit) typeSite {
	return typeSite{filepath.Dir(t.File), t.Package, t.Name}
}

// copies reads a function's body for composite literals that fill a member
// from a member of the same name — Status{Ref: j.Ref, Offset: int64(j.Offset)}
// — and returns, per type name built, the names copied that way, sorted.
//
// The literal's type is matched by name and the value by containing a selector
// of the member's name; which value the selector reads is not resolved, and
// neither is the package of the type. That is enough for the question asked of
// it, because a pair also has to share the names.
//
// Assignments, b.X = a.X, are not read. Nothing in the tree says what type b
// is, so counting them credits a pair with every function that copies
// same-named members between two unrelated types, and on the 80 pairs the
// brief's readings cover they moved no pair across the rule in classify.
func copies(body *syntax.Node) map[string][]string {
	var out map[string][]string
	syntax.Inspect(body, func(n *syntax.Node) bool {
		if n == nil || n.Kind != syntax.KindComposite {
			return true
		}
		name := typeName(n.Slot(syntax.RoleType))
		if name == "" {
			return true
		}
		for _, kv := range n.Slots(syntax.RoleElt) {
			if kv.Kind != syntax.KindKeyValue {
				continue
			}
			key := kv.Slot(syntax.RoleKey)
			if key == nil || key.Kind != syntax.KindIdent {
				continue
			}
			k := NameKey(key.Label)
			if k == "" || !reads(kv.Slot(syntax.RoleValue), k) {
				continue
			}
			if out == nil {
				out = map[string][]string{}
			}
			out[name] = append(out[name], k)
		}
		return true
	})
	for name, ks := range out {
		slices.Sort(ks)
		out[name] = slices.Compact(ks)
	}
	return out
}

// typeName is the bare name of a composite literal's type, without its package
// or its type arguments; empty for a slice, a map or an elided type.
func typeName(n *syntax.Node) string {
	if n == nil {
		return ""
	}
	switch n.Kind {
	case syntax.KindIdent, syntax.KindSelector:
		return n.Label
	case syntax.KindIndex, syntax.KindIndexList:
		if len(n.Kids) > 0 {
			return typeName(n.Kids[0].Node)
		}
	}
	return ""
}

// reads reports whether the expression selects a member of the given name
// anywhere inside it, so a conversion or a method call around the read still
// counts.
func reads(n *syntax.Node, key string) bool {
	found := false
	syntax.Inspect(n, func(n *syntax.Node) bool {
		if n != nil && n.Kind == syntax.KindSelector && NameKey(n.Label) == key {
			found = true
		}
		return !found
	})
	return found
}

// classify names what a pair is when its evidence can say so.
//
// The fork rule is the function report's: names that agree once version
// markers are stripped, in one package or sibling packages. It goes first
// because it is the claim a reader acts on.
//
// A boundary copy is two types in different directories, at least CopiedShare
// of whose shared members one function copies across, with no twin methods.
// All three parts are load-bearing. A function that converts one to the other
// says the program needs both. Two types in one package are not a boundary.
// And twin methods mean the behaviour was duplicated too, which no payload type
// has: of 31 pairs read as boundaries none had any.
func classify(p Pair, a, b parser.TypeUnit, opt Options) (kind, stem string) {
	da, db := filepath.Dir(a.File), filepath.Dir(b.File)
	if opt.ForkNames != nil && (da == db || filepath.Dir(da) == filepath.Dir(db)) {
		if s, ok := opt.ForkNames(a.Name, b.Name); ok {
			return KindDivergedCopy, s
		}
	}
	if da != db && p.Twins == 0 && float64(p.Copied) >= opt.CopiedShare*float64(len(p.Shared)) && p.Copied > 0 {
		return KindBoundaryCopy, ""
	}
	return "", ""
}
