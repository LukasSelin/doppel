package parser

import (
	"path/filepath"
	"strings"

	"github.com/LukasSelin/doppel/internal/gofront"
	"github.com/LukasSelin/doppel/internal/syntax"
)

func init() { register(goFrontend{}) }

// goFrontend adapts internal/gofront to the Frontend interface. The adapter
// lives here rather than in gofront because the interface belongs to the
// registry's owner, and gofront must stay free of any dependency on this
// package — a frontend depending on the thing that dispatches to it is the
// cycle this split exists to avoid.
type goFrontend struct{}

func (goFrontend) Lang() string { return gofront.Lang }

func (goFrontend) Extensions() []string { return []string{".go"} }

func (goFrontend) Parse(path string, src []byte) (*syntax.File, error) {
	return gofront.Parse(path, src)
}

// IsTestFile keys on Go's compiler-recognized suffix, not a naming heuristic:
// the toolchain itself treats _test.go as a separate build unit.
func (goFrontend) IsTestFile(path string) bool {
	return strings.HasSuffix(path, "_test.go")
}

// redeclares reports whether a and b are one Go function declared twice: the
// same name, on the same receiver type, in one package of one directory. The
// compiler rejects a build that holds both, so when a tree has both they are
// alternatives behind opposite build tags — `//go:build dedupelabels` against
// its negation — and neither can be merged into the other.
//
// This is what the target sets cannot see. Targets reads a custom tag
// permissively (some assignment of it satisfies the constraint, so both files
// reach every port); the shared name is what says the two assignments must
// differ. It needs no constraint to be parsed, so it also holds for a tag
// expression too large for Targets to enumerate.
//
// Go alone, because the claim is about Go's compiler. An overload in Java or
// C++ is two functions with one name in one build, and a Python or JavaScript
// file may define a name twice. init and _ are the two names Go lets a package
// declare more than once.
func redeclares(a, b CodeUnit) bool {
	if a.Lang != gofront.Lang || b.Lang != gofront.Lang || a.Name == "" {
		return false
	}
	// T and *T share one method set, so a method declared on each is still
	// declared twice.
	if strings.TrimPrefix(a.Name, "*") != strings.TrimPrefix(b.Name, "*") || a.Package != b.Package {
		return false
	}
	if a.Name == "init" || MethodName(a) == "_" {
		return false
	}
	return filepath.Dir(a.File) == filepath.Dir(b.File)
}
