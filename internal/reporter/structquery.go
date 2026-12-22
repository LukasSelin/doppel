package reporter

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/LukasSelin/doppel/internal/members"
	"github.com/LukasSelin/doppel/internal/parser"
)

// StructQueryMeta is what a struct lookup's report states about the run.
type StructQueryMeta struct {
	Compared  int // corpus structs the probe was compared against
	MinFields int // distinct field names a struct needs to be compared
	Top       int // matches to print
}

// conventionShown is how many examples stand for a convention. They are not
// candidates, so they get a line each and no comparison.
const conventionShown = 3

// PrintStructQuery renders one struct's lookup. Like PrintQuery it describes
// the probe once and then what the corpus has, and it says in words when there
// is nothing: too small to compare, no match and a habit of the codebase are
// three different answers.
func PrintStructQuery(w io.Writer, a members.Answer, meta StructQueryMeta) {
	fmt.Fprintf(w, "query: %s — struct, %s\n\n", a.Probe.QualifiedName(), plural(a.Names, "field"))
	corpus := fmt.Sprintf("%s of %d or more fields", plural(meta.Compared, "struct"), meta.MinFields)
	n := len(a.Matches)
	switch {
	case a.Names < meta.MinFields:
		fmt.Fprintf(w, "Not looked up: a struct needs %d or more distinct field names before sharing them means anything.\n", meta.MinFields)
		return
	case meta.Compared == 0:
		fmt.Fprintf(w, "No structs of %d or more fields found in the corpus. Structs are read from Go files only.\n", meta.MinFields)
		return
	case n == 0:
		fmt.Fprintf(w, "No existing struct shares half of these fields. Corpus: %s.\n", corpus)
		return
	case a.Convention:
		fmt.Fprintf(w, "Corpus: %s. %d of them share half or more of these fields, which makes this a shape the codebase uses by habit and not one struct to reuse. For example:\n\n", corpus, n)
		for _, m := range a.Matches[:min(n, conventionShown)] {
			fmt.Fprintf(w, "  %s  %s\n", m.Type.QualifiedName(), typeAt(m.Type))
		}
		return
	}
	shown := min(n, max(meta.Top, 0))
	fmt.Fprintf(w, "Corpus: %s. Sharing half or more of these fields: %d", corpus, n)
	if shown < n {
		fmt.Fprintf(w, ", the closest %d shown", shown)
	}
	fmt.Fprintln(w, ".")
	for i, m := range a.Matches[:shown] {
		fmt.Fprintf(w, "\n#%d  %s  %s\n", i+1, m.Type.QualifiedName(), typeAt(m.Type))
		fmt.Fprintf(w, "    field overlap: %.2f  containment: %.2f  shared: %d of %d here, of %d there\n",
			m.Overlap, m.Containment, len(m.Shared), a.Names, len(m.Shared)+len(m.OnlyMatch))
		var same, differ []string
		for _, s := range m.Shared {
			if s.SameType() {
				same = append(same, s.Name)
			} else {
				differ = append(differ, fmt.Sprintf("%s (%s here, %s there)", s.Name, s.ProbeType, s.MatchType))
			}
		}
		printNames(w, "same type", same)
		printNames(w, "other type", differ)
		printNames(w, "only here", m.OnlyProbe)
		printNames(w, "only there", m.OnlyMatch)
	}
}

// maxFieldNames bounds one line of field names. A struct can have a hundred,
// and the count carries the rest.
const maxFieldNames = 12

func printNames(w io.Writer, what string, names []string) {
	if len(names) == 0 {
		return
	}
	more := ""
	if n := len(names) - maxFieldNames; n > 0 {
		names, more = names[:maxFieldNames], fmt.Sprintf(" and %d more", n)
	}
	fmt.Fprintf(w, "    %-11s %s%s\n", what+":", strings.Join(names, ", "), more)
}

func typeAt(t parser.TypeUnit) string {
	return fmt.Sprintf("%s:%d", filepath.ToSlash(t.File), t.StartLine)
}
