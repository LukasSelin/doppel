package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// signFlipP is the exact one-sided repository-level sign-flip test over every
// flip: the share of flips whose sum is at least the observed one.
func signFlipP(d []float64) float64 {
	obs := 0.0
	for _, v := range d {
		obs += v
	}
	ge := 0
	for m := range 1 << len(d) {
		s := 0.0
		for i, v := range d {
			if m>>i&1 == 1 {
				v = -v
			}
			s += v
		}
		if s >= obs-1e-12 {
			ge++
		}
	}
	return float64(ge) / float64(int(1)<<len(d))
}

// TestRepoIntervalIsTheSignFlipTest: the interval lies above zero exactly when
// the exhaustive sign-flip test rejects at 1.25% on that side. Cases whose
// exact p sits within the draw's own resolution of the level are not asked
// about.
func TestRepoIntervalIsTheSignFlipTest(t *testing.T) {
	rng := lcg{3}
	asked, rejected := 0, 0
	for i := range 300 {
		n := 4 + rng.intn(9)
		d := make([]float64, n)
		low := rng.intn(1000) // how far below zero this case reaches
		for j := range d {
			d[j] = float64(rng.intn(1001+low)-low) / 1000
			if rng.intn(6) == 0 {
				d[j] = 0
			}
		}
		p := signFlipP(d)
		if p > 0.0125*0.4 && p < 0.0125*2 {
			continue
		}
		asked++
		_, lo, _ := repoInterval(d, uint64(i))
		if p < 0.0125 {
			rejected++
		}
		if (lo > 0) != (p < 0.0125) {
			t.Errorf("d %v: lower bound %v, exact p %v", d, lo, p)
		}
		neg := make([]float64, n)
		for j := range d {
			neg[j] = -d[j]
		}
		if _, _, hi := repoInterval(neg, uint64(i)); (hi < 0) != (p < 0.0125) {
			t.Errorf("negated d %v: upper bound %v, exact p %v", d, hi, p)
		}
	}
	if asked < 200 || rejected < 15 {
		t.Fatalf("%d cases asked, %d rejecting: the fixture tests nothing", asked, rejected)
	}
}

// TestRepoIntervalNeedsSevenRepositories: with d of one sign, k repositories
// that differ leave a one-sided p of 2^-k, so six cannot decide and eight do,
// however many quiet ones surround them.
func TestRepoIntervalNeedsSevenRepositories(t *testing.T) {
	for _, c := range []struct {
		differ, quiet int
		want          bool
	}{{4, 0, false}, {5, 25, false}, {6, 0, false}, {8, 0, true}, {8, 22, true}} {
		d := make([]float64, c.differ+c.quiet)
		for i := range c.differ {
			d[i] = 0.1
		}
		if _, lo, _ := repoInterval(d, 1); (lo > 0) != c.want {
			t.Errorf("%d differing of %d: lower bound %v, want above zero %v", c.differ, len(d), lo, c.want)
		}
	}
}

// ladderEffects is each ladder repository's mean difference on a question,
// from the committed size-aware files.
func ladderEffects(t *testing.T, q repoQuestion) []float64 {
	t.Helper()
	files, err := filepath.Glob("../../examples/size-aware-rank/*.size-outcomes.json")
	if err != nil || len(files) != 14 {
		t.Fatalf("%d committed size-aware files (%v), want 14", len(files), err)
	}
	var repos []repoUnits
	for _, f := range files {
		var c compareOut
		if err := readJSON(f, &c); err != nil {
			t.Fatal(err)
		}
		if len(repos) == 0 || repos[len(repos)-1].sel.corpus != c.Corpus {
			repos = append(repos, repoUnits{sel: selectedRepo{corpus: c.Corpus}})
		}
		r := &repos[len(repos)-1]
		r.units = append(r.units, repoUnit{sizeUnit: newSizeUnit(c, 1)})
	}
	return effectOf(repos, q, "", allUnits).d
}

// TestRepoRuleRates is the simulation examples/new-codebases.md requires of
// the rule before it may decide anything, and the source of its power table.
// Every simulated study draws its repositories from the ladder's own observed
// differences. quiet of them are given none; in reversed of the rest the two
// methods are swapped, so the true mean is (1 − quiet)(1 − 2·reversed) of the
// published one.
//
// At reversed 50% the methods are interchangeable, and calling them different
// is an error: at most 2.5% of studies, plus three standard errors of the
// simulation. The other rows are power, logged and not asserted beyond a floor
// that a rule which never fires would fail.
func TestRepoRuleRates(t *testing.T) {
	const alpha = 2 * float64(repoTail) / (repoSubsets + 1)
	if alpha != 0.025 {
		t.Fatalf("the interval leaves out %v, the document says 0.025", alpha)
	}
	studies := 2000
	if testing.Short() {
		studies = 400
	}
	for _, q := range repoPrimary {
		pop := ladderEffects(t, q)
		for _, sc := range []struct{ repos, quiet, reversed int }{
			{30, 0, 50}, {30, 60, 50}, {30, 80, 50},
			{30, 0, 15}, {30, 0, 25}, {30, 60, 0}, {30, 60, 15},
			{40, 0, 15}, {60, 0, 15}, {60, 0, 25},
		} {
			t.Run(fmt.Sprintf("%s %d repositories %d%% quiet %d%% reversed", q.name, sc.repos, sc.quiet, sc.reversed), func(t *testing.T) {
				t.Parallel()
				rng := lcg{seedOf(t.Name())}
				up, down := 0, 0
				d := make([]float64, sc.repos)
				for range studies {
					for i := range d {
						d[i] = pop[rng.intn(len(pop))]
						if rng.intn(100) < sc.reversed {
							d[i] = -d[i]
						}
						if rng.intn(100) < sc.quiet {
							d[i] = 0
						}
					}
					_, lo, hi := repoInterval(d, uint64(rng.intn(1<<30)))
					switch {
					case lo > 0:
						up++
					case hi < 0:
						down++
					}
				}
				rate := func(n int) float64 { return float64(n) / float64(studies) }
				t.Logf("%s: X beats Y in %.1f%% of studies, Y beats X in %.1f%%", t.Name(), 100*rate(up), 100*rate(down))
				limit := alpha + 3*math.Sqrt(alpha*(1-alpha)/float64(studies))
				switch {
				case sc.reversed == 50 && rate(up+down) > limit:
					t.Errorf("interchangeable methods called different in %.1f%% of studies, limit %.1f%%", 100*rate(up+down), 100*limit)
				case sc.quiet == 0 && sc.reversed == 15 && rate(up) < 0.5:
					t.Errorf("a real difference is found in only %.1f%% of studies", 100*rate(up))
				}
			})
		}
	}
}

// repoFixture writes a selection of n repositories with two windows each and
// their outcome files into a new directory.
func repoFixture(t *testing.T, n int) (dir, sel string) {
	t.Helper()
	dir = t.TempDir()
	var b strings.Builder
	b.WriteString("order\trepo\tcorpus\tdecision\treason\twindows\tpin\tt1\tt2\tt3\n")
	b.WriteString("1\tx/no\tx__no\trejected\ttoo few commits\t-\tp\t-\t-\t-\n")
	for i := range n {
		corpus := fmt.Sprintf("o__r%d", i)
		sha := func(s string) string { return fmt.Sprintf("%s%d-0123456789", s, i) }
		fmt.Fprintf(&b, "%d\to/r%d\t%s\taccepted\t-\t1 2\t%s\t%s\t%s\t-\n", i+2, i, corpus, sha("pin"), sha("t1"), sha("t2"))
		for k, w := range [][2]string{{sha("t1"), sha("pin")}, {sha("t2"), sha("t1")}} {
			u := sizeFixture(corpus, 300, map[int]bool{i: true, 40 + k: true}, map[string][]int{
				doppelMethod: seq(0, 100), "dupl (t=50)": seq(150, 150+15+10*k), "variant: X": seq(100, 200),
			})
			u.c.Since, u.c.Pin, u.c.SweepScope = w[0], w[1], scopeCommit
			data, err := json.Marshal(u.c)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s.o%d.size-outcomes.json", corpus, k+1)), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	sel = filepath.Join(dir, "selection.tsv")
	if err := os.WriteFile(sel, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, sel
}

func loadFixture(t *testing.T, dir, sel, notRun string) ([]repoUnits, error) {
	t.Helper()
	s, err := readSelection(sel)
	if err != nil {
		t.Fatal(err)
	}
	return readRepoUnits(s, dir, notRun)
}

// TestRepoSummaryReadsTheSelection: window 1 (15 pairs) is under the depth
// floor and window 2 (25) is scored, one repository counts once, and the
// rendering is deterministic.
func TestRepoSummaryReadsTheSelection(t *testing.T) {
	dir, sel := repoFixture(t, 9)
	repos, err := loadFixture(t, dir, sel, "")
	if err != nil {
		t.Fatal(err)
	}
	e := effectOf(repos, repoPrimary[0], "", allUnits)
	// Each repository's window 2 has one event pair in doppel's top 25 (pair i)
	// and none in dupl's.
	if len(e.d) != 9 || e.units != 9 || math.Abs(e.mean-1.0/25) > 1e-12 || e.lo <= 0 || e.up != 9 {
		t.Errorf("effect %+v, want 9 repositories and windows at D 0.04 above zero", e)
	}
	var a, b bytes.Buffer
	writeRepoSummary(&a, repos)
	writeRepoSummary(&b, repos)
	if a.String() != b.String() {
		t.Error("repo-summary is not deterministic")
	}
	for _, want := range []string{"**doppel beats dupl (t=50)**", "| o/r3 | 2 · 2 | +0.0400 | — · +0.040 @25 | +0.0400 |"} {
		if !strings.Contains(a.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, a.String())
		}
	}
}

// TestRepoSummaryRefusesAPartialStudy: a missing window stops the summary
// until it is recorded as not run, and a file that is not the selected window
// stops it always.
func TestRepoSummaryRefusesAPartialStudy(t *testing.T) {
	dir, sel := repoFixture(t, 3)
	file := filepath.Join(dir, "o__r1.o2.size-outcomes.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	notRun := filepath.Join(dir, "not-run.tsv")
	write := func(path, s string) {
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(what, notRun, want string) {
		t.Helper()
		if _, err := loadFixture(t, dir, sel, notRun); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want one naming %q", what, err, want)
		}
	}

	write(notRun, "corpus\tk\treason\no__r1\t2\tover two hours\n")
	refused("judged and recorded as not run", notRun, "o__r1.o2")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	refused("a missing window", "", "o__r1.o2")
	repos, err := loadFixture(t, dir, sel, notRun)
	if err != nil {
		t.Fatal(err)
	}
	if e := effectOf(repos, repoPrimary[0], "", allUnits); len(e.d) != 2 {
		t.Errorf("%d repositories scored, want 2: r1's only window deep enough was not run", len(e.d))
	}
	write(notRun, "corpus\tk\treason\no__r1\t2\tx\no__r9\t1\tx\n")
	refused("an unknown window recorded", notRun, "o__r9.o1")

	write(file, strings.Replace(string(data), `"since":"t21-`, `"since":"zzz-`, 1))
	refused("another window's file", "", "the selection says")
	write(file, strings.Replace(string(data), `"sweepScope":"commit"`, `"sweepScope":"walked"`, 1))
	refused("the walked scope", "", "-sweep-scope commit")
	write(file, string(data))
	write(filepath.Join(dir, "o__r7.o1.size-outcomes.json"), string(data))
	refused("an unselected window", "", "no selected window")
}
