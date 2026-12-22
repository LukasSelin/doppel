package gofront

import (
	"reflect"
	"testing"

	"github.com/LukasSelin/doppel/internal/syntax"
)

func declsOf(t *testing.T, src string) []syntax.TypeDecl {
	t.Helper()
	f, err := Parse("p/p.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return f.Types
}

func TestTypeDeclsReadsPackageLevelStructs(t *testing.T) {
	got := declsOf(t, `package p

type (
	// Status is documented.
	Status struct {
		Ref, digest string `+"`json:\"ref\"`"+`
		_           [4]byte
		*Base
		pkg.Other
		Box[int]
	}
	Alias = Status
	Copy  Status
	Name  string
)

func f() { type local struct{ A, B, C int } }

type Empty struct{}
`)
	if len(got) != 2 {
		t.Fatalf("got %d declarations, want Status and Empty: %+v", len(got), got)
	}
	want := syntax.TypeDecl{
		Kind: syntax.DeclStruct, Name: "Status", StartLine: 5, Exported: true,
		Members: []syntax.Member{
			{Name: "Ref", Type: "string", Tag: `json:"ref"`},
			{Name: "digest", Type: "string", Tag: `json:"ref"`},
			{Name: "Base", Type: "*p.Base", Embedded: true},
			{Name: "Other", Type: "pkg.Other", Embedded: true},
			{Name: "Box", Type: "p.Box[int]", Embedded: true},
		},
	}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("got  %+v\nwant %+v", got[0], want)
	}
	if got[1].Name != "Empty" || got[1].Members != nil {
		t.Errorf("Empty = %+v", got[1])
	}
}

// Two packages can each write []*Summary and mean two types, and one type can
// be written under two import names. The rendered text has to follow the type.
func TestMemberTypesCarryTheirPackage(t *testing.T) {
	types := func(src string) map[string]string {
		out := map[string]string{}
		for _, m := range declsOf(t, src)[0].Members {
			out[m.Name] = m.Type
		}
		return out
	}
	got := types(`package container

import (
	"time"
	api "example.com/x/network/v2"
	old "gopkg.in/yaml.v3"
)

type T[K comparable] struct {
	items  []*Summary
	byKey  map[K]Summary
	at     time.Time
	net    *api.Settings
	node   old.Node
	call   func(name string, s Summary) (n int, err error)
	inline struct{ S Summary }
	size   [N]byte
	any    any
}`)
	want := map[string]string{
		"items":  "[]*container.Summary",
		"byKey":  "map[K]container.Summary",
		"at":     "time.Time",
		"net":    "*network.Settings",
		"node":   "yaml.Node",
		"call":   "func(string, container.Summary) (int, error)",
		"inline": "struct{ S container.Summary }",
		"size":   "[N]byte",
		"any":    "any",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// Reading types must not disturb the tree the functions are mapped from.
func TestTypeDeclsLeaveSignaturesAlone(t *testing.T) {
	f, err := Parse("p/p.go", []byte(`package p
type T struct{ F func(n int) Summary }
func G(t T, f func(n int) Summary) []*Summary { return nil }`))
	if err != nil {
		t.Fatal(err)
	}
	fn := f.Funcs[0]
	if got := []string{fn.Params[0].Type, fn.Params[1].Type, fn.Results[0].Type}; !reflect.DeepEqual(got, []string{"T", "func(int) Summary", "[]*Summary"}) {
		t.Errorf("signature types = %q", got)
	}
}
