package parser

import "testing"

func unitOf(t *testing.T, name, src string) CodeUnit {
	t.Helper()
	units, err := ParseSource(name, []byte(src))
	if err != nil || len(units) != 1 {
		t.Fatalf("parse %s: %v (%d units)", name, err, len(units))
	}
	return units[0]
}

// Per-architecture kernels are near-identical by necessity and no build
// compiles two of them together, so they are never a merge candidate; a plain
// file stays pairable with each of them, and the zero value — every language
// without conditional compilation — keeps the old answer.
func TestSameBuildUnitBuildTargets(t *testing.T) {
	// Every unit is named apart: a shared name in one package is a
	// redeclaration, which TestSameBuildUnitRedeclaration pins on its own.
	body := func(name string) string {
		return "package p\n\nfunc " + name + "(x []float32) (s float32) {\n\tfor _, v := range x {\n\t\ts += v\n\t}\n\treturn\n}\n"
	}
	amd64 := unitOf(t, "kern_amd64.go", body("sumAMD64"))
	other := unitOf(t, "vec_amd64.go", body("addAMD64"))
	arm64 := unitOf(t, "kern_arm64.go", body("sumARM64"))
	generic := unitOf(t, "kern_generic.go", "//go:build !amd64 && !arm64\n\n"+body("sumGeneric"))
	plain := unitOf(t, "util.go", body("sum"))
	linux := unitOf(t, "sys_linux.go", body("sumLinux"))

	cases := []struct {
		name string
		a, b CodeUnit
		want bool
	}{
		{"amd64 vs arm64", amd64, arm64, false},
		{"amd64 vs generic fallback", amd64, generic, false},
		{"amd64 vs plain", amd64, plain, true},
		{"linux vs amd64", linux, amd64, true},
		{"same target", amd64, other, true},
		{"zero value", CodeUnit{Lang: "go"}, CodeUnit{Lang: "go"}, true},
	}
	for _, c := range cases {
		if got := SameBuildUnit(c.a, c.b); got != c.want {
			t.Errorf("%s: SameBuildUnit = %v, want %v", c.name, got, c.want)
		}
		if got := SameBuildUnit(c.b, c.a); got != c.want {
			t.Errorf("%s (swapped): SameBuildUnit = %v, want %v", c.name, got, c.want)
		}
	}
}

// One Go name declared twice in one package is two alternatives behind
// opposite build tags, whatever the tags say: the compiler rejects a build
// that holds both. prometheus's dedupelabels and gin's nomsgpack twins are the
// measured cases, and neither is visible to the target sets because a custom
// tag is read permissively there.
func TestSameBuildUnitRedeclaration(t *testing.T) {
	fn := func(file, tag, decl string) CodeUnit {
		src := "package p\n\n" + decl + " { return n + 1 }\n"
		if tag != "" {
			src = "//go:build " + tag + "\n\n" + src
		}
		return unitOf(t, file, src)
	}
	in := func(u CodeUnit, pkg string) CodeUnit { u.Package = pkg; return u }
	const plain = "func Hash(n int) int"

	cases := []struct {
		name string
		a, b CodeUnit
		want bool
	}{
		{"opposite custom tags", fn("a/x.go", "dedupe", plain), fn("a/y.go", "!dedupe", plain), false},
		{"no tag at all", fn("a/x.go", "", plain), fn("a/y.go", "", plain), false},
		{"different names", fn("a/x.go", "dedupe", plain), fn("a/y.go", "!dedupe", "func Sum(n int) int"), true},
		{"different directories", fn("a/x.go", "", plain), fn("b/x.go", "", plain), true},
		{"different packages, one directory", fn("a/x.go", "", plain), in(fn("a/y.go", "", plain), "p_alt"), true},
		{"one method", fn("a/x.go", "", "func (t *T) Len(n int) int"), fn("a/y.go", "", "func (t *T) Len(n int) int"), false},
		{"one method, value and pointer receiver", fn("a/x.go", "", "func (t *T) Len(n int) int"), fn("a/y.go", "", "func (t T) Len(n int) int"), false},
		{"one method name, two types", fn("a/x.go", "", "func (t *T) Len(n int) int"), fn("a/y.go", "", "func (u *U) Len(n int) int"), true},
		{"init", unitOf(t, "a/x.go", "package p\n\nfunc init() { a = 1 }\n"), unitOf(t, "a/y.go", "package p\n\nfunc init() { a = 2 }\n"), true},
		{"blank function", fn("a/x.go", "", "func _(n int) int"), fn("a/y.go", "", "func _(n int) int"), true},
		{"blank method", fn("a/x.go", "", "func (t *T) _(n int) int"), fn("a/y.go", "", "func (t *T) _(n int) int"), true},
	}
	for _, c := range cases {
		if got := SameBuildUnit(c.a, c.b); got != c.want {
			t.Errorf("%s: SameBuildUnit = %v, want %v", c.name, got, c.want)
		}
		if got := SameBuildUnit(c.b, c.a); got != c.want {
			t.Errorf("%s (swapped): SameBuildUnit = %v, want %v", c.name, got, c.want)
		}
	}

	// The rule is Go's compiler's. An overload is two functions one build
	// compiles, and it stays a pair.
	over, err := ParseSource("a/T.java", []byte("class T {\n  int f(int a) {\n    return a + 1;\n  }\n  int f(long a) {\n    return 2;\n  }\n}\n"))
	if err != nil || len(over) != 2 || over[0].Name != over[1].Name {
		t.Fatalf("java fixture: %v, %d units", err, len(over))
	}
	if !SameBuildUnit(over[0], over[1]) {
		t.Error("two Java overloads were refused as one Go redeclaration")
	}
}
