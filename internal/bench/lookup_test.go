package bench

import (
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LukasSelin/doppel/internal/members"
	"github.com/LukasSelin/doppel/internal/parser"
)

const (
	lookupSample     = 10 // answered lookups read per codebase
	conventionSample = 3  // and of those answered with a convention
	lookupShown      = 5  // matches an author sees: query's --top default
)

// lookup is one struct a release added, and what the release before it would
// have answered had its author asked.
type lookup struct {
	id      string // package.Name@file in the new tree
	probe   parser.TypeUnit
	matches []members.Match // the first lookupShown of them
	total   int
}

// TestLookups replays the question `doppel query` answers for a struct: every
// struct a codebase added between two releases is looked up in the older one,
// which is what its author would have seen. It asserts nothing.
//
//	DOPPEL_BENCH_LOOKUPS="<name>=<older root>=<newer root>[;…]" go test ./internal/bench/ -v -run TestLookups$
//
// A struct is new when the older tree has none of its name in its directory. A
// new struct whose first match is gone from the newer tree is set aside: the
// declaration was moved or renamed, and nobody was writing a second one.
//
// DOPPEL_BENCH_LOOKUPS_SHEET=<dir> writes <name>.md there, the reading sheet:
// lookupSample of the answered lookups and conventionSample of those answered
// "this is a convention here", drawn by a hash of their names, with the source of
// each side and no score.
func TestLookups(t *testing.T) {
	spec := os.Getenv("DOPPEL_BENCH_LOOKUPS")
	if spec == "" {
		t.Skip("set DOPPEL_BENCH_LOOKUPS=<name>=<older root>=<newer root> to replay struct lookups")
	}
	for _, s := range strings.Split(spec, ";") {
		f := strings.Split(s, "=")
		if len(f) != 3 {
			t.Fatalf("%q: want <name>=<older root>=<newer root>", s)
		}
		name, older, newer := f[0], f[1], f[2]
		opt := members.DefaultOptions()
		before, after := typesOf(t, older), typesOf(t, newer)
		had, has := typeSites(older, before), typeSites(newer, after)

		var answered, conventions []lookup
		asked, silent, moved, compared := 0, 0, 0, 0
		for _, u := range after {
			if had[typeSite(newer, u)] {
				continue
			}
			l := members.NewLookup(before, []parser.TypeUnit{u}, opt)
			a := l.Answers[0]
			compared = l.Compared
			if a.Names < opt.MinMembers {
				continue
			}
			asked++
			switch {
			case len(a.Matches) == 0:
				silent++
			case !has[typeSite(older, a.Matches[0].Type)]:
				moved++
			default:
				l := lookup{
					id:    sideID(u.Package+"."+u.Name, parser.RelSlash(newer, u.File)),
					probe: u, matches: a.Matches[:min(len(a.Matches), lookupShown)],
					total: len(a.Matches),
				}
				if a.Convention {
					conventions = append(conventions, l)
				} else {
					answered = append(answered, l)
				}
			}
		}
		t.Logf("[%s] %d structs compared; %d new ones looked up: %d silent, %d moved, %d a convention, %d answered",
			name, compared, asked, silent, moved, len(conventions), len(answered))
		sample := sampleLookups(answered, lookupSample)
		habits := sampleLookups(conventions, conventionSample)
		for _, l := range slices.Concat(sample, habits) {
			m := l.matches[0]
			t.Logf("[%s]   %.2f, %d names  %s -> %s.%s@%s (%d matches)", name, m.Overlap, len(m.Shared),
				l.id, m.Type.Package, m.Type.Name, parser.RelSlash(older, m.Type.File), l.total)
		}
		if dir := os.Getenv("DOPPEL_BENCH_LOOKUPS_SHEET"); dir != "" {
			if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(lookupSheet(t, older, newer, sample, habits)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func typesOf(t *testing.T, root string) []parser.TypeUnit {
	t.Helper()
	_, types, err := LoadAll(root, PopExclude)
	if err != nil {
		t.Fatalf("%s: %v", root, err)
	}
	return types
}

// typeSite is where a type is declared: its directory under the root and its
// name, which is what Go lets a package declare once.
func typeSite(root string, u parser.TypeUnit) string {
	return path.Dir(parser.RelSlash(root, u.File)) + "." + u.Name
}

func typeSites(root string, types []parser.TypeUnit) map[string]bool {
	out := make(map[string]bool, len(types))
	for _, u := range types {
		out[typeSite(root, u)] = true
	}
	return out
}

// sampleLookups draws n lookups by a hash of their names and returns them in
// name order, so what is read is neither the strongest nor anybody's choice.
func sampleLookups(ls []lookup, n int) []lookup {
	key := func(l lookup) uint64 {
		h := fnv.New64a()
		h.Write([]byte(l.id))
		return h.Sum64()
	}
	out := slices.Clone(ls)
	slices.SortFunc(out, func(a, b lookup) int {
		if ka, kb := key(a), key(b); ka != kb {
			if ka < kb {
				return -1
			}
			return 1
		}
		return strings.Compare(a.id, b.id)
	})
	out = out[:min(n, len(out))]
	slices.SortFunc(out, func(a, b lookup) int { return strings.Compare(a.id, b.id) })
	return out
}

func lookupSheet(t *testing.T, older, newer string, answered, conventions []lookup) string {
	t.Helper()
	var b strings.Builder
	decl := func(root string, u parser.TypeUnit) {
		fmt.Fprintf(&b, "`%s` at `%s:%d`\n\n```go\n%s\n```\n\n",
			u.Package+"."+u.Name, parser.RelSlash(root, u.File), u.StartLine, declSource(t, u))
	}
	for i, l := range slices.Concat(answered, conventions) {
		fmt.Fprintf(&b, "# %d. %s\n\nAbout to be written:\n\n", i+1, l.id)
		decl(newer, l.probe)
		if i < len(answered) {
			b.WriteString("First answer:\n\n")
		} else {
			fmt.Fprintf(&b, "CONVENTION: the answer is that %d structs already look like this. The closest:\n\n", l.total)
		}
		decl(older, l.matches[0].Type)
		if len(l.matches) > 1 {
			b.WriteString("Also shown:\n\n")
			for _, m := range l.matches[1:] {
				decl(older, m.Type)
			}
		}
	}
	return b.String()
}
