package reporter

import (
	"strings"
	"testing"

	"github.com/LukasSelin/doppel/internal/members"
	"github.com/LukasSelin/doppel/internal/parser"
)

func TestPrintStructQuery(t *testing.T) {
	probe := parser.TypeUnit{Package: "billing", Name: "Status"}
	match := members.Match{
		Type:    parser.TypeUnit{Package: "plugin", Name: "contentStatus", File: "plugin/progress.go", StartLine: 33},
		Overlap: 0.714, Containment: 0.9,
		Shared:    []members.SharedMember{{Name: "Ref", ProbeType: "string", MatchType: "string"}, {Name: "Offset", ProbeType: "int", MatchType: "int64"}},
		OnlyMatch: []string{"Total"},
	}
	ask := func(a members.Answer, compared, top int) string {
		var b strings.Builder
		PrintStructQuery(&b, a, StructQueryMeta{Compared: compared, MinFields: 3, Top: top})
		return b.String()
	}

	got := ask(members.Answer{Probe: probe, Names: 3, Matches: []members.Match{match, match}}, 9, 1)
	want := `query: billing.Status — struct, 3 fields

Corpus: 9 structs of 3 or more fields. Sharing half or more of these fields: 2, the closest 1 shown.

#1  plugin.contentStatus  plugin/progress.go:33
    field overlap: 0.71  containment: 0.90  shared: 2 of 3 here, of 3 there
    same type:  Ref
    other type: Offset (int here, int64 there)
    only there: Total
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	for _, c := range []struct {
		why      string
		answer   members.Answer
		compared int
		want     string
	}{
		{"too small", members.Answer{Probe: probe, Names: 2}, 9, "Not looked up"},
		{"no structs", members.Answer{Probe: probe, Names: 3}, 0, "read from Go files only"},
		{"no match", members.Answer{Probe: probe, Names: 3}, 9, "No existing struct shares half"},
		{"convention", members.Answer{Probe: probe, Names: 3, Matches: []members.Match{match}, Convention: true}, 9, "by habit"},
	} {
		if got := ask(c.answer, c.compared, 5); !strings.Contains(got, c.want) || strings.Contains(got, "#1") {
			t.Errorf("%s: %q should say %q and compare nothing", c.why, got, c.want)
		}
	}
}

func TestPrintNamesSaysWhatItLeftOut(t *testing.T) {
	var b strings.Builder
	printNames(&b, "only here", strings.Split("a b c d e f g h i j k l m n", " "))
	if got := b.String(); !strings.HasSuffix(got, "k, l and 2 more\n") {
		t.Errorf("got %q", got)
	}
}
