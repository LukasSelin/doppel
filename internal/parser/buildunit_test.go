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
	const body = "package p\n\nfunc Sum(x []float32) (s float32) {\n\tfor _, v := range x {\n\t\ts += v\n\t}\n\treturn\n}\n"
	amd64 := unitOf(t, "kern_amd64.go", body)
	arm64 := unitOf(t, "kern_arm64.go", body)
	generic := unitOf(t, "kern_generic.go", "//go:build !amd64 && !arm64\n\n"+body)
	plain := unitOf(t, "util.go", body)
	linux := unitOf(t, "sys_linux.go", body)

	cases := []struct {
		name string
		a, b CodeUnit
		want bool
	}{
		{"amd64 vs arm64", amd64, arm64, false},
		{"amd64 vs generic fallback", amd64, generic, false},
		{"amd64 vs plain", amd64, plain, true},
		{"linux vs amd64", linux, amd64, true},
		{"same target", amd64, amd64, true},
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

// Two files that declare one name under different build conditions are
// alternatives, and no pair across them can be merged — not only the pair
// sharing the name. The rule needs a tag that tells the two apart: a name
// declared twice without one is a mistake worth reporting, not a choice of
// implementation.
func TestSameBuildUnitAlternatives(t *testing.T) {
	const get = "package p\n\nfunc Get(x int) int { return x + 1 }\n"
	const put = "package p\n\nconst Backend = 1\n\nfunc Put(x int) int { return x + 1 }\n"
	const has = "package p\n\nconst Backend = 2\n\nfunc Has(x int) int { return x + 1 }\n"
	tag := func(c, src string) string { return "//go:build " + c + "\n\n" + src }

	cases := []struct {
		name         string
		fileA, a     string
		fileB, b     string
		wantSameUnit bool
	}{
		{"opposite tags, same name", "d/a.go", tag("fast", get), "d/b.go", tag("!fast", get), false},
		{"tags that do not conflict on their face", "d/a.go", tag("fast", get), "d/b.go", tag("small", get), false},
		{"different functions, one shared const", "d/a.go", tag("fast", put), "d/b.go", tag("small", has), false},
		{"platform suffix against a tag", "d/a_linux.go", get, "d/b.go", tag("!linux || slow", get), false},

		{"nothing shared", "d/a.go", tag("fast", get), "d/b.go", tag("small", put), true},
		{"another directory", "d/a.go", tag("fast", get), "e/b.go", tag("!fast", get), true},
		{"another package clause", "d/a.go", tag("fast", get), "d/b.go", tag("!fast", "package q"+get[len("package p"):]), true},
		{"one side unconditional", "d/a.go", tag("fast", get), "d/b.go", get, true},
		{"redeclared, no condition", "d/a.go", get, "d/b.go", get, true},
		{"redeclared, same tag", "d/a.go", tag("ignore", get), "d/b.go", tag("ignore", get), true},
		{"redeclared where two platforms meet", "d/a_linux.go", get, "d/b_amd64.go", get, true},
		{"redeclared, same platform spelled twice", "d/a_linux.go", get, "d/b.go", tag("linux", get), true},
	}
	for _, c := range cases {
		a, b := unitOf(t, c.fileA, c.a), unitOf(t, c.fileB, c.b)
		if got := SameBuildUnit(a, b); got != c.wantSameUnit {
			t.Errorf("%s: SameBuildUnit = %v, want %v", c.name, got, c.wantSameUnit)
		}
		if got := SameBuildUnit(b, a); got != c.wantSameUnit {
			t.Errorf("%s (swapped): SameBuildUnit = %v, want %v", c.name, got, c.wantSameUnit)
		}
	}
}
