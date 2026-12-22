package parser

import "github.com/LukasSelin/doppel/internal/syntax"

// TypeUnit is one package-level declaration that is a set of named members: a
// struct today. It is the type half of what CodeUnit is for functions, and
// deliberately not a CodeUnit with a kind field — see File.
type TypeUnit struct {
	Kind      syntax.DeclKind
	Name      string
	File      string
	StartLine int
	Package   string
	Lang      string
	Exported  bool
	Generated bool
	Targets   uint64          // see CodeUnit.Targets
	Variant   *syntax.Variant // see CodeUnit.Variant
	Members   []syntax.Member
}

// QualifiedName is the declaration as a report names it, package.Name: what
// concepter.QualifiedName is for a function.
func (t TypeUnit) QualifiedName() string {
	if t.Package == "" {
		return t.Name
	}
	return t.Package + "." + t.Name
}

// typesFrom projects a parsed file's type declarations onto TypeUnits.
func typesFrom(f syntax.File) []TypeUnit {
	var out []TypeUnit
	for _, d := range f.Types {
		out = append(out, TypeUnit{
			Kind:      d.Kind,
			Name:      d.Name,
			File:      f.Path,
			StartLine: d.StartLine,
			Package:   f.Package,
			Lang:      f.Lang,
			Exported:  d.Exported,
			Generated: f.Generated,
			Targets:   f.Targets,
			Variant:   f.Variant,
			Members:   d.Members,
		})
	}
	return out
}

// site is a type as the build-unit rules see a declaration: where it is, what
// it is called and which builds compile it. Those rules are about a file and
// what it declares, not about a body, so a type answers them exactly as a function does.
func (t TypeUnit) site() CodeUnit {
	return CodeUnit{Name: t.Name, File: t.File, Package: t.Package, Lang: t.Lang, Targets: t.Targets, Variant: t.Variant}
}

// SameBuildTypes is SameBuildUnit for two type declarations.
func SameBuildTypes(a, b TypeUnit) bool { return SameBuildUnit(a.site(), b.site()) }

// IsTestType is IsTestUnit for a type declaration.
func IsTestType(t TypeUnit) bool { return IsTestUnit(t.site()) }
