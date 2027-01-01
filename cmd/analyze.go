package cmd

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/LukasSelin/doppel/internal/analyzer"
	"github.com/LukasSelin/doppel/internal/calibrate"
	"github.com/LukasSelin/doppel/internal/culture"
	"github.com/LukasSelin/doppel/internal/dashboard"
	"github.com/LukasSelin/doppel/internal/parser"
	"github.com/LukasSelin/doppel/internal/reporter"
	"github.com/LukasSelin/doppel/internal/retriever"
	"github.com/spf13/cobra"
)

var (
	threshold     float64
	topN          int
	minNodes      int
	outputFile    string
	configFile    string
	structMin     float64
	channelK      int
	debugFlag     bool
	maxPerFunc    int
	testsMode     string
	genMode       string
	languages     []string
	excludeDirs   []string
	calibrateRate float64
	familiesN     int
	familyMin     float64
	mapMetric     string
	decisionsFile string
	movesOn       bool
	movesShareFlg float64
	nonMerges     string

	outputFormat string
)

// Output formats for --format.
const (
	formatText = "text"
	formatJSON = "json"
)

var analyzeCmd = &cobra.Command{
	Use:   "analyze <path>",
	Short: "Report a codebase's erosion: duplicate work, diverged copies, functions out of place",
	Args:  cobra.ExactArgs(1),
	PreRunE: func(cmd *cobra.Command, args []string) error {
		path := configFile
		if path == "" {
			path = ".doppel.json"
		}
		cfg, err := loadConfig(path)
		if err != nil {
			return err
		}
		if cfg != nil {
			applyConfig(cmd, cfg)
		}
		// After applyConfig, so a config-pinned threshold counts as explicit.
		calibrationOptOut(cmd, &calibrateRate)
		// Validated after applyConfig so a bad value in .doppel.json is
		// rejected exactly like a bad value on the command line.
		switch outputFormat {
		case formatText, formatJSON:
		default:
			return fmt.Errorf("invalid --format %q: want %q or %q", outputFormat, formatText, formatJSON)
		}
		if _, err := reporter.ParseMapMetric(mapMetric); err != nil {
			return err
		}
		if movesShareFlg <= 0 || movesShareFlg > 1 {
			return fmt.Errorf("invalid --moves-share %v: want a fraction in (0, 1]", movesShareFlg)
		}
		if err := validateMode("tests", testsMode); err != nil {
			return err
		}
		if err := validateMode("non-merges", nonMerges); err != nil {
			return err
		}
		return validateMode("generated", genMode)
	},
	RunE: runAnalyze,
}

func init() {
	analyzeCmd.Flags().Float64VarP(&threshold, "threshold", "t", defaultThreshold, "Pin the code-shape floor for structural-channel candidates (0.0–1.0), turning off --calibrate. Unset, this value is only the fallback for a corpus too small to calibrate.")
	analyzeCmd.Flags().IntVarP(&topN, "top", "n", 20, "Maximum number of pairs in the final report")
	analyzeCmd.Flags().IntVar(&minNodes, "min-nodes", defaultMinNodes, "Exclude functions with fewer body AST nodes from structural retrieval")
	analyzeCmd.Flags().StringVarP(&outputFile, "output", "o", "", "Write a report to this file. A .html path renders the full visual report; any other extension writes markdown. Stdout text report is still printed.")
	analyzeCmd.Flags().StringVar(&configFile, "config", "", "Path to JSON config file (default: .doppel.json if present)")
	analyzeCmd.Flags().Float64Var(&structMin, "struct-min", 0.0, "Pin the structural-overlap floor (0.0–1.0) for keeping a pair, turning off --calibrate. Unset, this value is only the fallback for a corpus too small to calibrate.")
	analyzeCmd.Flags().IntVar(&channelK, "channel-k", 5, "Candidates each function keeps per retrieval channel")
	analyzeCmd.Flags().BoolVar(&debugFlag, "debug", false, "Show per-pair retrieval provenance in the report")
	analyzeCmd.Flags().IntVar(&maxPerFunc, "max-per-func", 2, "Maximum pairs any one function may appear in in the final report (0 = no cap)")
	analyzeCmd.Flags().StringSliceVar(&languages, "languages", nil, "Languages to read, comma-separated (default: every language doppel has a frontend for). The extension allowlist is the whole scope rule — a file is in the corpus because a frontend claims its extension, never because its contents looked like code.")
	analyzeCmd.Flags().StringSliceVar(&excludeDirs, "exclude", nil, "Directory patterns to skip, comma-separated, on top of the built-in blocklist (node_modules, vendor, site-packages, Pods, third_party, target, dist, build, out, obj, coverage). A pattern is a glob over a directory name, or over its root-relative path when it contains a slash; a leading exclamation mark re-admits a directory the defaults would have skipped. Repeatable.")
	analyzeCmd.Flags().StringVar(&testsMode, "tests", "exclude", "Test-function population: include, exclude, or only. Tests are conventionally similar, so the default models production code; cross test/prod pairs are never reported.")
	analyzeCmd.Flags().StringVar(&genMode, "generated", "exclude", "Generated-file population: include, exclude, or only. Files carrying Go's \"Code generated ... DO NOT EDIT.\" marker are near-identical by construction and unactionable, so the default models hand-written code.")
	analyzeCmd.Flags().Float64Var(&calibrateRate, "calibrate", defaultCalibrateRate, "Fraction of random unrelated pairs the thresholds may admit. Derives --threshold, --struct-min and --family-min from this corpus, so the operating point means the same thing at any size; 0 = use the fixed defaults")
	analyzeCmd.Flags().StringVar(&outputFormat, "format", formatText, "Stdout format: text or json")
	analyzeCmd.Flags().IntVar(&familiesN, "families", 5, "Near-duplicate families to show in the report (0 = no families section)")
	analyzeCmd.Flags().StringVar(&mapMetric, "map-metric", string(reporter.DefaultMapMetric), "What the markdown report's package duplication map weighs an edge by: merge-worthy (doppel's own merge verdict), pairs (every surviving candidate), or evidence (summed corroborated evidence). Presentation only — no score, filter or baseline reads it.")
	analyzeCmd.Flags().StringVar(&decisionsFile, "decisions", "", "Write every retrieved pair's fate to this JSON file — reported, capped by --max-per-func, past --top, under --struct-min, or across build units — with each merge-verdict gate stated as passed or blocked, and both sides named as a labels file names them. For building golden labels; changes nothing measured.")
	analyzeCmd.Flags().Float64Var(&familyMin, "family-min", 0.60, "Pin the code-shape between every two members of a family (0.0–1.0), turning off --calibrate.")
	analyzeCmd.Flags().BoolVar(&movesOn, "moves", true, "Add the functions-out-of-place section: functions only another package uses, found by type-checking the module (doppel moves). Needs the go toolchain and a Go module whose dependencies are in the module cache; skipped with a line on stderr otherwise. Presentation only — no score, filter or baseline reads it.")
	analyzeCmd.Flags().Float64Var(&movesShareFlg, "moves-share", 1, "Fraction of a function's referring declarations that must sit in one other package for the out-of-place section (0–1]; doppel moves --share")
	analyzeCmd.Flags().StringVar(&nonMerges, "non-merges", reporter.ListExclude, "Pairs whose kind says they are something other than a merge (mirror operations, thin wrappers, different calls) in the text and markdown pair lists: include, exclude, or only. Left out by default, with a line saying how many. Presentation only — no score or rank reads a kind, and --format json and the dashboard carry every pair with its kind.")
	// Hidden, not removed: retrieval budgets and the report's diversity cap
	// are implementation detail an end user has no basis to set. Every flag
	// still parses and every config key still applies — only --help shrinks.
	for _, name := range []string{"channel-k", "min-nodes", "max-per-func"} {
		_ = analyzeCmd.Flags().MarkHidden(name)
	}
	rootCmd.AddCommand(analyzeCmd)
}

func runAnalyze(cmd *cobra.Command, args []string) (err error) {
	p := Params{
		Threshold:  threshold,
		TopN:       topN,
		MinNodes:   minNodes,
		StructMin:  structMin,
		ChannelK:   channelK,
		MaxPerFunc: maxPerFunc,
		TestsMode:  testsMode,
		Generated:  genMode,
		Languages:  languages,
		Exclude:    excludeDirs,
		Calibrate:  calibrateRate,
		Debug:      debugFlag,
		// Only the decisions log reads the dropped pairs, so only it pays to
		// keep them.
		KeepDropped: decisionsFile != "",
	}

	res, err := analyze(args[0], p, cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	if len(res.Units) == 0 && outputFormat != formatJSON {
		fmt.Fprintln(cmd.OutOrStdout(), "No functions found.")
		return nil
	}

	// Families are built from the full filtered pair set, never the ranked
	// one: --max-per-func is a report-time device applied after scoring, so
	// the pair list may show two of a function's edges while a family
	// legitimately rests on eight. Built before SortForReport, which sorts
	// res.Pairs in place, so the census cannot depend on ranking order.
	fams, famStats := buildFamilies(res, cmd.ErrOrStderr())

	// Moves read the tree through the type checker, not through the corpus
	// model, so they run here rather than in analyze(): hooks call analyze()
	// directly and must stay silent and unchanged. The walk rule is the run's
	// own, so the two read the same population.
	var mv *reporter.Moves
	if movesShouldRun(p, res.Units, movesOn, outputFormat, outputFile) {
		exc, _ := parser.NewExcludes(p.Exclude) // validated by analyze()
		mv = runMovesStage(cmd.Context(), args[0], exc, movesShareFlg, cmd.ErrOrStderr())
	}

	// Final ranking: corroborated evidence — retrieval mass discounted by
	// architectural corroboration and structural similarity — with a
	// per-function diversity cap. The displayed scores stay unblended.
	pairs, suppressed := analyzer.SortForReport(res.Pairs, res.Units, topN, maxPerFunc)

	// The list a person reads leaves out, by default, the pairs whose kind
	// says they are not a merge, and says how many. It is cut before the cap
	// walk so a pair nobody is shown uses up no quota and no --top slot.
	// --format json keeps the uncut ranking above: a consumer of the snapshot
	// filters on the kind it carries, the way the dashboard page does.
	listed, listedSuppressed := pairs, suppressed
	// res.Pairs is in report order now: SortForReport sorted it in place.
	visible, notListed := cutList(res.Pairs, nonMerges)
	if notListed.Total > 0 {
		listed, listedSuppressed = analyzer.SortForReport(visible, res.Units, topN, maxPerFunc)
		// Of everything left out, the pairs the uncut list would have shown
		// are the ones whose place another finding now has.
		notListed.InList, notListed.Kinds = displaced(pairs, nonMerges)
	}
	// stderr describes the list stdout carries.
	if n := suppressedOnStdout(outputFormat, suppressed, listedSuppressed); n > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "  %d pairs suppressed by max-per-func=%d\n", n, maxPerFunc)
	}
	if decisionsFile != "" {
		if err := writeDecisions(decisionsFile, buildDecisions(&res, res.Pairs, topN, maxPerFunc, nonMerges), cmd.ErrOrStderr()); err != nil {
			return err
		}
	}

	// One Meta for both renderers. They used to build their own literals, which
	// is how a new field ends up set on one surface and forgotten on the other.
	// The overview rides on it and is markdown-only: the text report has no way
	// to draw a diagram, and the terminal already gets these numbers on stderr.
	meta := reportMeta(res, debugFlag)
	meta.NotListed = notListed
	if outputFile != "" {
		// Parsed in PreRunE, so this cannot fail here; the metric is a
		// presentation choice and never reaches Params.
		metric, _ := reporter.ParseMapMetric(mapMetric)
		meta.Overview = buildOverview(res, listedSuppressed, metric)
	}

	if outputFormat == formatJSON {
		// The snapshot describes what this run reports, so it carries the same
		// ranked pair set the text report shows. A snapshot meant for diffing
		// is taken by `doppel hook`, which deliberately runs uncapped.
		if err := reporter.PrintJSON(cmd.OutOrStdout(), snapshotOf(res, pairs)); err != nil {
			return err
		}
	} else {
		reporter.Print(cmd.OutOrStdout(), listed, res.Units, meta)
		reporter.PrintFamilies(cmd.OutOrStdout(), fams, famStats, res.Units, familiesN)
		reporter.PrintMoves(cmd.OutOrStdout(), mv)
	}

	if outputFile != "" {
		f, err := os.Create(outputFile)
		if err != nil {
			return fmt.Errorf("create output file: %w", err)
		}
		defer closeInto(f, &err)
		// The extension picks the format. HTML is deliberately not a --format
		// value: --format selects what goes to stdout, and a page of markup on
		// stdout helps nobody — the file is the only place it makes sense.
		if isHTMLPath(outputFile) {
			// The page draws every scored pair and filters in the browser;
			// what it says about "the text report" is the list just printed.
			payload := buildDashboard(res, meta.Overview, fams, famStats, listed, listedSuppressed, mv)
			if err := dashboard.Print(f, payload); err != nil {
				return fmt.Errorf("write dashboard: %w", err)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Dashboard written to %s (%d functions, %d pairs)\n",
				outputFile, len(payload.Units), len(payload.Edges))
			if n := payload.Facts.BodiesOmitted; n > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "  %d function bodies omitted to bound the page size\n", n)
			}
			if n := payload.Facts.DetailOmitted; n > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "  %d pairs' shared structure omitted to bound the page size\n", n)
			}
		} else {
			reporter.PrintMarkdown(f, listed, res.Units, meta)
			reporter.PrintMarkdownFamilies(f, fams, famStats, res.Units, familiesN)
			reporter.PrintMarkdownMoves(f, mv)
			fmt.Fprintf(cmd.ErrOrStderr(), "Markdown report written to %s\n", outputFile)
		}
	}

	return nil
}

// suppressedOnStdout picks the per-function-cap count stderr reports: the
// one for the list stdout carries. --format json prints the uncut ranking,
// the text report the cut one, and the two caps hold back different pairs.
func suppressedOnStdout(format string, uncut, listed int) int {
	if format == formatJSON {
		return uncut
	}
	return listed
}

// printRetrievalStats summarizes one retrieval run on stderr: how much each
// channel contributed and how much trivial idiom mass was suppressed.
//
// The channel mix also reaches the markdown report now, because it answers
// "why these pairs and not others" and a reader needs that to weigh the list.
// The tuning counters below it — suppressed functions, large buckets,
// surviving patterns — stay here: they help someone calibrating doppel and
// mean nothing to someone reading about their own code.
func printRetrievalStats(w io.Writer, s retriever.Stats) {
	fmt.Fprintf(w, "Retrieval: shape %d, concept %d, call %d -> %d unique pairs\n",
		s.ShapePairs, s.ConceptPairs, s.CallPairs, s.Union)
	pct := func(n int) float64 {
		if s.Union == 0 {
			return 0
		}
		return 100 * float64(n) / float64(s.Union)
	}
	fmt.Fprintf(w, "  concept-only %.1f%%  call-only %.1f%%  suppressed-shape functions: %d  large identity buckets: %d  surviving labels: %d\n",
		pct(s.OnlyConcept), pct(s.OnlyCall), s.Suppressed, s.LargeBuckets, s.SurvivingLabels)
	// Only when a nats floor derived the caps: the absolute caps are the
	// documented constants and need no line.
	if s.CapsDerived {
		fmt.Fprintf(w, "  caps: label df<=%d, call df<=%d%s\n", s.LabelCap, s.CallCap, emptyChannels(s))
	}
}

// emptyChannels names channels whose derived cap fell below 2 — no feature
// can both pair and meet the floor there.
func emptyChannels(s retriever.Stats) string {
	var out []string
	if s.LabelCap < 2 {
		out = append(out, "label")
	}
	if s.CallCap < 2 {
		out = append(out, "call")
	}
	if len(out) == 0 {
		return ""
	}
	return " (" + strings.Join(out, ", ") + " channel empty)"
}

// sharedChains bridges retriever chain explanations into the analyzer's
// plain-data mirror.
func sharedChains(chains []retriever.SharedLabel) []analyzer.SharedChain {
	if len(chains) == 0 {
		return nil
	}
	out := make([]analyzer.SharedChain, len(chains))
	for i, c := range chains {
		out[i] = analyzer.SharedChain{
			Depth:  c.Depth,
			Count:  c.Count,
			Energy: c.Energy,
			Render: c.Render,
			Label:  c.Label,
		}
	}
	return out
}

// cultureNotes flags unusual concept realizations on a pair's shared tags:
// the pair report explains this pair, and "you both claim transaction but one
// side does it unlike anything else here" is the drift-vs-duplication signal.
// Tags ascend, side A precedes B, so note order is deterministic.
func cultureNotes(cult *culture.Model, aIdx, bIdx int, aTags, bTags []string) []analyzer.CultureNote {
	inB := make(map[string]bool, len(bTags))
	for _, t := range bTags {
		inB[t] = true
	}
	shared := make(map[string]bool)
	for _, t := range aTags {
		if inB[t] {
			shared[t] = true
		}
	}
	tags := make([]string, 0, len(shared))
	for t := range shared {
		tags = append(tags, t)
	}
	sort.Strings(tags)

	var notes []analyzer.CultureNote
	for _, tag := range tags {
		for _, side := range []struct {
			label string
			idx   int
		}{{"A", aIdx}, {"B", bIdx}} {
			if !cult.Atypical(side.idx, tag) {
				continue
			}
			typ, _ := cult.Typicality(side.idx, tag)
			median, _ := cult.Median(tag)
			convention, _ := cult.ConventionStrength(tag)
			note := analyzer.CultureNote{
				Tag:           tag,
				Side:          side.label,
				Typicality:    typ,
				ConceptMedian: median,
				Convention:    convention,
			}
			for _, ch := range cult.ChannelTypicality(side.idx, tag) {
				note.Channels = append(note.Channels, analyzer.CultureChannel{
					Name: ch.Name, Typicality: ch.Typicality,
				})
			}
			notes = append(notes, note)
		}
	}
	return notes
}

// habitatNotes flags pair sides that are notably out of place in their own
// package. Positional lookup, A before B; only misfits carry notes, so the
// default report stays lean.
func habitatNotes(cult *culture.Model, aIdx, bIdx int, aPkg, bPkg string) []analyzer.HabitatNote {
	var notes []analyzer.HabitatNote
	for _, side := range []struct {
		label string
		idx   int
		pkg   string
	}{{"A", aIdx, aPkg}, {"B", bIdx, bPkg}} {
		if !cult.Misfit(side.idx) {
			continue
		}
		fit, _ := cult.HabitatFit(side.idx)
		norm, _ := cult.HabitatNorm(side.pkg)
		note := analyzer.HabitatNote{
			Side:        side.label,
			Package:     side.pkg,
			Fit:         fit,
			PackageNorm: norm,
		}
		// A confirmed misfit with a modeled subsystem was alien there too;
		// the note says so, with the subsystem fit for contrast.
		if key, sfit, ok := cult.SubsystemFit(side.idx); ok {
			note.Subsystem, note.SubsystemFit = key, sfit
		}
		for _, ch := range cult.ChannelSurprise(side.idx) {
			note.Channels = append(note.Channels, analyzer.HabitatChannel{
				Name: ch.Name, Surprise: ch.Surprise,
			})
		}
		notes = append(notes, note)
	}
	return notes
}

// profileNotes attaches each side's arena equilibrium — positional lookup,
// A before B. A side qualifies when it carries at least one tag and has a
// profile, which is exactly when a tags: line already renders, so profiles
// add no lines to previously silent units.
// profileCache builds a pair's arena-profile notes, reusing each unit's own.
//
// An arena equilibrium is a property of a *unit*, and a unit appears in many
// pairs — 18 461 pairs on moby is 36 922 sides over at most 7 658 distinct
// units. Copying the survivor and extinct masses per side per pair made this
// the second-largest retained object in a run at 37.6MB, for notes that are
// read only by the two renderers and never mutated. Cached per unit, the
// masses are allocated once and the per-pair cost is the note header.
//
// The same shape as analyzer.BuildLabelKinds and ontology.split before it:
// per-unit work that was being redone per pair. The annotation loop is
// sequential, so the cache needs no synchronisation; if that loop is ever
// fanned out, this becomes per-worker state or a pre-pass.
type profileCache struct {
	cult  *culture.Model
	notes []analyzer.ProfileNote // per unit, Side unset
	built []bool
}

func newProfileCache(cult *culture.Model, n int) *profileCache {
	return &profileCache{cult: cult, notes: make([]analyzer.ProfileNote, n), built: make([]bool, n)}
}

// forUnit returns unit idx's note, or ok=false when the arena stayed silent.
// The returned Concepts and Extinct slices are shared with every other pair
// this unit appears in, so a caller must not write to them.
func (c *profileCache) forUnit(idx int) (analyzer.ProfileNote, bool) {
	if idx < 0 || idx >= len(c.notes) {
		return analyzer.ProfileNote{}, false
	}
	if !c.built[idx] {
		c.built[idx] = true
		if p, ok := c.cult.ArenaProfile(idx); ok {
			note := analyzer.ProfileNote{State: p.State, Rounds: p.Rounds, Converged: p.Converged}
			for _, cm := range p.Survivors {
				note.Concepts = append(note.Concepts, analyzer.ProfileMass{Tag: cm.Tag, Mass: cm.Mass})
			}
			for _, cm := range p.Extinct {
				note.Extinct = append(note.Extinct, analyzer.ProfileMass{Tag: cm.Tag, Mass: cm.Mass})
			}
			c.notes[idx] = note
		}
	}
	// State is empty exactly when ArenaProfile said no.
	n := c.notes[idx]
	return n, n.State != ""
}

func (c *profileCache) pair(aIdx, bIdx int, aTags, bTags []string) []analyzer.ProfileNote {
	var notes []analyzer.ProfileNote
	for _, side := range []struct {
		label string
		idx   int
		tags  []string
	}{{"A", aIdx, aTags}, {"B", bIdx, bTags}} {
		if len(side.tags) == 0 {
			continue
		}
		note, ok := c.forUnit(side.idx)
		if !ok {
			continue
		}
		note.Side = side.label // a copy of the header; the mass slices are shared
		notes = append(notes, note)
	}
	return notes
}

// printArenaSummary emits the ecosystem stderr line.
func printArenaSummary(w io.Writer, s culture.Stats) {
	if s.ArenaProfiled == 0 {
		fmt.Fprintf(w, "Ecosystems: 0 profiled\n")
		return
	}
	fmt.Fprintf(w, "Ecosystems: %d profiled (%d dominance, %d coalition, %d conflict, %d weak)\n",
		s.ArenaProfiled, s.ArenaDominance, s.ArenaCoalition, s.ArenaConflict, s.ArenaWeak)
}

// reportMeta is the header both renderers print. The threshold is the one the
// run used — res.Params, which calibration rewrites — never the --threshold
// flag variable, which under the default calibration is only the fallback
// and would print 0.38 over a report admitted at some other floor. It is the
// same value snapshot.Params records, so a report and its JSON cannot disagree.
func reportMeta(res Result, debug bool) reporter.Meta {
	return reporter.Meta{Threshold: res.Params.Threshold, TotalFuncs: len(res.Units), Debug: debug}
}

// printCalibration reports a null calibration: the derived thresholds, or
// why the corpus was too small to derive them. Printed only when
// --calibrate is on, so the default stderr stays byte-identical.
func printCalibration(w io.Writer, r calibrate.Result) {
	if r.Declined != "" {
		fmt.Fprintf(w, "Calibration: rate %g declined (%s); defaults kept\n", r.Rate, r.Declined)
		return
	}
	pairs := fmt.Sprintf("%d", r.ShapePairs)
	if r.OverlapPairs != r.ShapePairs {
		pairs = fmt.Sprintf("%d shape / %d overlap", r.ShapePairs, r.OverlapPairs)
	}
	fmt.Fprintf(w, "Calibration: rate %g over %s null pairs -> threshold %.2f, struct-min %.2f, family-min %.2f\n",
		r.Rate, pairs, r.Threshold, r.StructMin, r.Threshold)
}

// printHabitatSummary emits the habitat and convention stderr lines in human
// vocabulary. Superlatives are omitted entirely when nothing is modeled.
func printHabitatSummary(w io.Writer, s culture.Stats) {
	switch {
	case s.HabitatsModeled == 0:
		fmt.Fprintf(w, "Habitats: 0 modeled\n")
	case s.SubsystemsModeled == 0:
		fmt.Fprintf(w, "Habitats: %d modeled, %d misfits; most uniform %s (norm %.2f), most diverse %s (norm %.2f)\n",
			s.HabitatsModeled, s.HabitatMisfits,
			s.MostUniformHabitat, s.MostUniformNorm,
			s.MostDiverseHabitat, s.MostDiverseNorm)
	default:
		// With subsystems modeled, a package misfit that fits its parent
		// directory is excused rather than reported; the count keeps the
		// excuse visible.
		fmt.Fprintf(w, "Habitats: %d modeled, %d misfits (%d excused by subsystem), %d subsystems; most uniform %s (norm %.2f), most diverse %s (norm %.2f)\n",
			s.HabitatsModeled, s.HabitatMisfits, s.MisfitsExcused, s.SubsystemsModeled,
			s.MostUniformHabitat, s.MostUniformNorm,
			s.MostDiverseHabitat, s.MostDiverseNorm)
	}
	if s.ConceptsModeled >= 1 {
		fmt.Fprintf(w, "Conventions: strongest %s (%.2f), loosest %s (%.2f)\n",
			s.StrongestConvention, s.StrongestConventionStrength,
			s.LoosestConvention, s.LoosestConventionStrength)
	}
}

// isTestUnit reports whether a unit is a test by its own language's
// convention. The rule itself lives on the frontend — parser.IsTestUnit —
// because it is per-language and was previously copy-pasted into four
// packages that all had to agree.
func isTestUnit(u parser.CodeUnit) bool {
	return parser.IsTestUnit(u)
}

// filterTestUnits applies the --tests population policy. Filtering preserves
// slice order, so downstream positional alignment is untouched.
func filterTestUnits(units []parser.CodeUnit, mode string) []parser.CodeUnit {
	return filterByMode(units, mode, isTestUnit)
}

// filterGeneratedUnits applies the --generated population policy, keyed on
// Go's own "Code generated ... DO NOT EDIT." convention detected at parse
// time. Same shape as filterTestUnits and run in the same place — before any
// corpus statistic — because generated code is near-identical by construction
// and, left in, owns the top of every large corpus's report (moby's entire
// top ten was protobuf Unmarshal methods).
func filterGeneratedUnits(units []parser.CodeUnit, mode string) []parser.CodeUnit {
	return filterByMode(units, mode, func(u parser.CodeUnit) bool { return u.Generated })
}

// filterByMode is what include, exclude and only mean, for functions and type
// declarations alike: everything, what is not, or what is. It reuses xs.
func filterByMode[T any](xs []T, mode string, is func(T) bool) []T {
	if mode == "include" {
		return xs
	}
	kept := xs[:0]
	for _, x := range xs {
		if is(x) == (mode == "only") {
			kept = append(kept, x)
		}
	}
	return kept
}
