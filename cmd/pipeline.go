package cmd

import (
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"time"

	"github.com/LukasSelin/doppel/internal/analyzer"
	"github.com/LukasSelin/doppel/internal/calibrate"
	"github.com/LukasSelin/doppel/internal/comparator"
	"github.com/LukasSelin/doppel/internal/concepter"
	"github.com/LukasSelin/doppel/internal/culture"
	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/lexbridge"
	"github.com/LukasSelin/doppel/internal/lexicon"
	"github.com/LukasSelin/doppel/internal/mapper"
	"github.com/LukasSelin/doppel/internal/ontology"
	"github.com/LukasSelin/doppel/internal/parser"
	"github.com/LukasSelin/doppel/internal/retriever"
	"github.com/LukasSelin/doppel/internal/snapshot"
	"github.com/LukasSelin/doppel/internal/syntax"
	"github.com/LukasSelin/doppel/internal/tagger"
)

// Params are the knobs a run is parameterised by.
//
// They travel as one value rather than as eight arguments because comparability
// is an all-or-nothing property: two runs answer the same question only when
// every one of these matches, so the natural operation on them is struct
// equality.
type Params struct {
	Threshold  float64
	TopN       int
	MinNodes   int
	StructMin  float64
	ChannelK   int
	MaxPerFunc int
	TestsMode  string
	Generated  string   // generated-file population: include, exclude, or only
	Languages  []string // language allowlist; empty means every registered frontend
	// Exclude are directory patterns this run skips on top of the built-in
	// blocklist (parser.DefaultExcludes), a "!" prefix re-admitting one the
	// defaults would have skipped.
	//
	// Corpus-defining, like Languages: which directories are walked decides
	// what the population is, so it travels in snapshot.Params and a run that
	// excluded its generated client is correctly incomparable to one that
	// did not.
	Exclude   []string
	Calibrate float64 // null admission rate; > 0 derives Threshold and StructMin from the corpus
	Debug     bool
	// Pinned says Threshold and StructMin were supplied at the rate in
	// Calibrate rather than derived by this run, so calibration is skipped.
	//
	// It exists for the hook subcommands, which must all measure at one
	// operating point: the Stop hook diffs against a session-start baseline,
	// and re-deriving a threshold every turn lets an edit move the null
	// distribution across a rounding boundary and make the baseline
	// incomparable through no pair's fault. Session start derives the
	// thresholds once; every later turn supplies them back.
	//
	// Deliberately absent from snapshot.Params: what a run measured is the
	// effective Threshold and StructMin, which are recorded, and where they
	// came from does not change the question being asked.
	Pinned bool
	// NoOverlapFilter says this run keeps every scored pair regardless of
	// architectural overlap, and that calibration must not change that.
	//
	// Hook runs set it. They diff the full candidate set on purpose — a pair
	// dropped for presentation reasons has not changed, and reporting it as a
	// session's impact would be a lie — and StructMin zero is how they say so.
	// Calibration derives an overlap floor along with the code-shape one, so
	// without this it would silently install a filter that the hook contract
	// says is not there.
	//
	// It does not make a run half-calibrated: the run has no overlap gate at
	// all, and StructMin zero is recorded in the snapshot, so two runs still
	// agree on what was measured exactly when they measured the same thing.
	NoOverlapFilter bool
	// KeepDropped keeps the pairs the pipeline drops — cross build-unit
	// candidates and pairs under --struct-min — in Result.Dropped, for
	// `analyze --decisions`. Presentation only, like Debug: it changes what
	// the run hands back, never what it measured, so it is not in
	// snapshot.Params. Off, a run allocates nothing for them.
	KeepDropped bool
	// NoNamedShape skips the vocab-lens index a pair's named-shape is scored
	// from, so the run's pairs carry none (-1 in a snapshot). Runs that
	// render no pair set it: every hook, whose digests are bounded summaries
	// that never showed the number, and the family census. The index is a
	// pass over every canonical tree and a table the run then holds —
	// measured on moby, about a twentieth of a run's wall clock and 10MB of
	// live heap — and a Stop hook pays for a whole analysis every turn.
	//
	// Not in snapshot.Params, like Debug and KeepDropped: it changes what a
	// run hands back and nothing it measured. The thin-wrappers kind still
	// gets the small bodies' bags either way.
	NoNamedShape bool
}

// Reasons a retrieved pair never reaches ranking, recorded in
// DroppedPair.Reason.
const (
	dropCrossBuildUnit   = "cross-build-unit" // test against production, or two languages
	dropCrossBuildTarget = "cross-build-target"
	dropBelowStructMin   = "below-struct-min"
)

// DroppedPair is a retrieved candidate the pipeline removed before ranking,
// and why. A struct-min drop was compared, so its Evidence, Kind and Explain
// are set; a build-unit drop never was, and carries only its retrieval.
type DroppedPair struct {
	Pair   analyzer.SimilarPair
	Reason string
}

// Result is one complete analysis, up to but not including the final ranking.
//
// The positional alignment is the contract: docs[i] describes units[i], and
// every SimilarPair carries AIdx/BIdx into units. An earlier version of this
// pipeline resolved that relationship by name and silently missed, which is why
// nothing here is keyed by name until snapshot.Build converts at the boundary.
//
// Ranking is left to the caller. SortForReport applies a presentation cap
// (top-N and per-function diversity), and a snapshot taken for diffing wants
// the pre-cap set while the report wants the capped one.
type Result struct {
	Root   string
	Params Params
	// Dropped is every candidate the pipeline removed before ranking, when
	// Params.KeepDropped asked for them; nil otherwise.
	Dropped []DroppedPair
	Units   []parser.CodeUnit
	Docs    []concepter.ConceptDoc
	// LabelKinds names the h<=1 WL labels of every unit, for the explain
	// sentence. It is built once by analyze, which then releases the canonical
	// trees it was derived from — so a Result with this set has Units whose
	// Canonical is nil, and one without it (an index-only run: query, doppel
	// fingerprint) has the trees and no table.
	LabelKinds *analyzer.LabelKinds
	// ThinVocab is each small unit's vocab-lens bag, for the thin-wrappers
	// pair kind; nil entries for every other unit. Built beside LabelKinds and
	// for the same reason: it reads the canonical trees analyze releases.
	ThinVocab [][]fingerprint.LabelCount
	// Named scores a pair's named-shape: every unit's vocab-lens bag, reduced
	// to what a comparison reads. Built from the same trees at the same
	// point, so it is nil where LabelKinds is — an index-only run —
	// or a run under Params.NoNamedShape — and pairs annotated without it
	// carry no named-shape rather than a zero.
	Named       *fingerprint.LensIndex
	Graph       *concepter.Graph
	Culture     *culture.Model
	Calibration *calibrate.Result           // nil unless Params.Calibrate > 0
	TagCounts   map[ontology.TermID]int     // members per concept; the inventory's own counts
	ConceptMass map[ontology.TermID]float64 // summed membership confidence; what weights IC
	Lexicon     *lexicon.Model
	UnusedSeeds []string // seed concepts this corpus grew no practice for
	Onto        *ontology.Ontology
	IC          *ontology.IC
	Vocab       *ontology.Vocabulary // each learned concept's feature vocabulary; the feature view's substrate
	Pairs       []analyzer.SimilarPair

	// Views counts how the concept views agreed across the compared pairs —
	// the retrieval union, before --struct-min, the same population NN is
	// drawn over. It is the per-report form of the "inert interior" finding:
	// how often the taxonomy and the learned vocabularies disagree about
	// whether two functions do related work. Never feeds a score.
	Views ViewStats

	// WL is the corpus surprisal of every Weisfeiler-Lehman structural
	// label, counted over exactly the population above. It is a corpus
	// statistic like TagCounts and IC and is built in the same place, for
	// the same reason: it must model the population the report describes.
	// nil for an empty corpus.
	//
	// It is what makes code-shape corpus-dependent: every consumer that
	// scores a fingerprint pair — retrieval, calibration, family edge
	// completion, the query probe — is handed this one, so a run has exactly
	// one answer to what a shared structural label is worth.
	WL *fingerprint.LabelIDF

	// ConsStats is the corpus-wide hash-cons of every canonical function
	// body: total canonical AST nodes, and how many distinct subtree shapes
	// (by structural hash) those nodes reduce to. TotalNodes/UniqueSubtrees
	// is the compression ratio the markdown/HTML preamble and the JSON
	// snapshot report — see fingerprint.ConsStats.Ratio. It never feeds any
	// score: it is a corpus-health number, computed once alongside WL.
	ConsStats fingerprint.ConsStats

	// Retrieval is how the candidate set was found — which channels admitted
	// how much. It rides on Result because the report explains its own pair
	// list with it; before that it was computed, printed to stderr and dropped.
	Retrieval retriever.Stats

	// NN is the nearest-neighbour code-shape distribution: for each function,
	// its best code-shape score among the pairs retrieval actually scored —
	// the retrieval union, before any --struct-min filter, since that is the
	// full set every union pair got an exact fingerprint.Breakdown for. It is
	// deliberately NOT an exhaustive nearest-neighbour search (O(n^2) is not
	// acceptable at corpus scale): a function retrieval never paired with
	// anyone is excluded from the percentiles and counted separately. See
	// nnDistribution.
	NN NNStats
}

// ViewStats is the corpus-wide agreement between the concept views — see
// Result.Views for the population.
type ViewStats struct {
	Compared    int // pairs the comparator scored
	WithFeature int // of Compared, how many had a measured feature view
	Disagree    int // of WithFeature, how many crossed comparator.ViewDisagreeSpread

	// The two directions of disagreement, summing to Disagree. FeatureOnly is
	// vocabulary the taxonomy cannot see (feature above shape); TaxonomyOnly
	// is kinship the vocabularies do not show (shape above feature).
	FeatureOnly  int
	TaxonomyOnly int
}

// NNStats is the corpus-wide nearest-neighbour code-shape summary — see
// Result.NN for what population it is (and is not) drawn from.
type NNStats struct {
	Total  int // functions in the run
	Scored int // of Total, how many appeared in at least one pair retrieval scored

	// P50/P90/P99 are nearest-rank percentiles (calibrate.Quantile's
	// convention: a rank, never an interpolation, so the reported value is a
	// score some function's best neighbour actually had) over the Scored
	// functions' best code-shape scores, ascending.
	P50, P90, P99 float64

	// AtOrAboveThreshold is, of the Scored functions, how many had a best
	// score >= the run's effective threshold (post-config, post-calibrate).
	AtOrAboveThreshold int
}

// analyze runs the pipeline over root and returns everything downstream stages
// need.
//
// progress receives the stage log and per-file parse warnings; pass io.Discard
// to run silently. That parameter is the whole reason this function is separate
// from runAnalyze: a hook must not write to stderr, because on SessionStart
// stderr surfaces to the user as a hook-error notice, and a routine parse
// warning is not an error anyone needs to see.
func analyze(root string, p Params, progress io.Writer) (Result, error) {
	res, err := index(root, p, progress, nil)
	if err != nil || len(res.Units) == 0 {
		return res, err
	}

	// The canonical trees are the largest thing a run holds — 54MB of a 240MB
	// live heap on moby — and after this point exactly one consumer wants them:
	// the explain sentence, which needs a label -> (round, kind) table derived
	// from them. Build that table over the whole corpus here and drop the
	// trees, so the heavy half of the pipeline runs without them.
	//
	// Here rather than inside finishAnalyze because finishAnalyze starts
	// culture on its own goroutine, and culture passes units[i] to CallTokens
	// and flowFeatures *by value* — writing a field of a unit while that runs
	// is a data race whether or not culture ever reads the field. Here rather
	// than inside index() because index() is the whole of `doppel query` and
	// `doppel fingerprint`, which want the trees and would pay for a table they
	// never read.
	res.LabelKinds = analyzer.BuildLabelKinds(res.Units, nil)
	// One pass over the trees serves both vocab-lens readers: the index every
	// pair's named-shape is scored from, and the small bodies' own bags the
	// thin-wrappers kind compares. The large bodies' bags are garbage once
	// the index has summed them. A run that renders no pair builds only the
	// small bodies' bags, as every run did before the index existed.
	if p.NoNamedShape {
		res.ThinVocab = analyzer.BuildThinVocab(res.Units)
	} else {
		vocab := analyzer.BuildVocab(res.Units)
		res.ThinVocab = analyzer.ThinVocab(res.Units, vocab)
		res.Named = fingerprint.NewLensIndex(vocab)
	}
	for i := range res.Units {
		res.Units[i].Canonical = nil
	}

	return finishAnalyze(res, p, progressOr(progress))
}

func progressOr(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// tree is what one walk of a repository reads under the run's population
// filters: its functions, and its type declarations beside them.
type tree struct {
	units []parser.CodeUnit
	types []parser.TypeUnit
}

// readTree walks root, parses every admitted file and applies the population
// filters. It is all that a struct lookup needs; index builds the corpus
// statistics on top of it.
func readTree(root string, p Params, progress io.Writer) (tree, error) {
	if err := validateMode("tests", p.TestsMode); err != nil {
		return tree{}, err
	}
	if err := validateMode("generated", p.Generated); err != nil {
		return tree{}, err
	}

	sel, unknown := parser.NewSelection(p.Languages)
	if len(unknown) > 0 {
		return tree{}, fmt.Errorf("unknown languages %v: doppel has frontends for %v", unknown, parser.Languages())
	}
	// Rejected here, before a file is read, for the same reason an unknown
	// language is: a walk rule that silently matched nothing would change the
	// corpus by a typo, and every number in the report follows from which
	// corpus it was.
	exc, err := parser.NewExcludes(p.Exclude)
	if err != nil {
		return tree{}, err
	}

	fmt.Fprintf(progress, "Scanning %s ...\n", root)
	// The walk collects paths and parses none of them: parsing is the single
	// largest stage in a run and every file is independent, so it is done
	// afterwards across all cores. See parseAll for why the order survives.
	var paths []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				// Nothing to walk: a mistyped path must not read as an empty
				// codebase.
				return err
			}
			return nil // skip unreadable entries
		}
		// The root itself is exempt from the skip rules: `doppel analyze .`
		// hands the walker a directory literally named ".", and a user who
		// points doppel at _examples/ or .config/ has already made the call.
		if d.IsDir() && path != root && exc.SkipDir(parser.RelSlash(root, path), d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		// The extension allowlist is the whole scope rule: a file is in the
		// corpus because a frontend claims it and the selection admits that
		// language. Nothing inspects contents to judge a file code-like.
		if !sel.Admits(path) {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return tree{}, fmt.Errorf("walk %s: %w", root, err)
	}
	units, types := parseAll(paths, progress)

	// Population filters, applied before any corpus statistic exists: IC,
	// dfs, culture, habitats, and arenas all model exactly the population
	// the report describes. Tests are conventionally similar by design, so
	// they form their own population rather than diluting production's;
	// generated files are near-identical by construction and, by default,
	// not part of the code anyone maintains by hand.
	units = filterTestUnits(units, p.TestsMode)
	units = filterGeneratedUnits(units, p.Generated)
	types = filterByMode(types, p.TestsMode, parser.IsTestType)
	types = filterByMode(types, p.Generated, func(t parser.TypeUnit) bool { return t.Generated })
	return tree{units: units, types: types}, nil
}

// index runs the corpus-building prefix of the pipeline: walk, parse, filter,
// tag, corpus IC, call graph, concept docs. It is everything a lookup needs
// and nothing a report does — no retrieval, no comparator, no culture.
//
// extra units are appended to the corpus before tagging, which is how a query
// probe joins: the call-graph resolver hands it resolved callees, mapper
// classifies its role against the same thresholds as everyone, and every
// corpus statistic sees it. The statistics therefore differ from a plain
// analyze by exactly the extras' own contribution, which is the honest way
// to ask how a proposed function would sit in this corpus.
func index(root string, p Params, progress io.Writer, extra []parser.CodeUnit) (Result, error) {
	progress = progressOr(progress)
	timer := newStageTimer(progress)
	read, err := readTree(root, p, progress)
	if err != nil {
		return Result{Root: root, Params: p}, err
	}
	// Extras join after the population filter: a probe is part of whatever
	// population was chosen, not a reason to change it. The type declarations
	// go no further: every number below is relative to the functions a run
	// reads, so types are a population of their own.
	read.units = append(read.units, extra...)
	timer.mark("walk + parse")
	return indexUnits(root, p, progress, timer, read.units), nil
}

// indexUnits is index over functions already read: `doppel query` reads the
// tree itself when the snippet declares both a function and a struct.
func indexUnits(root string, p Params, progress io.Writer, timer *stageTimer, units []parser.CodeUnit) Result {
	res := Result{Root: root, Params: p, Units: units,
		TagCounts:   map[ontology.TermID]int{},
		ConceptMass: map[ontology.TermID]float64{},
	}
	if len(units) == 0 {
		// An empty corpus is not an error, and it is not this function's job
		// to decide what to say about it: the text report prints a line, the
		// JSON report emits an empty snapshot, the hook stays silent.
		return res
	}

	// Corpus surprisal of the Weisfeiler-Lehman structural labels: ln(N/df)
	// over presence df, the same information measure and the same unit
	// (nats) the retrieval channels use. It is computed here, with the other
	// corpus statistics and after the population filter, so that it models
	// exactly the population the report describes — and so that a query
	// probe, which joins the corpus just above, is counted like everyone
	// else. It is what weights the code-shape score.
	bags := make([][]fingerprint.LabelCount, len(units))
	for i := range units {
		bags[i] = units[i].Fingerprint.WL
	}
	res.WL = fingerprint.LabelWeights(bags)

	// Corpus-wide compression: hash-cons every canonical body's subtrees and
	// keep the two totals the ratio needs. Computed alongside WL because it
	// is the same kind of fact — a static property of the canonical AST
	// forest over exactly this population — and never feeds any score.
	canonical := make([]*syntax.Node, len(units))
	for i := range units {
		canonical[i] = units[i].Canonical
	}
	res.ConsStats = fingerprint.ConsCorpus(canonical)
	timer.mark("corpus statistics")

	// The two statistics above are structural: they read each unit's own
	// canonical AST and nothing else, so they are computed here, first, where
	// the population is already final and no concept vocabulary exists yet.
	// Everything below is conceptual and depends on the call graph.
	//
	// The call graph comes before the lexicon, because the lexicon reads it: a
	// function's resolved callees are one of the evidence channels a concept
	// can be learned from, and the strongest one on most corpora.
	cg := concepter.BuildCallGraph(units)
	res.Graph = cg
	timer.mark("call graph")

	// Learn this corpus's concept vocabulary. The rule tagger still runs, but
	// only to seed the search: it says which functions to look at, and the
	// corpus says what those functions actually have in common. Concepts no
	// seed accounts for are discovered from feature co-occurrence, so a
	// codebase whose vocabulary nobody wrote a rule for is not silent.
	fmt.Fprintf(progress, "Learning concept vocabulary...\n")
	seeds := make([][]string, len(units))
	for i := range units {
		seeds[i] = tagger.Tag(units[i])
	}
	lex := lexicon.Build(units, cg, seeds, lexicon.DefaultOptions())
	res.Lexicon = lex
	res.UnusedSeeds = unusedSeeds(lex)
	ls := lex.Stats()
	fmt.Fprintf(progress,
		"Lexicon: %d concepts (%d seeded, %d emergent), %d/%d features above %d df, %d functions unlabeled\n",
		ls.Seeded+ls.Emergent, ls.Seeded, ls.Emergent,
		ls.FeaturesSurviving, ls.FeaturesTotal, ls.FeatureCap, ls.Untagged)
	assignments := lex.Assignments()
	for i := range units {
		units[i].Concepts = assignments[i]
	}
	timer.mark("lexicon")

	// Corpus statistics for concept matching, in two currencies. TagCounts is
	// members per concept, which is what an inventory reports; ConceptMass is
	// the summed confidence, which is what weights information content — a
	// concept carried firmly by twenty functions is more of the corpus than one
	// carried barely by twenty.
	tagCounts := make(map[ontology.TermID]int)
	conceptMass := make(map[ontology.TermID]float64)
	for i := range units {
		for _, c := range units[i].Concepts {
			id := ontology.TermID(c.ID)
			tagCounts[id]++
			conceptMass[id] += c.Confidence
		}
	}
	res.TagCounts, res.ConceptMass = tagCounts, conceptMass

	// The vocabulary is per-corpus now: the abstract interior of the taxonomy
	// survives, its fourteen authored leaves are replaced by what was learned.
	onto := ontology.WithConcepts(ontology.Default(),
		ontology.DerivedConceptTerms(ontology.Default(), lexbridge.DerivedConcepts(lex)))
	ic := ontology.NewCorpusICMass(onto, conceptMass)
	res.Onto, res.IC = onto, ic
	res.Vocab = lexbridge.Vocabulary(lex)
	timer.mark("ontology + IC")

	// Generate concept documents for every unit.
	// docs[i] describes units[i]; the pipeline relies on that alignment.

	fmt.Fprintf(progress, "Generating concept documents...\n")
	cptr := concepter.New()
	docs := mapper.Map(units, cg, cptr)
	res.Docs = docs
	timer.mark("concept docs")
	timer.total("index total")

	return res
}

// finishAnalyze is the reporting tail of the pipeline: culture modeling,
// retrieval, structural comparison, culture annotation. Split from index so a
// query can stop at the corpus without paying for any of it.
func finishAnalyze(res Result, p Params, progress io.Writer) (Result, error) {
	units, docs, cg := res.Units, res.Docs, res.Graph
	onto, ic := res.Onto, res.IC
	scorer := ontology.NewScorer(onto, ic).WithVocabulary(res.Vocab)
	comp := comparator.New(scorer)
	// A second timer, not a continuation of index's: the two halves run
	// separately (`doppel query` stops after index), so a single elapsed total
	// spanning both would be a number no caller actually experiences.
	timer := newStageTimer(progress)

	// Model the corpus's own conceptual practice: which concepts/roles/calls
	// co-occur beyond chance, and how each concept is normally realized here.
	// Root lets habitats roll up into subsystems (parent directories).
	//
	// It runs on its own goroutine because nothing between here and the pair
	// annotation below reads it, while calibration and retrieval — the two
	// stages it now runs beside — are single-threaded and together cost more
	// than it does. Safe because units and docs are read-only for the whole of
	// finishAnalyze (the pipeline's only write to a unit is in index(), where
	// the lexicon assigns concepts), and because culture never touches comp,
	// which is what calibration and the comparator share.
	//
	// A buffered channel rather than a WaitGroup and a shared variable: this is
	// one value from one producer to one consumer, and the receive is the join.
	// That is the case a channel is for, unlike the per-pair fan-out in
	// compareAll, where a channel measured slower than an atomic counter.
	type cultureResult struct {
		model *culture.Model
		ran   time.Duration
	}
	cultOpts := culture.DefaultOptions()
	cultOpts.Root = res.Root
	cultCh := make(chan cultureResult, 1)
	go func() {
		start := time.Now()
		m := culture.Build(units, docs, cg, cultOpts)
		cultCh <- cultureResult{model: m, ran: time.Since(start)}
	}()

	// Null calibration, when asked for: derive the code-shape and overlap
	// thresholds from what random unrelated pairs score in this corpus. It
	// runs before retrieval because retrieval reads the threshold, and it
	// replaces --threshold and --struct-min outright — a half-calibrated run
	// would be the mixed question Params equality exists to forbid. The
	// effective values travel in Params so a snapshot compares on what was
	// actually used.
	forkFloor := analyzer.ForkShapeFloor
	if p.Calibrate > 0 && p.Pinned {
		// Supplied, not derived — the thresholds are already in p. The fork
		// floor still has to follow them, or "alike enough" would mean two
		// different things in one run.
		forkFloor = p.Threshold
	}
	if p.Calibrate > 0 && !p.Pinned {
		// res.WL is what makes the null distribution the run's own: the same
		// corpus-weighted code-shape metric scores the random pairs as scores
		// the real ones, so the derived floor is a quantile of the very
		// quantity it will be compared against.
		r := calibrate.Run(units, docs, comp, res.WL, calibrate.DefaultOptions(p.Calibrate, p.MinNodes, res.Root))
		res.Calibration = &r
		printCalibration(progress, r)
		if r.Applied() {
			p.Threshold = r.Threshold
			forkFloor = r.Threshold
			if !p.NoOverlapFilter {
				p.StructMin = r.StructMin
			}
		}
	}
	res.Params = p
	timer.mark("calibration")

	// Multi-channel candidate retrieval: structural shape, shared concepts,
	// and shared resolved calls each retrieve per-function top-K neighbors
	// weighted by corpus rarity; the union goes to the expensive comparator.
	fmt.Fprintf(progress, "Found %d functions. Retrieving candidates...\n", len(units))
	opts := retriever.DefaultOptions()
	opts.ChannelK = p.ChannelK
	opts.Threshold = p.Threshold
	opts.MinNodes = p.MinNodes
	if p.Debug {
		opts.ChainTopN = 20 // the "full list", bounded
	}
	cands, stats := retriever.Retrieve(units, cg, onto, ic, res.WL, opts)
	res.Retrieval = stats
	printRetrievalStats(progress, stats)
	timer.mark("retrieval")

	pairs := make([]analyzer.SimilarPair, 0, len(cands))
	crossDropped, targetDropped := 0, 0
	for _, c := range cands {
		// A test and a production function are never merge candidates —
		// different build units. Nor are two functions in different
		// languages, one step further out: they do not compare on shape,
		// and merging them is not a thing anyone could do. Only reachable
		// under --tests include, or in a mixed-language corpus. Nor are two
		// files no build compiles together (`_amd64.go` / `_arm64.go`, or
		// two implementations behind a custom tag), counted apart because
		// that one fires on a default run.
		if !parser.SameBuildUnit(units[c.AIdx], units[c.BIdx]) {
			reason := dropCrossBuildTarget
			if parser.CoBuildable(units[c.AIdx], units[c.BIdx]) {
				crossDropped++
				reason = dropCrossBuildUnit
			} else {
				targetDropped++
			}
			if p.KeepDropped {
				res.Dropped = append(res.Dropped, DroppedPair{Pair: candidatePair(c), Reason: reason})
			}
			continue
		}
		pairs = append(pairs, candidatePair(c))
	}
	if crossDropped > 0 {
		fmt.Fprintf(progress, "  %d cross test/prod pairs dropped\n", crossDropped)
	}
	if targetDropped > 0 {
		fmt.Fprintf(progress, "  %d cross build-target pairs dropped (no build compiles both files)\n", targetDropped)
	}

	// Attach structural evidence to every candidate pair.
	if len(pairs) > 0 {
		fmt.Fprintf(progress, "Running structural comparison on %d pairs...\n", len(pairs))
		compareAll(pairs, docs, comp)

		// Nearest-neighbour code-shape distribution, over exactly this set:
		// the retrieval union with every pair's exact fingerprint.Breakdown
		// already attached, before --struct-min can drop any of them. That
		// filter is a selection stage for the *report*, not a reason to
		// declare a function neighbourless.
		res.NN = nnDistribution(pairs, len(units), p.Threshold)
		res.Views = viewStats(pairs)
		if res.Views.WithFeature > 0 {
			fmt.Fprintf(progress, "  Concept views: %d of %d compared pairs disagree with the taxonomy (%d vocabulary the tree misses, %d kinship the vocabularies lack)",
				res.Views.Disagree, res.Views.WithFeature, res.Views.FeatureOnly, res.Views.TaxonomyOnly)
			if n := res.Vocab.Truncated(); n > 0 {
				fmt.Fprintf(progress, "; %d concepts cut to their strongest %d features", n, ontology.MaxVocabularyFeatures)
			}
			fmt.Fprintln(progress)
		}

		if p.StructMin > 0 {
			if p.KeepDropped {
				for _, pr := range pairs {
					if pr.Evidence == nil || pr.Evidence.OverlapScore < p.StructMin {
						res.Dropped = append(res.Dropped, DroppedPair{Pair: pr, Reason: dropBelowStructMin})
					}
				}
			}
			pairs = filterByOverlap(pairs, p.StructMin)
			fmt.Fprintf(progress, "  %d pairs remain after struct-min=%.2f filter\n", len(pairs), p.StructMin)
		}
	} else {
		res.NN = nnDistribution(nil, len(units), p.Threshold)
	}
	timer.mark("comparison")

	// The explain sentence's naming table, built once over exactly the units
	// these pairs reference rather than once per pair. Explain runs on every
	// surviving pair, so the per-pair form re-walked one unit's canonical tree
	// once for every pair it appeared in — measured at 797MB, 21% of a run's
	// allocation, on moby.
	// analyze builds this over the whole corpus before releasing the canonical
	// trees; a caller that reached finishAnalyze without going through it still
	// has the trees, so build the narrower table from the pairs at hand.
	labelKinds := res.LabelKinds
	if labelKinds == nil {
		explainIdx := make([]int, 0, 2*len(pairs))
		for i := range pairs {
			explainIdx = append(explainIdx, pairs[i].AIdx, pairs[i].BIdx)
		}
		labelKinds = analyzer.BuildLabelKinds(units, explainIdx)
	}
	thinVocab := res.ThinVocab
	if thinVocab == nil {
		thinVocab = analyzer.BuildThinVocab(units)
	}

	// Join culture. Unconditional and before anything reads it: an early return
	// between the spawn above and this point would leak the goroutine and leave
	// res.Culture nil, so there must not be one.
	cr := <-cultCh
	cult := cr.model
	res.Culture = cult
	cs := cult.Stats()
	fmt.Fprintf(progress, "Culture: %d concepts modeled, %d associations, %d unusual realizations\n",
		cs.ConceptsModeled, cs.AssociationCount, cs.UnusualRealizations)
	printHabitatSummary(progress, cs)
	printArenaSummary(progress, cs)
	timer.markOverlapped("culture + habitats", cr.ran)

	// Annotate surviving pairs with unusual concept realizations and habitat
	// misfits — positional lookup, like Evidence attachment; never name-keyed.
	// classify sets a pair's kind, its explain sentence and its named-shape;
	// it runs on every surviving pair and, under KeepDropped, on the
	// struct-min drops too, so a decisions log can say what a dropped pair
	// would have read as.
	classify := func(pr *analyzer.SimilarPair) {
		a, b := &units[pr.AIdx], &units[pr.BIdx]
		pr.Kind = analyzer.ClassifyPairIn(*a, *b, pr.Score, forkFloor, analyzer.PairContext{
			ResolvedA: docs[pr.AIdx].ResolvedCallees, ResolvedB: docs[pr.BIdx].ResolvedCallees,
			VocabA: thinVocab[pr.AIdx], VocabB: thinVocab[pr.BIdx],
			CallersA: docs[pr.AIdx].Callers, CallersB: docs[pr.BIdx].Callers,
			CallerPkgsA: docs[pr.AIdx].CallerPackages, CallerPkgsB: docs[pr.BIdx].CallerPackages,
		})
		pr.Explain = analyzer.ExplainWith(*a, *b, labelKinds)
		if res.Named != nil {
			pr.NamedShape, pr.HasNamedShape = res.Named.Jaccard(pr.AIdx, pr.BIdx), true
		}
	}
	profiles := newProfileCache(cult, len(units))
	for i := range pairs {
		// Resolved once per pair: a SimilarPair names its units by index, and
		// this loop is the one place that wants both of them whole.
		a, b := units[pairs[i].AIdx], units[pairs[i].BIdx]
		pairs[i].Culture = cultureNotes(cult, pairs[i].AIdx, pairs[i].BIdx,
			parser.ConceptIDs(a.Concepts), parser.ConceptIDs(b.Concepts))
		pairs[i].Habitat = habitatNotes(cult, pairs[i].AIdx, pairs[i].BIdx, a.Package, b.Package)
		classify(&pairs[i])
		pairs[i].Profile = profiles.pair(pairs[i].AIdx, pairs[i].BIdx,
			parser.ConceptIDs(a.Concepts), parser.ConceptIDs(b.Concepts))
	}
	for i := range res.Dropped {
		if res.Dropped[i].Reason == dropBelowStructMin {
			classify(&res.Dropped[i].Pair)
		}
	}
	res.Pairs = pairs
	timer.mark("pair annotation")
	timer.total("report total")

	return res, nil
}

// candidatePair materializes one retrieval candidate as a SimilarPair, with
// no evidence attached yet.
func candidatePair(c retriever.Candidate) analyzer.SimilarPair {
	return analyzer.SimilarPair{
		AIdx:      c.AIdx,
		BIdx:      c.BIdx,
		Score:     c.Breakdown.Score,
		Breakdown: c.Breakdown,
		Retrieval: &analyzer.Retrieval{
			Shape:      c.Shape,
			Concept:    c.Concept,
			Call:       c.Call,
			Total:      c.Total,
			TrophicSim: c.TrophicSim,
			CallSim:    c.CallSim,
			Channels:   c.Channels,
			Chains:     sharedChains(c.Chains),
		},
	}
}

// validateMode checks a population selector. --tests and --generated take the
// same three values and produce the same message, so they share one check
// parameterized by flag name rather than drifting as two copies.
func validateMode(flag, mode string) error {
	switch mode {
	case "include", "exclude", "only":
		return nil
	}
	return fmt.Errorf("invalid --%s value %q: want include, exclude, or only", flag, mode)
}

// filterByOverlap drops pairs below the structural overlap threshold. A
// non-positive minimum keeps everything.
//
// It allocates rather than reslicing in place. The obvious `filtered :=
// pairs[:0]` shares a backing array with its input, so filtering would quietly
// rewrite whatever else still holds the unfiltered slice.
func filterByOverlap(pairs []analyzer.SimilarPair, min float64) []analyzer.SimilarPair {
	if min <= 0 {
		return pairs
	}
	// Counted first, then allocated exactly. Sizing at len(pairs) reserved the
	// whole union — 40 203 pairs on moby against 18 461 survivors — and the
	// slice is the largest retained object in a run, so the unused half was
	// live heap for the rest of it.
	n := 0
	for i := range pairs {
		if pairs[i].Evidence != nil && pairs[i].Evidence.OverlapScore >= min {
			n++
		}
	}
	out := make([]analyzer.SimilarPair, 0, n)
	for _, p := range pairs {
		if p.Evidence != nil && p.Evidence.OverlapScore >= min {
			out = append(out, p)
		}
	}
	return out
}

// languageSelection is the run's language allowlist. Errors are impossible
// here: index() rejects an unknown language before any unit is parsed, so by
// the time a snapshot exists the selection has already been validated.
func languageSelection(p Params) parser.Selection {
	sel, _ := parser.NewSelection(p.Languages)
	return sel
}

// excludePatterns is the run's configured directory exclusions, normalised the
// way a snapshot records them. Errors are impossible here: index() rejects a
// malformed pattern before any file is walked, so by the time a snapshot
// exists the patterns have already been validated.
func excludePatterns(p Params) []string {
	exc, _ := parser.NewExcludes(p.Exclude)
	return exc.Patterns()
}

// nnDistribution computes each function's best code-shape score among pairs,
// which must be the retrieval union with Score already set on every entry
// (true of both branches that call this: the full pre-struct-min set, and
// nil when retrieval found nothing to compare).
//
// A function's best score is the maximum Score over every pair it appears in
// as either side, tracked in a plain index-sized slice rather than a map: the
// result is a pointwise maximum, so it cannot depend on the order pairs
// arrive in, and no sort is needed to make that true. total is len(units) —
// the population Scored is drawn from and NOT how many were scored, since a
// function retrieval never paired with anyone contributes nothing here. That
// is the recall bound every renderer of NNStats must repeat: this is the
// distribution over what retrieval's three bounded channels actually found,
// never an exhaustive O(n^2) nearest-neighbour search.
func nnDistribution(pairs []analyzer.SimilarPair, total int, threshold float64) NNStats {
	best := make([]float64, total)
	has := make([]bool, total)
	for _, p := range pairs {
		for _, idx := range [2]int{p.AIdx, p.BIdx} {
			if idx < 0 || idx >= total {
				continue
			}
			if !has[idx] || p.Score > best[idx] {
				best[idx], has[idx] = p.Score, true
			}
		}
	}
	scores := make([]float64, 0, total)
	for i := 0; i < total; i++ {
		if has[i] {
			scores = append(scores, best[i])
		}
	}
	sort.Float64s(scores)

	atOrAbove := 0
	for _, s := range scores {
		if s >= threshold {
			atOrAbove++
		}
	}
	return NNStats{
		Total:              total,
		Scored:             len(scores),
		P50:                calibrate.Quantile(scores, 0.50),
		P90:                calibrate.Quantile(scores, 0.90),
		P99:                calibrate.Quantile(scores, 0.99),
		AtOrAboveThreshold: atOrAbove,
	}
}

// snapshotOf converts a run into the comparable record of it.
func snapshotOf(res Result, pairs []analyzer.SimilarPair) snapshot.Snapshot {
	return snapshot.Build(res.Units, res.Docs, pairs, res.TagCounts, res.UnusedSeeds, res.Root, buildVersion(),
		snapshot.Params{
			Threshold:  res.Params.Threshold,
			Top:        res.Params.TopN,
			MinNodes:   res.Params.MinNodes,
			StructMin:  res.Params.StructMin,
			ChannelK:   res.Params.ChannelK,
			MaxPerFunc: res.Params.MaxPerFunc,
			TestsMode:  res.Params.TestsMode,
			Generated:  res.Params.Generated,
			Calibrate:  res.Params.Calibrate,
			// Names() resolves an empty selection to the concrete list of
			// languages actually read, so a baseline never records "whatever
			// was built in" — which would compare equal across two builds
			// that read different corpora.
			Languages: languageSelection(res.Params).Names(),
			// The configured patterns only. The built-in blocklist is a
			// property of the doppel build, like the frontend set behind
			// Names(), and a baseline already refuses across builds.
			Exclude: excludePatterns(res.Params),
		},
		snapshot.CorpusMetrics{
			TotalNodes:           res.ConsStats.TotalNodes,
			UniqueSubtrees:       res.ConsStats.UniqueSubtrees,
			NNTotal:              res.NN.Total,
			NNScored:             res.NN.Scored,
			NNP50:                res.NN.P50,
			NNP90:                res.NN.P90,
			NNP99:                res.NN.P99,
			NNAtOrAboveThreshold: res.NN.AtOrAboveThreshold,
		})
}

// viewStats counts the concept views' agreement over the compared pairs.
func viewStats(pairs []analyzer.SimilarPair) ViewStats {
	var s ViewStats
	for _, p := range pairs {
		if p.Evidence == nil {
			continue
		}
		s.Compared++
		v := p.Evidence.Views
		if !v.HasFeature {
			continue
		}
		s.WithFeature++
		if !v.Disagree {
			continue
		}
		s.Disagree++
		if v.Feature > v.Shape {
			s.FeatureOnly++
		} else {
			s.TaxonomyOnly++
		}
	}
	return s
}

// unusedSeeds is the seed vocabulary minus the seeds that grew a concept: the
// kinds of work this corpus shows no practice for.
//
// It replaces the old "concept tags with no occurrence" list, which compared a
// run against the fourteen authored leaves. Those leaves are seeds now and
// never appear in a derived vocabulary, so that comparison would report all
// fourteen as absent on every corpus — confidently, and always wrongly.
func unusedSeeds(lex *lexicon.Model) []string {
	grown := make(map[string]bool)
	for _, s := range lex.GrownSeeds() {
		grown[s] = true
	}
	var out []string
	for _, c := range tagger.Concepts() {
		if !grown[c] {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}
