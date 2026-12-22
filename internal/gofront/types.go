package gofront

import (
	"go/ast"
	"go/doc"
	"go/token"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/LukasSelin/doppel/internal/syntax"
)

// typeDecls maps a file's package-level struct declarations onto the IR, in
// source order.
//
// Three things are left out by construction. An alias declares no type of its
// own. A named scalar, a func type or a named copy of another type has no
// members to compare. And a type declared inside a function is invisible to
// every other function, so it cannot be the copy somebody should have reused.
func typeDecls(fset *token.FileSet, f *ast.File) []syntax.TypeDecl {
	var out []syntax.TypeDecl
	pkgOf := importedPackages(f)
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Assign.IsValid() {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			q := qualifier{pkg: f.Name.Name, imports: pkgOf, params: typeParams(ts)}
			out = append(out, syntax.TypeDecl{
				Kind:      syntax.DeclStruct,
				Name:      ts.Name.Name,
				StartLine: fset.Position(ts.Pos()).Line,
				Exported:  ts.Name.IsExported(),
				Members:   structMembers(st, q),
			})
		}
	}
	return out
}

// structMembers lists a struct's fields, one per declared name. Blank fields
// are padding, not members, and are dropped.
func structMembers(st *ast.StructType, q qualifier) []syntax.Member {
	var out []syntax.Member
	for _, field := range st.Fields.List {
		m := syntax.Member{Type: q.render(field.Type), Tag: tagText(field.Tag)}
		if len(field.Names) == 0 {
			m.Name, m.Embedded = embeddedName(field.Type), true
			if m.Name != "" {
				out = append(out, m)
			}
			continue
		}
		for _, n := range field.Names {
			if n.Name == "_" {
				continue
			}
			m.Name = n.Name
			out = append(out, m)
		}
	}
	return out
}

// embeddedName is the field name Go gives an embedded type: the type's own
// name, without its package, its pointer or its type arguments.
func embeddedName(expr ast.Expr) string {
	switch n := expr.(type) {
	case *ast.Ident:
		return n.Name
	case *ast.SelectorExpr:
		return n.Sel.Name
	case *ast.StarExpr:
		return embeddedName(n.X)
	case *ast.ParenExpr:
		return embeddedName(n.X)
	case *ast.IndexExpr:
		return embeddedName(n.X)
	case *ast.IndexListExpr:
		return embeddedName(n.X)
	}
	return ""
}

func tagText(lit *ast.BasicLit) string {
	if lit == nil {
		return ""
	}
	if v, err := strconv.Unquote(lit.Value); err == nil {
		return v
	}
	return lit.Value
}

func typeParams(ts *ast.TypeSpec) map[string]bool {
	if ts.TypeParams == nil {
		return nil
	}
	out := map[string]bool{}
	for _, field := range ts.TypeParams.List {
		for _, n := range field.Names {
			out[n.Name] = true
		}
	}
	return out
}

// qualifier renders a type with every name in it carrying its package.
type qualifier struct {
	pkg     string            // the declaring file's package clause
	imports map[string]string // renamed import -> package name, see importedPackages
	params  map[string]bool   // the declaration's own type parameters
}

// render is printType with the packages filled in. The package is a name and
// not an import path: the path a package is imported by is not something its
// own files state, so the declaring side has only its clause to offer. Two
// packages that share a name therefore read as one here.
func (q qualifier) render(expr ast.Expr) string {
	return renderType(rewriteType(expr, func(leaf ast.Expr) ast.Expr {
		switch n := leaf.(type) {
		case *ast.Ident:
			if q.params[n.Name] || doc.IsPredeclared(n.Name) {
				return leaf
			}
			return &ast.SelectorExpr{X: ast.NewIdent(q.pkg), Sel: ast.NewIdent(n.Name)}
		case *ast.SelectorExpr:
			x, ok := n.X.(*ast.Ident)
			if !ok {
				return leaf
			}
			if name, renamed := q.imports[x.Name]; renamed {
				return &ast.SelectorExpr{X: ast.NewIdent(name), Sel: ast.NewIdent(n.Sel.Name)}
			}
		}
		return leaf
	}))
}

// majorVersion is an import path's trailing major-version element, which no
// package is named after.
var majorVersion = regexp.MustCompile(`^v[0-9]+$`)

// importedPackages maps each *renamed* import to the name its path suggests:
// the last element, or the one before a major version, without a gopkg.in
// version suffix. An import that is not renamed is used under its real package
// name already, which the path can only guess at.
func importedPackages(f *ast.File) map[string]string {
	var out map[string]string
	for _, imp := range f.Imports {
		if imp.Name == nil || imp.Name.Name == "_" || imp.Name.Name == "." {
			continue
		}
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		base := path.Base(p)
		if majorVersion.MatchString(base) {
			base = path.Base(path.Dir(p))
		}
		if i := strings.LastIndex(base, ".v"); i > 0 {
			base = base[:i]
		}
		if out == nil {
			out = map[string]string{}
		}
		out[imp.Name.Name] = base
	}
	return out
}
