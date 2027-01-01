package main

// historylabel repo-summary answers the two questions of
// examples/new-codebases.md, whose unit of evidence is a repository and not a
// pair: would the result hold in a codebase nobody has looked at?
//
//	historylabel repo-summary -selection selection.tsv -dir <outcomes dir> \
//	    [-not-run not-run.tsv] -out summary.md
//
// It reads <dir>/<corpus>.o<k>.size-outcomes.json for every unit
// selection.tsv accepted, and refuses to print anything while one is missing
// and not recorded in -not-run: a half-read study is a study somebody can stop
// at a convenient moment. The constants are the pre-registered rule and are not
// tunable. The draw is a fixed-seed LCG.

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	// repoDepthFloor: a unit whose shorter list has fewer pairs is not scored
	// in that comparison. Below it one pair can move the difference by more
	// than either effect under test.
	repoDepthFloor = 20
	// repoSubsets random subsets of the repositories, and repoTail of them cut
	// from each end: with 1,999 subsets the interval between the 25th smallest
	// mean and the 25th largest covers 1 − 2·25/2000 = 97.5%.
	repoSubsets = 1999
	repoTail    = 25
)

// repoQuestion is one comparison, X minus Y.
type repoQuestion struct{ name, x, y string }

var (
	repoPrimary = []repoQuestion{
		{"H1", doppelMethod, "dupl (t=50)"},
		{"H2", "variant: K-size", doppelMethod},
	}
	repoDescriptive = []repoQuestion{
		{"", doppelMethod, "dupl (t=100, default)"},
		{"", doppelMethod, "token clones (≥100 nodes)"},
		{"", doppelMethod, "token clones (≥50 nodes)"},
		{"", doppelMethod, "token clones (no floor)"},
		{"", doppelMethod, "code-shape (≥50 nodes)"},
		{"", "variant: K-size", "dupl (t=100, default)"},
		{"", "variant: K-size", "dupl (t=50)"},
		{"", "variant: K-size", "token clones (≥100 nodes)"},
		{"", "variant: K-size", "token clones (≥50 nodes)"},
		{"", "variant: K-size", "token clones (no floor)"},
		{"", "variant: K-size", "code-shape (≥50 nodes)"},
		{"", "variant: K-subtree", doppelMethod},
		{"", "variant: K-floor", doppelMethod},
	}
)

// repoInterval is the mean of d, one value per repository, and its 97.5%
// interval from the means of random subsets (Hartigan 1969): each subset keeps
// every repository with probability one half, and the interval runs between two
// order statistics of the subset means.
//
// It is the repository-level sign-flip test turned into an interval. A subset
// mean is at or below zero exactly when flipping the sign of the subset's
// values gives a sum at least the observed one, so the interval lies above zero
// exactly when that test rejects at 1.25% on its side. Two methods that are
// interchangeable, repository by repository, are therefore called different at
// most 2.5% of the time however the differences are distributed and however
// many of them are zero. A bootstrap over the same repositories only
// approximates that, and was measured missing it when most repositories are
// quiet (TestRepoRuleRates).
//
// The draw reads d in the order given: callers pass repositories in selection
// order.
func repoInterval(d []float64, seed uint64) (mean, lo, hi float64) {
	if len(d) == 0 {
		return math.NaN(), math.NaN(), math.NaN()
	}
	for _, v := range d {
		mean += v
	}
	mean /= float64(len(d))
	rng := lcg{seed}
	means := make([]float64, 0, repoSubsets)
	for range repoSubsets {
		s, n := 0.0, 0
		for _, v := range d {
			if rng.intn(2) == 0 {
				s += v
				n++
			}
		}
		if n > 0 {
			means = append(means, s/float64(n))
		}
	}
	sort.Float64s(means)
	// An empty subset is the unflipped sample itself, which can never argue
	// against the observed sum: it counts beyond both ends. With four or five
	// repositories there are enough of them that no interval is finite, which
	// is the truth about four or five repositories.
	cut := repoTail - (repoSubsets - len(means))
	if cut < 1 {
		return mean, math.Inf(-1), math.Inf(1)
	}
	return mean, means[cut-1], means[len(means)-cut]
}

// selectedRepo is one accepted row of selection.tsv.
type selectedRepo struct {
	repo, corpus string
	windows      []selectedWindow
}

type selectedWindow struct {
	k          int
	since, end string
}

// readTSV reads a tab-separated file with a header row into one map per line.
func readTSV(path string) ([]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var head []string
	var out []map[string]string
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		x := strings.Split(s.Text(), "\t")
		if head == nil {
			head = x
			continue
		}
		if len(x) != len(head) {
			return nil, fmt.Errorf("%s: line %d has %d columns, the header %d", path, len(out)+2, len(x), len(head))
		}
		row := map[string]string{}
		for i, h := range head {
			row[h] = x[i]
		}
		out = append(out, row)
	}
	return out, s.Err()
}

// readSelection is the accepted repositories of a selection.tsv, in its order.
func readSelection(path string) ([]selectedRepo, error) {
	rows, err := readTSV(path)
	if err != nil {
		return nil, err
	}
	var out []selectedRepo
	for _, r := range rows {
		if r["decision"] != "accepted" {
			continue
		}
		s := selectedRepo{repo: r["repo"], corpus: r["corpus"]}
		for _, w := range strings.Fields(r["windows"]) {
			var k int
			if _, err := fmt.Sscan(w, &k); err != nil {
				return nil, fmt.Errorf("%s: %s: window %q", path, s.repo, w)
			}
			end := r["pin"]
			if k > 1 {
				end = r[fmt.Sprintf("t%d", k-1)]
			}
			s.windows = append(s.windows, selectedWindow{k, r[fmt.Sprintf("t%d", k)], end})
		}
		if s.corpus == "" || len(s.windows) == 0 {
			return nil, fmt.Errorf("%s: %s is accepted with no corpus name or no windows", path, s.repo)
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no accepted repository", path)
	}
	return out, nil
}

// repoUnit is one selected window: judged, or not run and why.
type repoUnit struct {
	sizeUnit
	notRun string
}

// repoUnits is one repository's selected windows.
type repoUnits struct {
	sel   selectedRepo
	units []repoUnit
}

// readRepoUnits loads every selected window's outcome file and checks it is
// that window, judged under the commit scope. A window neither judged nor in
// notRun is an error, and so is one in both.
func readRepoUnits(sel []selectedRepo, dir, notRunPath string) ([]repoUnits, error) {
	notRun := map[string]string{}
	if notRunPath != "" {
		rows, err := readTSV(notRunPath)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			notRun[r["corpus"]+".o"+r["k"]] = r["reason"]
		}
	}
	var out []repoUnits
	var missing []string
	want := map[string]bool{}
	for _, s := range sel {
		ru := repoUnits{sel: s}
		for _, w := range s.windows {
			name := fmt.Sprintf("%s.o%d", s.corpus, w.k)
			file := name + ".size-outcomes.json"
			want[file] = true
			reason, skipped := notRun[name]
			delete(notRun, name)
			var c compareOut
			err := readJSON(filepath.Join(dir, file), &c)
			switch {
			case err == nil && skipped:
				return nil, fmt.Errorf("%s is recorded as not run and has an outcome file", name)
			case os.IsNotExist(err) && skipped:
				ru.units = append(ru.units, repoUnit{sizeUnit: sizeUnit{c: compareOut{Corpus: s.corpus}, k: w.k}, notRun: reason})
				continue
			case os.IsNotExist(err):
				missing = append(missing, name)
				continue
			case err != nil:
				return nil, err
			case c.Corpus != s.corpus || c.Since != w.since || c.Pin != w.end:
				return nil, fmt.Errorf("%s judges %s at %s..%s, the selection says %s..%s", file, c.Corpus, c.Since, c.Pin, w.since, w.end)
			case c.SweepScope != scopeCommit:
				return nil, fmt.Errorf("%s was not judged under -sweep-scope %s", file, scopeCommit)
			}
			ru.units = append(ru.units, repoUnit{sizeUnit: newSizeUnit(c, w.k)})
		}
		out = append(out, ru)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%d selected windows are neither judged nor recorded as not run, so nothing is summarised: %s", len(missing), strings.Join(missing, ", "))
	}
	for name := range notRun {
		return nil, fmt.Errorf("%s records %s, which the selection does not hold", notRunPath, name)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.size-outcomes.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if !want[filepath.Base(f)] {
			return nil, fmt.Errorf("%s is no selected window", f)
		}
	}
	return out, nil
}

// unitDiff is M1(x) − M1(y) at matched depth, as compareAt reads it, and the
// depth. ok is false when the shorter list is under the depth floor.
func unitDiff(u repoUnit, x, y string) (d float64, depth int, ok bool) {
	depth = min(u.length(x), u.length(y), primaryK)
	if u.notRun != "" || depth < repoDepthFloor {
		return 0, depth, false
	}
	return m1Mean(u.c, u.top(x, depth)) - m1Mean(u.c, u.top(y, depth)), depth, true
}

// repoEffect is one question over the repositories it scores: each one's mean
// difference over its scored units.
type repoEffect struct {
	repos        []string
	d            []float64
	units        int
	up, down     int
	mean, lo, hi float64
}

// effectOf scores a question, over the units keep admits.
func effectOf(repos []repoUnits, q repoQuestion, seedSuffix string, keep func(corpus string, k int) bool) repoEffect {
	var e repoEffect
	for _, r := range repos {
		s, n := 0.0, 0
		for _, u := range r.units {
			if !keep(r.sel.corpus, u.k) {
				continue
			}
			if d, _, ok := unitDiff(u, q.x, q.y); ok {
				s += d
				n++
			}
		}
		if n == 0 {
			continue
		}
		v := s / float64(n)
		e.repos = append(e.repos, r.sel.corpus)
		e.d = append(e.d, v)
		e.units += n
		switch {
		case v > 0:
			e.up++
		case v < 0:
			e.down++
		}
	}
	e.mean, e.lo, e.hi = repoInterval(e.d, seedOf("new-codebases", q.x, q.y, seedSuffix))
	return e
}

func (e repoEffect) cell() string {
	return fmtPooled(sizePooled{d: e.mean, lo: e.lo, hi: e.hi})
}

func (e repoEffect) verdict(q repoQuestion) string {
	return sizeVerdict(sizePooled{d: e.mean, lo: e.lo, hi: e.hi}, q.x, q.y)
}

func allUnits(string, int) bool { return true }

func repoSummaryMain(args []string) {
	fs := flag.NewFlagSet("repo-summary", flag.ExitOnError)
	selPath := fs.String("selection", "", "selection.tsv from scripts/new-codebases.sh select")
	dir := fs.String("dir", "", "directory of <corpus>.o<k>.size-outcomes.json")
	notRun := fs.String("not-run", "", "TSV of corpus, k, reason for windows that could not be judged")
	outPath := fs.String("out", "", "write the markdown here (default stdout)")
	_ = fs.Parse(args) // ExitOnError: does not return an error
	if *selPath == "" || *dir == "" || fs.NArg() != 0 {
		fs.Usage()
		os.Exit(2)
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "historylabel repo-summary:", err)
		os.Exit(1)
	}
	sel, err := readSelection(*selPath)
	if err != nil {
		fail(err)
	}
	repos, err := readRepoUnits(sel, *dir, *notRun)
	if err != nil {
		fail(err)
	}
	var w io.Writer = os.Stdout
	if *outPath != "" {
		f, err := os.Create(*outPath)
		if err != nil {
			fail(err)
		}
		defer f.Close()
		w = f
	}
	writeRepoSummary(w, repos)
}

func writeRepoSummary(w io.Writer, repos []repoUnits) {
	fmt.Fprintf(w, "### Primary\n\n")
	fmt.Fprintf(w, "D is the mean over repositories of each one's mean M1@%d difference at matched depth over its scored windows. The interval is 97.5%%, from the means of %d random subsets of the repositories. X beats Y when it lies above 0.\n\n", primaryK, repoSubsets)
	fmt.Fprintf(w, "| | X − Y | repositories | windows | X ahead · level · Y ahead | D [97.5%% interval] | verdict |\n| --- | --- | ---: | ---: | --- | --- | --- |\n")
	primary := make([]repoEffect, len(repoPrimary))
	for i, q := range repoPrimary {
		e := effectOf(repos, q, "", allUnits)
		primary[i] = e
		fmt.Fprintf(w, "| **%s** | %s − %s | %d | %d | %d · %d · %d | %s | **%s** |\n", q.name, q.x, q.y,
			len(e.d), e.units, e.up, len(e.d)-e.up-e.down, e.down, e.cell(), e.verdict(q))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "### Each repository\n\n")
	fmt.Fprintf(w, "Per question: the mean difference over the repository's scored windows, each window's own (@n when compared at a depth below %d, — when under %d pairs could be compared or the window was not run), and D with the repository left out. Events are the independent clusters of co-changing pairs in doppel's top %d, per window.\n\n", primaryK, repoDepthFloor, primaryK)
	fmt.Fprintf(w, "| repository | events |")
	for _, q := range repoPrimary {
		fmt.Fprintf(w, " %s | by window | D without it |", q.name)
	}
	fmt.Fprintf(w, "\n| --- | --- |")
	for range repoPrimary {
		fmt.Fprintf(w, " ---: | --- | ---: |")
	}
	fmt.Fprintln(w)
	for _, r := range repos {
		var events []string
		for _, u := range r.units {
			if u.notRun != "" {
				events = append(events, "—")
				continue
			}
			top := u.top(doppelMethod, primaryK)
			events = append(events, fmt.Sprint(eventClusters(u.c, top, top)))
		}
		fmt.Fprintf(w, "| %s | %s |", r.sel.repo, strings.Join(events, " · "))
		for i, q := range repoPrimary {
			at := slices.Index(primary[i].repos, r.sel.corpus)
			var cells []string
			for _, u := range r.units {
				d, depth, ok := unitDiff(u, q.x, q.y)
				switch {
				case !ok:
					cells = append(cells, "—")
				case depth < primaryK:
					cells = append(cells, fmt.Sprintf("%+.3f @%d", d, depth))
				default:
					cells = append(cells, fmt.Sprintf("%+.3f", d))
				}
			}
			if at < 0 {
				fmt.Fprintf(w, " not scored | %s | |", strings.Join(cells, " · "))
				continue
			}
			without := effectOf(repos, q, "", func(c string, _ int) bool { return c != r.sel.corpus })
			fmt.Fprintf(w, " %+.4f | %s | %+.4f |", primary[i].d[at], strings.Join(cells, " · "), without.mean)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "### Each window on its own (descriptive)\n\n| window |")
	for _, q := range repoPrimary {
		fmt.Fprintf(w, " %s: repositories | D [97.5%% interval] |", q.name)
	}
	fmt.Fprintf(w, "\n| --- |")
	for range repoPrimary {
		fmt.Fprintf(w, " ---: | --- |")
	}
	fmt.Fprintln(w)
	for k := 1; k <= 3; k++ {
		fmt.Fprintf(w, "| %d |", k)
		for _, q := range repoPrimary {
			e := effectOf(repos, q, fmt.Sprintf("window %d", k), func(_ string, uk int) bool { return uk == k })
			fmt.Fprintf(w, " %d | %s |", len(e.d), e.cell())
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "### Other comparisons (descriptive, deciding nothing)\n\n")
	fmt.Fprintf(w, "The same estimate and interval, uncorrected for how many rows there are.\n\n")
	fmt.Fprintf(w, "| X − Y | repositories | windows | D [97.5%% interval] | reads as |\n| --- | ---: | ---: | --- | --- |\n")
	for _, q := range repoDescriptive {
		e := effectOf(repos, q, "", allUnits)
		fmt.Fprintf(w, "| %s − %s | %d | %d | %s | %s |\n", q.x, q.y, len(e.d), e.units, e.cell(), e.verdict(q))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "### Windows\n\n")
	fmt.Fprintf(w, "| window | T | T date | end date | commits replayed | functions at T | calibration | union | unresolved | doppel · dupl (t=50) list |\n")
	fmt.Fprintf(w, "| --- | --- | --- | --- | ---: | ---: | --- | ---: | ---: | --- |\n")
	for _, r := range repos {
		for _, u := range r.units {
			if u.notRun != "" {
				fmt.Fprintf(w, "| %s | not run: %s | | | | | | | | |\n", u.label(), u.notRun)
				continue
			}
			fmt.Fprintf(w, "| %s | `%s` | %s | %s | %d | %d | %s | %d | %d | %d · %d |\n", u.label(), u.c.Since[:9], u.c.SinceDate, u.c.PinDate,
				u.c.WindowCommits, u.c.Functions, u.c.Calibration, u.c.Union, u.c.Unresolved, u.length(doppelMethod), u.length("dupl (t=50)"))
		}
	}
}
