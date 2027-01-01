# Doppel

Go CLI tool that measures **architectural erosion** in a Go codebase — the gap between the structure
a project intends and the one it has — and surfaces it as merge candidates: functions or methods
that do similar enough work to warrant consolidation.

## Goal

**The target is erosion by locally reasonable edit.** Every duplicate this tool finds was defensible
when it was written: the author needed a retry loop and writing one cost less than finding the
existing one; a handler was forked for a second provider and the two aged apart. No rule was
violated, so nothing in review or in a linter could have caught it — erosion is a property of the
corpus, not of a diff, and that is the whole reason the pipeline reads every function at once rather
than reading a change. Weigh proposals against it: a feature that only helps someone judge a single
function in isolation is off-target, however good the signal.

Perry & Wolf (1992) split this in two — *erosion* is violating the architecture, *drift* is
insensitivity to it. Strictly, doppel is aimed at their drift; violations are what a linter is for.
These docs use "erosion" as the umbrella term because that is how it is generally read, and reserve
"drift" for the narrower per-function sense the culture and habitat notes carry.

**What that rules out, by construction.** No declared architecture is read, so a layering violation
is invisible. No git history, so authorship, age and churn are invisible. No config or deploy state,
so configuration drift is a different tool's problem. The corpus is the only norm doppel has — which
is exactly why every judgment it makes is corpus-relative (roles, typicality, habitat fit, IC), the
caveat that recurs throughout this file.

Spot duplication that text-based tools miss. Doppel fingerprints each function from its AST and
cross-checks matches against call-graph context, so it finds pairs that share shape and role rather
than string overlap. The output is a ranked list of merge candidates with two scores and evidence
explaining *why* they are similar.

**The tool is fully self-contained.** No network, no LLM, no model, no cache. It was built around
Ollama embeddings originally; that entire pass was removed. Anything suggesting otherwise is stale.
The corollary worth internalizing: **every score is deterministic**, so an unchanged tree must
produce a byte-identical report. Treat a nondeterministic report as a bug (map iteration order is
the usual culprit — see `sortedKeys` in `mapper`, the tie-breaks in `retriever` (`topK`, union key
sort), and `analyzer.SortByEvidence`). That holds **across platforms and across spellings of the
root**, and two runs on one machine cannot check that half. A path hashed the way the walk spelled
it (backslashes on Windows, absolute under an absolute root) once made one commit calibrate to
different floors on Windows than on Linux, identically on every run. Anything that hashes, sorts
or tie-breaks on a path reads it root-relative and slash-separated (`parser.RelSlash`), never
`CodeUnit.File` raw. See
*Calibration*, and the `cross-platform` CI job that now compares the three OSes. It holds **across
architectures** too, which is a property of arithmetic rather than of paths: arm64 fuses `x*y + z`
into one FMA where amd64 does not, and the standard library's `math.Log` and `math.Exp` give
different bits on the two. So a product that feeds a sum is written `float64(x*y)`, every log and
exp goes through `internal/detmath`, and `task fma-check` fails on any fusion the arm64 compiler
still finds — see *Floating point is the same on every architecture* under *Conventions*.

## Pipeline

The pipeline lives in `cmd/pipeline.go`, split in two: `index()` is the corpus-building prefix
(walk → parse → filter → WL/cons corpus statistics → call graph → learn concepts → IC → mapper), `finishAnalyze()` is the reporting tail
(culture, retrieval, comparison, annotation), and `analyze()` is exactly the two in sequence — the
split is a pure refactoring, verified byte-identical on `--format json`. `runAnalyze` in
`cmd/analyze.go` is the CLI wrapper that supplies flags and renders, and `cmd/hook.go` is the other
`analyze()` caller. `index()` is itself `readTree()` (walk, parse, population filters) and then
`indexUnits()`. `cmd/query.go` calls those two: a function lookup needs the corpus, not the report,
and a struct lookup needs only `readTree()` (see *Structs*).

`index()` takes `extra` units appended after the population filter — that is how a query probe
joins the corpus. Appending before anything runs is the load-bearing choice: the call-graph
resolver hands the probe resolved callees, mapper classifies its role against the same thresholds
as everyone, and every corpus statistic sees it — so query statistics differ from a plain analyze
by exactly the probe's own contribution, which is the honest way to ask how a proposed function
would sit in this corpus. `retriever.Probe` (or a `retriever.Prober` holding its indexes across probes) then runs the same three channels, gates and evidence
arithmetic as `Retrieve`, narrowed to the probe's admission turn (`admitFor`, extracted from each
channel's loop; the shared `evaluate` tail keeps the two from drifting). Query ranking is
`Total × (1 + Locality)` where locality is the fraction of the probe's depth-2 call-graph ball the
candidate inhabits — a ranking key only, displayed unblended, ties broken by code-shape then index.
`--near` names the package a bare snippet is wrapped in, which is what makes its bare-name calls
resolve (and locality light up); query's `--channel-k` defaults to 10, not 5, because a probe's
retrieval costs one function's worth and an exact-clone family larger than K gets cut on an index
tie-break. Stages 1-8 below are
`analyze()`; stage 9 belongs to the caller, because ranking is a presentation choice and the two
callers make it differently. `analyze()` takes a progress writer rather than using `os.Stderr`
directly: a hook must stay silent, since stderr from a SessionStart hook surfaces to the user as a
broken-tool notice. Stages in execution order:

1. **Walk & parse** — `filepath.WalkDir` + `parser.ShouldSkipDir`, then `parser.Parse` per file whose extension a frontend claims and `--languages` admits → `[]CodeUnit`. Unreadable files and parse errors are warned about on the progress writer and skipped, never fatal; a root that cannot be read is an error. The frontend produces a `syntax.File` — and, where it has a canonicalizer, the canonical body alongside the body as written; `fingerprint.Build` (which fills the WL bag from `syntax.Func.Shape`) and `extractSignals` (the seed rules' evidence) then run over the IR.
2. **Structural corpus statistics** — `fingerprint.LabelWeights` over every unit's WL bag (`Result.WL`, the `ln(N/df)` label surprisal that makes code shape corpus-weighted) and `fingerprint.ConsCorpus` over every canonical body (`Result.ConsStats`, the compression ratio). Both read each unit's own canonical tree and nothing else, which is why they come first: the population is settled and no concept vocabulary exists yet. Everything below is conceptual and needs the call graph.
3. **Build call graph** — `concepter.BuildCallGraph(units)` → `concepter.Graph`, both directions over **qualified names** (`package.Name`, methods keeping their receiver: `comparator.*Comparator.Compare`). A resolver maps each raw callee string to at most one unit: import-qualified selectors through the file's recorded import bindings (aliases included), variable-receiver method calls only when the method name is unique corpus-wide, bare names to the same-package function. Ambiguity drops the edge; recursion is excluded; only repo-internal edges exist. It runs **before** concepts now, because resolved calls are one of the channels a concept is learned from — and still before concept docs, which need caller lists.
4. **Learn concepts** — `lexicon.Build(units, cg, seeds, …)` fills `unit.Concepts`: corpus-derived concepts with graded membership (see *The learned lexicon*). `tagger.Tag` still runs, but only to produce `seeds` — which functions a concept search starts from, and nothing else. Member counts and summed confidence feed the corpus IC in the same loop, and the learned concepts become the taxonomy's leaves for this run via `ontology.WithConcepts`.
5. **Generate + enrich concept docs** — `concepter.New()` makes bare docs; **`mapper.Map` does the real work**: attaches qualified callers, resolved internal callees, and the depth-2 call-graph neighborhood; derives per-corpus role thresholds from the resolved degree distribution and classifies; aggregates caller/callee concepts (as graded `[]parser.Concept`, each keeping the strongest confidence any neighbour asserted) and packages from resolved edges. `culture.Build` then models the corpus's conceptual practice (see *Corpus culture*); its summary goes to stderr, and after the struct-min filter each surviving pair gets `Culture` notes for atypical realizations of its **shared** tags (positional attachment, like Evidence).
6. **Candidate retrieval** — `retriever.Retrieve` runs three per-function top-K channels (WL-label IDF, concept IC, resolved-call IDF — see *Candidate retrieval* below), unions and dedupes them, and computes definitive per-pair evidence masses plus the exact `fingerprint.Breakdown` for every union pair. Retrieval stats go to stderr. `cmd` materializes the candidates into `analyzer.SimilarPair`s (with `Retrieval` set). `analyzer.FindSimilar` still exists as the simple library API but the pipeline no longer calls it.
7. **Structural comparison** — a `comparator.Comparator` built over a corpus-weighted `ontology.Scorer` scores **every** candidate pair → `pair.Evidence`. Concept and role signals go through the ontology hierarchy, not string equality, and concept matching is weighted by information content computed from this run's tag counts — sharing a near-universal tag is weak evidence, sharing a rare one is strong.
8. **Structural filter** — when `--struct-min > 0`, pairs below that overlap score are **dropped**. This is a selection stage, not just annotation.
9. **Rank + report** — `analyzer.SortForReport` orders by corroborated evidence (`Total × OverlapScore × Score² × TrophicSim²`, then code-shape, then `AIdx`/`BIdx`), applies the `--max-per-func` diversity cap greedily with backfill, and truncates to `--top`. The text and markdown lists are first cut by `--non-merges` (default: leave out the kinds that say a pair is not a merge — see *Pair kinds*), before the cap, so a pair nobody is shown uses no quota. `reporter.Print` to stdout always; `--output` additionally writes markdown, or the dashboard when the path ends `.html`. Both take a `reporter.Meta`; `--debug` adds per-pair retrieval provenance.

`docs[i]` describes `units[i]`, and `SimilarPair` carries `AIdx`/`BIdx` into that slice. Evidence
attachment is a positional lookup, deliberately — an earlier version keyed it on
`Package + "." + Name` while the call graph keyed on bare names, so lookups silently missed and
`--struct-min` then dropped the pair. Do not reintroduce name-keyed lookups between these stages.

## Module layout

```
main.go         Thin entry point → cmd.Execute()
cmd/            CLI commands (Cobra).
  root.go       rootCmd, Execute()
  analyze.go    Pipeline orchestrator; analyze's own flags (each command registers its own in init)
  families.go   doppel families: the census view, plus analyze's family stage
  fingerprint.go doppel fingerprint: one function's fingerprint, or two functions' label merge, for verifying the score by hand;
                --label maps a bag row's hash back to the canonical subtree that produced it
  overview.go   Queries the corpus model (culture, ontology, call graph) into reporter.Overview
  dashboard.go  Assembles dashboard.Payload — the semantic model the HTML page draws
  pipeline.go   index() + finishAnalyze(): the pipeline split into corpus-building prefix and reporting tail; filterByOverlap; snapshotOf
  compare_parallel.go compareAll: pair scoring across cores, over forked comparators
  parse_parallel.go   parseAll: file parsing across cores, results reassembled in path order
  timing.go     DOPPEL_TIMING=1: per-stage wall clock on the progress writer
  profile.go    --cpuprofile / --memprofile, hidden persistent flags on the root command
  query.go      doppel query: check a proposed function (a snippet on stdin) against the corpus, locality-weighted,
                and a proposed struct against the corpus's structs by field name
  verdict.go    doppel verdict: record what was done with a pair, and why, as a label in the main checkout's .doppel/verdicts.json
  decisions.go  analyze --decisions: every retrieved pair's fate and merge-verdict gates, as JSON for labelling
  nonmerges.go  analyze --non-merges: which pairs the text and markdown lists show by kind, cut before the cap walk
  moves.go      doppel moves: functions only another package uses, the helpers that move along, and what blocks the move
  movestage.go  analyze's moves stage: the same analysis for the report, pinned to linux/amd64, offline, never fatal
  config.go     .doppel.json loading (AnalysisConfig), flag precedence, hookParams
  hook.go       doppel hook session-start / user-prompt / pre-tool / post-edit / stop: the five Claude Code
                hook entry points, plus `hook view` (the plugin mod's read of the Stop hook's report), and baseline file I/O
  postedit.go   doppel hook post-edit: probe the functions an Edit/Write wrote against the post-edit corpus
  diff.go       doppel diff: match two snapshot files' functions to each other; -o writes the delta report as markdown, or the review page for *.html; exit codes 0/1/2
  timeline.go   doppel timeline: N snapshot files as one steppable history; refuses a series whose steps disagree about the operating point
  timeline_text.go  the terminal form of a series
  version.go    build identity, for deciding whether a baseline is still comparable
  ontology.go   doppel ontology: print the vocabulary, check its axioms
internal/
  syntax/       The language-neutral IR: Kind/Role/Node/Func/File and Inspect. Imports nothing from this module
  gofront/      The Go frontend: the only package that imports go/ast. gofront.go maps *ast.File → syntax.File and runs canon; syntax_map.go is the node-for-node mapper;
                target.go is the file's GOOS/GOARCH target set (filename suffix + //go:build) and its Variant
                (constraint text + the names it declares), both of which SameBuildUnit reads;
                types.go reads package-level structs into syntax.File.Types, field types qualified by package name;
                render.go re-derives one function's canonical tree with a go/printer render per node, for the --label view
  lexfront/     The language-agnostic frontend: spec.go is the per-language table, lexer.go tokenizes, segment.go finds functions, build.go builds the shallow tree
  parser/       frontend.go owns the Frontend interface, the extension registry, IsTestFile and SameBuildUnit; parser.go is the neutral syntax.File → CodeUnit projection;
                exclude.go is the walk rule cmd and bench share — DefaultExcludes, ShouldSkipDir, the per-run Excludes --exclude configures, and RelSlash, the root-relative slash path every surface and the calibration identity read; signals.go extracts the tagger's evidence channels over the IR; go_parser.go and lex_parser.go are the two registry adapters;
                types.go is TypeUnit, the struct population ParseFile returns beside the CodeUnits, see *Structs*
  canon/        Canonical Go AST shapes with a per-function rule log: canon.go + rules.go (the rule
                set and canon.Version), alpha.go (rename), clone.go, key.go. Go-only by nature;
                imported by gofront (to run it) and by analyzer (to name its rules)
  fingerprint/  Token shingles + control-flow histogram + signature types over the neutral IR; the code-similarity score
                wl.go is the WL label bag; wlexplain.go names its shallow labels for reports;
                wlsource.go maps a label back to its nodes (LabelChains, the per-node label vectors; Outline, the hashed extent);
                cons.go hash-conses the canonical forest; wlcodec.go encodes bags for the snapshot;
                lens.go reads one tree under five lenses (skeleton, shape, ordered, vocab, verbatim) — measured only,
                except the vocab lens, which lensindex.go scores on every pair as the reported named-shape
  ontology/     The formal vocabulary: entity kinds, typed relations, concept taxonomy, roles, axioms;
                vocabulary.go is the corpus-derived side table of what each learned concept is made of,
                and the feature view of concept relatedness that reads it
  tagger/       The 14 seed rules: AST-signal matching → founding member sets for the lexicon
  lexbridge/    DerivedConcepts + Vocabulary: the lexicon → ontology translation cmd and bench share
  lexicon/      Learns the corpus's own concepts: features.go (evidence channels), expand.go (seeded PMI expansion), emerge.go (clique clustering), name.go
  clique/       Deterministic maximal-clique enumeration and components, shared by family and lexicon
  parallel/     Blocks / BlocksWith: the one fan-out primitive — an atomic block counter with per-worker state
  detmath/      Log and Exp with one answer on every architecture, in place of math's; imports nothing from this module
  concepter/    ConceptDoc; callgraph.go (BuildCallGraph); role.go (ClassifyRole, role constants);
                calltokens.go (the resolved-call token view retriever, culture and lexicon share);
                locality.go (query's locality weight, shared with the plant harness)
  mapper/       Where enrichment actually happens: callers, role classification, aggregated concepts/packages
  retriever/    Multi-channel candidate retrieval: shape.go / concept.go / calls.go inverted indexes, retriever.go union + evidence
                admit.go is the per-unit admission fan-out the three channels share; memo.go the sharded pair memo that let them run at all;
                probeorder.go the order query reports a probe's matches in (ProbeLess)
  culture/      Corpus-culture model: ecology.go (PMI), prototype.go (prototypes + typicality), habitat.go (fit), convention.go
  analyzer/     SimilarPair + Retrieval types; FindSimilar (library API); rank.go: SortForReport (the report's ranking) and SortByEvidence (the plain-Total library one); kind.go + stem.go (pair kinds), lenskind.go (the mirror, thin-wrapper and different-calls kinds), subsystem.go (the subsystem-copies kind); explain.go (rule-attributed pair sentences)
  comparator/   Weighted structural overlap scoring (12 signals → 0.0–1.0 composite); options.go is the
                exhibits blend — how the concept views combine into that one slot
  family/       Near-duplicate families: components + edge completion + maximal cliques over the pair graph
  moves/        doppel moves' analysis, Go-only and type-checked: load.go (go list -export + go/types),
                graph.go (the reference graph between package-level symbols, CHA dispatch edges),
                moves.go (candidates, the helper closure, blockers), files.go (test and build-excluded files, by name)
  members/      Pairs and families of structs by the field names they share: members.go (the score, the ranking), evidence.go
                (twin methods, field-by-field copies, the boundary-copy kind), family.go, list.go (a family shown once):
                read by bench alone. lookup.go is one struct against a corpus, for `doppel query`. See *Structs*
  snapshot/     One analysis run as comparable plain data: schema + Build, and Diff over two of them
  identity/     Matches two snapshots' functions to each other by WL bag and classifies each into one of eight classes; render.go is the text + JSON report
                delta.go adds the pairs those changes created or dissolved; deltarender.go is the delta report's text + markdown form
                series.go chains N snapshots: N-1 consecutive deltas plus one Track per function lifeline
  reporter/     Plain-text (stdout), Markdown (--output), JSON (--format json), and the five hook digests
                (impact.go: ConceptDigest, ImpactDigest, AgentDigest; scope.go: ScopeDigest, AdviceDigest;
                view.go: SessionViewOf, the band and pane text the plugin's mod draws)
                fingerprint.go is the fingerprint view: the whole weighted bag of one function, or the
                shared / only-A / only-B partition of two, whose masses reproduce the WL Jaccard exactly;
                labelsource.go is its --label half, the node(s) behind one hash
                overview.go + mermaid.go render the corpus model into the markdown report only
  dashboard/    The three HTML pages: payload.go + assets/(shell.html, core.js, one script and one
                stylesheet per screen — triage, atlas, briefing, case — boot.js, app.css) is the
                single-run dashboard (--output *.html); timeline.go + assets/(timeline.html,
                timeline.js, timeline.css) is the series page (doppel timeline -o *.html);
                audit.go + assets/(audit.html, audit.js, audit.css) is the two-run review page
                (doppel diff -o *.html). render.go inlines each into its shell; all share vendor/
                and app.css, and all three load ui.js (the payload-free helpers) ahead of their own script
  labels/       The labels-file schema: verdicts, decisions, blockers, Parse and its validation; read by bench, written by doppel verdict
  bench/        Measurement harness: golden-ranking scorer, the pinned public corpus ladder, per-stage benchmarks, example generator
examples/       Committed real reports for each corpus rung, plus labels/ (committed golden reviews) — see examples/README.md
scripts/        timeline.sh: walks a git history and analyses each revision at one pinned operating point.
                postedit-replay.sh: replays a history through `doppel hook post-edit`, one session per commit — the post-edit floor's measurement.
                clone-baseline.sh: runs dupl (installed into GOBIN, never go.mod) over the ladder for TestBaselines' method 8, or over one tree with -r.
                ranker-outcomes.sh: ranks a corpus at the cost study's T under every baseline (TestRankingsAt) and judges the lists on T..pin (`historylabel compare`);
                -s clones runs dupl on the T tree and lists doppel beside clone detectors that search the whole tree (TestCloneRankingsAt);
                -s size adds the size-aware rank variants (TestSizeRankingsAt) and judges under -sweep-scope commit.
                history-clone.sh: sourced by cost-study.sh, rolling-origin.sh, history-labels.sh and new-codebases.sh — where a corpus's URL, pin and full-history clone come from.
                new-codebases.sh: select | judge | summary, the study in examples/new-codebases.md with its order of steps enforced.
                Each takes -r <url> -p <pin> for a repository outside the ladder.
                history-labels.sh + historylabel/ (its own Go module): derives golden labels from what maintainers did to each pair in git history.
                The only code in the repo that reads git history, and deliberately outside the doppel module
                (cmd/hookgit.go reads HEAD for the Stop hook's baseline and for a recorded verdict's commit, and the main checkout's location
                for the shared verdicts file, and nothing else — see the hook contract)
```

Eight helpers are deliberately shared rather than copied, because doppel found each
of them as an exact clone of itself: `parser.ShouldSkipDir` (the walk rule — `cmd` walks
with it and `internal/bench` mirrored it by hand, which is how the harness could have
silently measured a different corpus than the tool), `parser.RelSlash` (the path rule
`cmd` and `reporter` both described as "mirrors the snapshot's"; it moved down from `snapshot`
when `calibrate`, which may not import `snapshot` and through it `analyzer`, needed it for
its identity hash), `gofront.printType` (once `fingerprint.PrintType`: the one type rendering
behind both `Signature` and `Fingerprint.Types`, which `parser` reads through
`syntax.Param.Type` and wraps only to keep its `"?"` fallback), `cmd.validateMode` (one check
for `--tests` and `--generated`, parameterized
by flag name), `internal/clique` (the Bron–Kerbosch enumerator `family` needed for the pair
graph and `lexicon` needs for the feature graph, with the same non-transitivity argument),
`concepter.Graded` (the `[]parser.Concept` → `[]ontology.WeightedTerm` conversion both
`comparator` and `retriever` need), `internal/parallel` (the atomic-block fan-out the parse,
compare and arena stages all run — extracted at the third copy, and the first of these that
*had* to become a package, since `internal/culture` cannot import `cmd` where the first two
live), and `internal/lexbridge` (`DerivedConcepts` and `Vocabulary`, the lexicon → ontology
translation `cmd` and `internal/bench` each carried a copy of, under a comment saying the two
"must move together" — doppel ranked them #4 and #7 on its own source, code-shape 1.00; a
package because `internal/bench` cannot import `cmd`). Do not reintroduce a local copy of any of them.

`internal/detmath` sits outside every rule below: it imports nothing from this module and stands in
for `math.Log` and `math.Exp`, so any package may import it, and "imports nothing from this module"
below means nothing *else* — `ontology`'s IC and `culture`'s PMI are logs like any other.

Dependency directions that must hold: `analyzer` imports `comparator` (for the `Evidence` field), so
`comparator` must never import `analyzer`. `parser` imports `fingerprint`, so `fingerprint` must
never import `parser` — it works on `syntax.Node` directly, and imports no frontend. `syntax`
imports nothing from this module, the same rule `ontology` and `clique` follow. `gofront` imports
`syntax` and `canon` and must never import `parser`: a frontend depending on the registry that
dispatches to it is the cycle the split exists to avoid. `canon` imports nothing from this module
either — it is `go/ast`-typed and Go-only, imported by `gofront` (which runs it) and by `analyzer`
(which names its rules for a report), and by nothing else. `ontology` imports nothing from this
module and must stay that way: `tagger`, `concepter` and `comparator` all depend on it. `retriever`
imports `parser`, `fingerprint`, `concepter`, `ontology` and must never import `analyzer` or
`comparator` — `cmd` bridges retriever candidates into `analyzer.SimilarPair`. `culture` imports
`parser`, `concepter`, `fingerprint` only (not `ontology` directly — it is a count model over
concept names) and nothing imports it except `cmd`, which bridges its findings into
`analyzer.CultureNote`. `family` imports `parser`, `fingerprint`, `analyzer` and `clique`; `cmd`
and `reporter` import it. `lexicon` imports `parser`, `fingerprint`, `concepter` and `clique` and
must never import `ontology` or `tagger` — it learns names, it does not reason about a vocabulary,
and `lexbridge` (imported by `cmd` and `internal/bench`, importing only `lexicon` and `ontology`)
bridges its concepts into an ontology term table. `clique` imports nothing. `dashboard`
imports **nothing from this module at all** — its payload is plain data and its renderer is
`html/template` plus `embed` — which is what keeps the page's data contract from quietly acquiring
pipeline types; `cmd` bridges a finished run into it, exactly as it does for `reporter.Overview`.
`identity` imports `fingerprint` and `snapshot` only, and `reporter` imports `identity` — that edge
is one-way and must stay so: `identity` models what happened between two runs, `reporter` renders
it, and an import the other way would put a digest's byte budget inside the matcher.
`labels` imports nothing from this module; `internal/bench` reads it and `cmd` (doppel verdict) writes
through it, so the vocabulary a verdict is recorded in is the one a scorecard validates.
`members` imports `parser`, `fingerprint`, `clique`, `parallel` and `syntax`, never `analyzer`: the
diverged-copy name rule reaches it as a function value (`analyzer.ForkNames`), as the walk rule reaches `moves`.
`internal/bench` imports it, and `cmd` and `reporter` for the struct lookup alone.
`moves` imports nothing from this module, and only `cmd` imports it; `cmd` hands it the walk rule
(`parser.Excludes.SkipDir`) as a function value rather than `moves` importing `parser`.

## Two scores, deliberately unblended — and a third quantity that ranks

Each pair carries two independent similarity numbers, gated by two independent flags:

| Score | Source | Flag | Means |
| --- | --- | --- | --- |
| `Score` | `fingerprint.Similarity` | `--threshold` | how alike the two bodies are (reported as `code-shape:`) |
| `Evidence.OverlapScore` | `comparator.Compare` | `--struct-min` | how much architectural context they share |

Do not merge these into one number. High code score + low overlap is a *different finding* (lookalike
bodies in unrelated subsystems) from high on both (a real merge candidate), and collapsing them
destroys that distinction.

The same rule holds one level down, inside `OverlapScore`'s concept half: the **concept views**
(`Evidence.Views` — shape, corpus, feature, and the two containments that give the feature view
a direction) are reported unblended on every surface, and the one number the composite's
`exhibits` slot reads from them is a ranking input chosen by measurement — the corpus view, as
of the measurement recorded under *Concept views* — never a substitute for the five.

A **third** reported quantity, `Breakdown.Containment`, is gated by no flag and blended into
neither: `Σ w·min(a,b) / min(Σ w·a, Σ w·b)` over the same WL bags and corpus weights `Score`'s
shape component reads. It answers how much of the *smaller* body's structure the larger one also
has, where the shape score divides by the union — so an inlined helper reads low on shape and
near 1.0 on containment. It is reported on all four surfaces — text (`containment:`), markdown,
`--format json` (`Pair.Containment`), and the dashboard, where it sits in the pair's score row and
as the sixth bar of the code-shape breakdown — and never enters ranking, filtering or
`MergeWorthy`. See *Fingerprint scoring*.

A **fourth**, `SimilarPair.NamedShape`, is the `wl` component read again with names kept: the
corpus-weighted Jaccard of the two bodies' label bags when identifiers, selected names and literal
values are part of a label (the vocab lens of `fingerprint/lens.go`, against that lens's own corpus
weights). Two bodies with one structure over different fields, constants or types read high on `wl`
and low here. It is on the same surfaces: `named-shape:` under `containment:` in text, markdown,
`--format json` (`Pair.NamedShape`, `-1` when unmeasured), the decisions log, and the dashboard's
score row, facts and sort options. A sentence follows the number when `wl >= 0.60` and named-shape
sits `0.25` or more under it. See *Named-shape* under *Fingerprint scoring* for why it is reported
and never ranked, and what it costs.

The report is **ranked by neither alone**: `analyzer.SortForReport` orders by **corroborated
evidence** — `Retrieval.Total × Evidence.OverlapScore × Score² × TrophicSim²`, with one further
linear factor `CallSim` (the call-channel Dice: the mutual fraction of the two functions'
informative call energy) **when both sides live in `_test.go` files** — SUT-aware test
discounting: two tests are related through what they exercise, not their driver skeleton.
Near-identical table-driven harnesses over different functions share no informative call tokens
and key to zero, while tests of the same machinery keep their shared call mass. Under
`--tests only` every pair is a test pair, so the hygiene view is SUT-aware globally. Raw mass alone let verbose shared vocabularies (PDF drawing APIs) outrank a
self-documented production clone; adding overlap and code-shape fixed that but left
family-skeleton siblings (a shared compose-send prologue with large unshared bodies) beating
genuine family clones. Trophic² separates them: squared because the Dice, squared, approximates
the product of the two per-side shared fractions — one discount per side that does its own
thing. A linear trophic factor verifiably leaves a skeleton sibling within a fraction of a
percent of a true clone; the golden benchmark pins the separation. **Score is squared too**
(`RankOptions.ShapePower` 2), for a different reason: code-shape is the one factor that separates
labelled merges from labelled false positives, and linear it was outvoted by mass and overlap, so
sibling and mirror methods on one receiver (Get/Set/Delete, Encode/Decode) — as much overlap as a
real merge, bodies half alike — filled the top 20 of the private labelled corpora. Measured by
`TestOverlapRank` across cobra and three private corpora: pooled violations 39 → 34, merge mean
10.5 → 8.5, false-positive mean 212.8 → 215.1; cobra's merge mean 5.3 → 4.8 with its hard
assertions green. The refactor class pays (9.8 → 11.5), because refactor pairs differ in body by
definition, and that trade — merges before refactors — was chosen deliberately. 3 goes further both
ways and was not taken. A `ShapePower` of 0 reads as linear, so an options literal that predates the
field never drops shape from the key. This is a *ranking key only*
— the displayed quantities stay unblended. A per-function diversity cap (`--max-per-func`, default 2) then bounds how many pairs
any one function fills, greedily in rank order with backfill; a suppression count goes to stderr.
`SortByEvidence` (plain `Retrieval.Total` ordering) remains the simple library API. The report
label was deliberately renamed from `score:` to `code-shape:` so nobody reads 1.0000 as a verdict.

## Development

`Taskfile.yml` ([go-task](https://taskfile.dev)) is the documented entry point — the PR template
and the pre-commit hook both assume it. Nearly every task is a one-line wrapper, so raw `go` works too.

```bash
task setup    # git config core.hooksPath .githooks  — run this once after cloning
task build    # go build -o doppel .
task test     # go test ./...
task vet      # go vet ./...
task fmt      # gofmt -w .
task tools    # install the pinned golangci-lint, govulncheck and deadcode; rerun after upgrading Go
task check    # gofmt, vet, lint and test, in parallel — run before pushing
task lint     # golangci-lint run ./..., configured by .golangci.yml (task lint-fix applies fixes)
task race     # the packages that fan work out, under -race
task vuln     # govulncheck: known vulnerabilities reached, with the Go toolchain in use
task deadcode # functions nothing reaches, tests included
task fma-check # disassemble an arm64 build; fail on any multiply-add fused in doppel's own code
task plugin-check # fail if plugin/ changed since origin/master and plugin.json's version did not go up

task dist          # goreleaser release --snapshot --clean  — the six release archives, unpublished
task release-check # goreleaser check                       — validate .goreleaser.yaml
task build-stamped # go build with -X cmd.version=$(git describe --tags --always --dirty)

task corpora  # fetch the pinned public corpus ladder (network, a few hundred MB)
task bench    # per-stage pipeline benchmarks over whatever is fetched
task golden   # score examples/labels/*.labels.json against the fetched corpora
task examples # regenerate examples/<corpus>.md

task dashboard     # analyze this repo to an HTML dashboard and open it
task dashboard-dev # the same, reading assets off disk (DOPPEL_DASHBOARD_ASSETS)
task snapshot      # analyze . --format json
task baseline      # the T0 record: golden scorecard + example checksums -> examples/baseline.json
task ablate        # zero each fingerprint blend component in turn and re-score the labels
task history-labels CORPUS=cobra  # derive labels from git history; report agreement with the hand review
```

`task dashboard` is the one task that is not a single command — it renders and then opens the
page.

Running the tool against this repo:

```bash
doppel analyze .
doppel analyze . --struct-min 0.4 --output report.md
doppel ontology --defs                                # print the vocabulary and check its axioms
```

### Before implementing: look for near candidates

This repo eats its own cooking. **Before writing a new function or struct, run `doppel query` on a
draft of it** and read what already exists; the shared helpers listed under *Module layout* were all found
as clones doppel had of itself, and the cheapest one to fix is the one never written.

```bash
doppel query --near <package> . < draft.go
```

`--near` is the package the function will live in: bare-name calls resolve against it, which is
what lights up locality. Include the draft's import block, or its calls into imported packages
count as no evidence. A hit with high code-shape *and* locality is the candidate to reuse or
extend; a high code-shape hit in an unrelated package is a lookalike, not a reason to move code.
If you reuse nothing, say why in one line — "nothing similar" is a finding too. Do not add a
local copy of a function the query names; extract or share it, the way `internal/lexbridge` was.

**The post-edit hook is the automatic backstop, not a replacement for the query.** This repo's
`.doppel.json` sets `hook-probe: on`, so after every Edit/Write `doppel hook post-edit` probes the
functions the edit created or changed and, when one reads at code-shape >= 0.60 against something
that already exists, says so in the tool result. Treat that note exactly like a query hit: reuse or
extend what it names, or say in one line why the new function is deliberately separate. It fires
*after* the code is written, so the manual query on a draft is still the step that saves the
rewrite; the hook catches the drafts nobody queried.

**Record the decision.** When you act on a pair a doppel note or report names — merge it, or leave
it for a reason — save that as a verdict, before committing so the recorded commit still holds
both functions:

```bash
doppel verdict merged cmd.displayRoot cmd.workdirName --reason "workdirName did displayRoot's job"
doppel verdict left cmd.init@cmd/diff.go cmd.init@cmd/moves.go --kind entrypoint --reason "each command registers its own flags"
doppel verdict left dashboard.WriteTimelineJSON reporter.encodeJSON --blocker layering --reason "dashboard may not import reporter"
```

Sides are names as the note prints them, `@file` included. `left` takes `--kind` when the pair
is not a real duplicate and `--blocker` when it is one that stays. The file is
`.doppel/verdicts.json` in the labels format the benchmark scores, with a merge weighing 3 and a
merge left alone 0.5 (`labels.MergedWeight`, `labels.LeftWeight`). A pair recorded again keeps its
earlier decision under `earlier`. A pair merged in a session leaves no other trace a later
measurement can find, which is why this is worth the one line.

**The file lives in the repository's main checkout, whichever worktree records the verdict.**
Sessions here each run in their own worktree under `.claude/worktrees/`, so a per-worktree file
would scatter one repository's decisions across every session, reach `master` only if that session
committed it, and vanish with the worktree otherwise. `cmd.verdictHome` finds the main checkout with
`git worktree list` (where the checkouts are, not what happened in them — the same kind of read as
HEAD) and keeps `--root`'s place in it. The file stays uncommitted there until somebody commits it
from the main checkout. Outside a git repository it is under `--root`, and `--file` names any
other. Writers hold `verdicts.json.lock` from the read to the atomic write, so verdicts recorded as
parallel tool calls, or by two sessions at once, never drop each other's entries.

The project enables the **doppel Claude Code plugin** in `.claude/settings.json` (marketplace
`LukasSelin/doppel`, plugin `doppel@doppel`). Its five hooks put the corpus in front of the
session at start, per prompt, before and after each Edit/Write, and at end of turn — see
`plugin/README.md`.
They shell out to the `doppel` binary on `PATH`, so keep that binary current when working on
scoring code: `go install -ldflags "-X github.com/LukasSelin/doppel/cmd.version=$(git describe
--tags --always --dirty)" .` — stamped, because two unstamped dev builds look comparable to a
stale session baseline (see *Rough edges*).

**Hooks and CI:**

- `.githooks/pre-commit` checks `gofmt` on **staged** `.go` files, then runs `go vet ./...` across
  the whole module, then golangci-lint on the lines the commit changes (skipped with a message when it
  is not installed). It is only active after `task setup` — `core.hooksPath` is documented nowhere else.
- **CI lints and race-tests in two jobs of their own**, `lint` and `race`, both on Linux.
  golangci-lint's version is pinned in `Taskfile.yml` and `ci.yml`, and the two move together. The
  tools are installed beside the module, never as `go.mod` tool directives. A golangci-lint built
  with an older Go than the one on PATH fails with "export data version" errors rather than
  findings; `task tools` is the fix. A `//nolint` names its linter and says why.
- `.github/workflows/ci.yml` runs `go build/vet/test` on pushes and PRs to **`master`** (not `main`),
  across a three-OS matrix (`ubuntu`/`windows`/`macos`) because releases ship binaries for all three.
  The run-to-run determinism and hook-entry-point steps are guarded `if: matrix.os == 'ubuntu-latest'`
  — they assume `/tmp`, `printf` and `diff`, and whether two runs on one machine agree is the same
  question on every OS. **Whether the OSes agree with each other is a different question, and it
  has its own job.** Every leg writes `analyze . --format json` and the dashboard for the tree into
  `_xplat/` (underscore-prefixed, so the walk skips it) and uploads them; `cross-platform` then
  requires both files to match byte for byte across all three legs, and prints each side's
  `params` on a failure. The macos leg is arm64, so the same comparison is the architecture check:
  for one run it compared the arm64 snapshot to nine decimals, because its `score`, `overlap` and
  `containment` read a bit apart from amd64's, and it went back to byte for byte once that was
  fixed (see *Floating point is the same on every architecture*). Both runs use
  `go run -buildvcs=false`, so the recorded build identity is `(devel)` on every leg rather than a
  VCS stamp one leg might read as dirty. The repeat-on-Linux steps could never have seen the
  calibration bug that motivated it: Windows read struct-min 0.41 on doppel's own tree on every
  run and Linux 0.42, and both legs were green. Go version comes from `go-version-file: go.mod`
  (currently `1.25.0`).
- **CI runs `scripts/fma-check.sh`** on the Linux leg (`task fma-check` locally). It cross-compiles
  for arm64, disassembles the binary, and fails on any FMADD/FMSUB-family instruction inside a
  function of this module, printing the source line, with `internal/detmath`'s deliberate
  `math.FMA` calls exempt. The cross-platform job sees a fused product only where this one tree's
  numbers happen to round differently; this sees every site the compiler fused, on any corpus,
  without arm64 hardware. It reads one compiler's output, so a newer Go that fuses more fails here
  first — which is the intended way to learn about it.
- **CI checks gofmt** on the Linux leg, so formatting drift no longer reaches `master` when the
  local hook is inactive (it only exists after `task setup`, which nothing enforces).
- **A pull request that changes `plugin/` must raise the plugin's version.** The `plugin-version`
  job runs `scripts/plugin-version-check.sh` against the base branch (`task plugin-check` against
  `origin/master` locally, uncommitted changes included). Claude Code updates an installed plugin
  only when `version` in `plugin/.claude-plugin/plugin.json` goes up and caches each install
  under that number, so a change left at the old version never reaches anyone who has the
  plugin, auto-update or not. Every file under `plugin/` counts, README and tests too, because
  the whole directory is what an install copies; `.claude-plugin/marketplace.json` does not,
  because a marketplace is refreshed directly. It cannot see the `doppel` binary: the hooks run
  whatever is on `PATH`, so a new binary still needs `go install`.
- `.github/workflows/release.yml` fires on a `v*` tag push and runs GoReleaser (pinned `v2.17.1`)
  over `.goreleaser.yaml`. It **re-declares** vet/test/determinism in a `verify` job rather than
  reusing `ci.yml`: a tag push matches neither of `ci.yml`'s triggers, so `needs:` cannot reach it
  and `workflow_run` never fires. `contents: write` is scoped to the release job alone. `verify`
  also asserts that `-X …/cmd.version=$GITHUB_REF_NAME` actually reaches `doppel version`, because
  a binary shipping an unstamped identity degrades every comparability check silently instead of
  failing — that assertion and `.goreleaser.yaml`'s ldflags line must move together.
- The release build stamps `-X …/cmd.version=v{{ .Version }}`, **not** `{{ .Tag }}` — under
  `--snapshot` the latter resolves to the *previous* tag, so every local build of every tree would
  claim one identity, which is the stale-baseline-passes-comparability failure the check exists to
  catch. `task dist` runs the whole release locally into `dist/`; `task release-check` validates
  the config.
- `.github/workflows/wiki.yml` mirrors `.github/wiki/` to the repo's GitHub wiki on a push to
  `master`, path-filtered so it does not start for unrelated commits. **`.github/wiki/` is the
  source of truth and the wiki is a generated view** — a page edited in the wiki UI is overwritten
  by the next sync, and deleting a file here deletes the page, because the job clears the wiki's
  markdown before copying. Page name is the filename with its first letter upper-cased
  (`how-it-works.md` → `How-it-works`, which GitHub titles "How it works"), so the directory must
  stay **flat**: wiki page names cannot nest, and the job fails loudly rather than silently
  collapsing `a/page.md` and `b/page.md` onto one page. It pushes only when something changed.
- `.github/workflows/pages.yml` publishes the site at `lukasselin.github.io/doppel`:
  `.github/pages/index.html` (the landing page) and `examples.html` (the ladder index, with one
  `@@CARDS@@` slot) are authored here, and the reports are generated — doppel's own source at
  `/report.html`, and every rung of the pinned ladder under `/examples/`. Those seven come from
  the **same corpora cache `examples.yml` writes**, restored under the same key, so the site and
  the committed Markdown reports describe the same seven trees; a rung that is not fetched fails
  the job rather than publishing a shorter ladder than the manifest pins. Output goes to `_site`
  because `parser.ShouldSkipDir` skips underscore-prefixed directories, so the site cannot join
  the corpus of the run writing into it. `@@COMMIT@@`/`@@BUILT@@` are substituted here and never
  inside a report, because an unchanged tree must render byte-identical HTML. Deliberately no
  `paths:` filter, unlike `examples.yml`: the landing page and the report both move with any
  commit, and a stale published page looks current.
- `.github/workflows/examples.yml` regenerates `examples/` from the pinned corpus ladder on
  every push to `master` that touches Go code, and commits the result as `github-actions[bot]`.
  The ladder is restored by `actions/cache` keyed on `internal/bench/corpora.go`, so the
  recurring cost is the analysis rather than a few hundred megabytes of clone, and a bumped
  rung invalidates the cache exactly when it should. It commits only when a report's *content*
  moved — the generator excludes the `| doppel |` provenance row from its comparison, or an
  unchanged ranking would rewrite all seven files on every push. A push made with
  `GITHUB_TOKEN` triggers no workflow, so the bot commit neither loops nor re-runs `ci.yml`.
  It runs on **push to `master` only, never on a pull request**, so a branch is never gated on
  its examples being current — but master's own copy self-heals within one push either way,
  which is why regenerating in the same change that moves ranking is still the rule.
  **The bot commit depends on two repo settings the tree cannot show**: `master`'s ruleset
  requires changes to go through a pull request, and the push is allowed only because
  `Deploy keys` is a bypass actor on that ruleset and the job checks out with a write-enabled
  deploy key (`secrets.EXAMPLES_DEPLOY_KEY`) instead of `GITHUB_TOKEN`, which is not a bypass
  actor and cannot be made one here. A `GH013: Repository rule violations found` failure on the
  *Commit and push* step means one of those two is gone, not that the job is broken. Routing the
  commit through a PR instead is the wrong repair: a `GITHUB_TOKEN`-authored PR triggers no
  workflows, so a ruleset that also requires status checks would leave it unmergeable, and it
  costs a PR per ranking change for generated output that gates nothing.

  The deploy key costs one property the `GITHUB_TOKEN` push had: **a deploy-key push does
  trigger workflows**. `examples.yml` still cannot loop into itself, because the bot commit
  touches `examples/*.md` only and its `paths:` filter matches Go sources — but `ci.yml` and
  `pages.yml` are unfiltered on `master` and now run once per regeneration. Keep that `paths:`
  filter narrow: widening it to include `examples/**` would turn the loop guard off.
- `.github/workflows/pages.yml` renders doppel's dashboard for doppel's own source
  (`go run . analyze . -o _site/report.html`) and publishes it to GitHub Pages on every push to
  `master`, with `.github/pages/index.html` as the landing page (`@@COMMIT@@`/`@@BUILT@@` are
  substituted at build time). Deliberately **not** path-filtered: any change to the tool can change
  the report. `_site/` is chosen because `parser.ShouldSkipDir` skips underscore-prefixed
  directories, so the output cannot join the corpus of the run that writes it. Provenance is
  stamped into the landing page only, never into the report — `ci.yml` diffs two `-o *.html` runs
  and a timestamp inside one would fail it.
- `.gitattributes` forces LF for Go/shell/markdown/config so the bash hook works under Git Bash on Windows,
  and for every `//go:embed`-ed asset type (`*.css`, `*.html`, `*.js`) so a Windows checkout under
  `core.autocrlf` cannot change a rendered page. `*.js` was missed when the dashboard's scripts
  arrived, and a Windows build rendered gin's dashboard 3 307 bytes longer than a Linux build of
  the same commit, one CR per script line. Adding an embedded asset of a new type means adding its
  extension there; the `cross-platform` CI job is what notices when nobody did.

### Finding where a run's time goes

Two seams, both off by default and neither an operating point. Use them in this order: the
stage timing says *which* stage, the profile says *what inside it*.

- **`DOPPEL_TIMING=1`** prints the wall-clock cost of each pipeline stage beside the progress
  lines that already mark those boundaries (`cmd/timing.go`). Env-gated rather than a flag,
  following the `DOPPEL_BENCH_*` convention: what a run *cost* has no bearing on what it
  *measured*, so it must never travel in `Params` or acquire a config key, or a baseline could
  go incomparable because somebody timed it. It writes to the pipeline's own progress writer,
  which is what keeps a hook silent — hook runs pass `io.Discard`, so even with the variable
  exported into a session's environment no hook can emit a byte on stderr. Unset, a timer emits
  nothing, so an untimed run is byte-identical on **both** streams to one from before the file
  existed; verified, along with the hook staying silent under `DOPPEL_TIMING=1`.

  `index()` and `finishAnalyze()` each carry their own timer and print their own total,
  deliberately: `doppel query` stops after the first, so one elapsed figure spanning both would
  be a number no caller experiences. Neither total is what `time doppel analyze` prints —
  process start, flag parsing and report rendering sit outside the pipeline — and the stage
  lines sum to their own total rather than to the wall clock.

- **`DOPPEL_HEAPPROFILE=<prefix>` with `DOPPEL_HEAPPROFILE_AT=<stage>[,...]`** writes a heap
  profile at the end of the named stages, *while the data those stages built is still reachable*
  (`cmd/heapdump.go`). It hangs off the stage timer, so there is one list of stage names in the
  tool and a dump cannot name a stage that does not exist; it fires whether or not `DOPPEL_TIMING`
  is on. Both halves of the gate are required, and with either unset nothing runs and both streams
  are byte-identical — verified, including a hook staying silent (a hook's progress writer is
  `io.Discard`, so the "wrote" line vanishes; the *file* is still written, exactly as `--cpuprofile`
  would be, because setting the variable is the opt-in).

  **It exists because `--memprofile` cannot answer the footprint question.** That one fires from a
  defer in `Execute`, after the pipeline's `Result` is unreachable, so its `inuse_space` reads 24MB
  on a run whose peak RSS is 800MB — the right profile for "what leaked" and useless for "what does
  the corpus model cost to hold".

- **`DOPPEL_MEMSTATS=1`** (or `=<path>.json`) records **exact** heap accounting at every stage:
  `live` (HeapAlloc after a forced GC — bytes reachable), `alloc` (bytes this run allocated),
  `objects` (Mallocs−Frees) and `heapSys`. `cmd/memstats.go`, hooked into the same stage marks.

  **It exists because a sampled profile cannot resolve a footprint change.** `DOPPEL_HEAPPROFILE`
  samples one allocation per 512KB, so its `inuse_space` is an estimate that moves: the same binary
  dumping the same stage three times read 129.6, 137.8 and 143.2MB, a **10% spread**, and peak RSS
  over six runs of one binary spanned 624–755MB. `runtime.MemStats` is not sampled — those are
  counters the runtime maintains exactly — so the same measurement repeated reads **0.02MB apart
  across processes** and 0.2MB within one. That is roughly 700x the resolution, and it is what makes
  a 10MB change decidable at all. `TestMemStatsNoiseFloor` (guard `DOPPEL_BENCH_MEMSTATS=<corpus>`,
  `task memstats`) asserts the floor rather than printing it.

  Two properties are load-bearing. `Alloc` is measured **from when recording began, not from process
  start** — the noise-floor test drives three runs in one process and read a 5GB spread before that
  was fixed, which is run 2 carrying run 1's total. And the recorder is a **process-wide singleton**,
  because `index()` and `finishAnalyze()` each own a stage timer and two recorders writing one JSON
  path would silently drop the first half of the run.

  What it deliberately does not report is RSS: every stage boundary forces a GC, so a run under this
  flag has a collector schedule no normal run has. Use the OS working set for that, knowing its
  spread.

- **`--cpuprofile` / `--memprofile`** are hidden persistent flags on the root command
  (`cmd/profile.go`), so every subcommand is profilable without each registering its own pair.
  Hidden for the reason `--channel-k` and `--min-nodes` are: no question about a codebase is
  answered by setting them. `stopProfiling` is deferred from `Execute` rather than run in a
  `PersistentPostRunE`, because cobra skips Post hooks when a command returns an error and a
  failing run is exactly the one worth a profile of; a profile that cannot be written is
  reported and never returned, so `--memprofile` cannot turn a clean analysis into a failed
  one. **No subcommand may define a `PersistentPreRunE`** without calling `startProfiling`
  itself — cobra's nearest-ancestor rule would otherwise leave profiling silently dead for that
  command alone.

**What the first run of both found, on moby (7 658 functions), and what it corrected.** The
stage lines: parse 2.87s, lexicon 0.94s, culture+habitats 1.61s, calibration 0.80s, retrieval
2.54s, comparison 1.69s, **pair annotation 1.14s** — against an 11.9s pipeline. Three of those
were wrong in the estimate that preceded the measurement, which is the argument for the seams
existing. Calibration was assumed free (a differential CLI measurement put it at noise; it is
0.80s). Culture was assumed ~3.0s by subtraction; it is 1.61s. And **pair annotation was not
suspected at all** — `analyzer.Explain`, the culture and habitat notes, and `ClassifyPairWith`
over every surviving pair — because no stage in `BenchmarkCorpus` models it.

The heap profile then named the cause: `analyzer.Explain` alone was 797MB of a 3.68GB run, 21% of
every byte allocated, for a sentence — see *Pair explanations* for the per-pair naming table that
turned out to be, and the corpus-wide one that replaced it. Annotation fell 1.14s -> 0.43s and the
run's allocation 3.68GB -> 3.26GB. The lesson generalises past that one site: the live heap at the
end of a run is **25MB**, so essentially all of the 3.3GB is churn, and the largest remaining
sites — `ontology.split` (350MB), `comparator.intersect` (296MB), `Scorer.matchShared` (324MB) —
are per-unit or per-pair work in the comparison stage. Allocation, not arithmetic, is what this
pipeline is spending its time on.

**The comparison-stage pass that followed, and what it cost the four sites above.** `split` went
from two maps per call to two positionally-aligned slices with a binary-search lookup, `intersect`
from a set build to a merge join over inputs its own doc comment already claimed were sorted (with
a `slices.IsSorted` guard and the map path kept as the fallback, because sortedness is a property
of six producers rather than of the type), and `matchShared` onto per-goroutine scratch with a
typed `slices.SortStableFunc` in place of `sort.SliceStable`, whose reflect swapper was itself an
allocation per call. Then `compareAll` was parallelised — see *The one parallel stage*. On moby:
comparison **1.74s -> 0.21s**, retrieval 2.54s -> 2.05s (split serves the concept channel too),
calibration 0.80s -> 0.63s, allocation 3.26GB -> 2.78GB, and the run 11.8s -> 9.4s. Parallel
parsing then took walk+parse 2.88s -> 0.47s and the run to **7.0s**, against 11.9s when the timing
seam was first added. Every rung of the pinned ladder stayed byte-identical on `--format json` at
each step, and on stderr as well once parsing moved.

Then the arena fan-out took `culture.Build` 1.52s -> 0.75s and overlapping it with calibration and
retrieval took the run to **5.7s** — 11.9s when the timing seam was first added, and every step of
it byte-identical on `--format json` across the ladder.

Retrieval then went **2.24s -> 0.36s**, the lexicon **0.93s -> 0.44s** and calibration
**0.73s -> 0.11s**, taking the run to **2.9s** against 11.9s when the timing seam was added —
**4.1x**, with `--format json` and stderr both byte-identical at every step, and a `GOMAXPROCS=1`
run byte-identical to a parallel one.

Hoisting the repeated sort out of `buildAssociations` then took culture from 0.95s to 0.25s and the
run to **2.7s** — **4.4x** end to end, every step byte-identical.

Nothing on moby is above half a second now: lexicon 0.45s, parse 0.43s, retrieval 0.35s, pair
annotation 0.26s, culture 0.25s, comparison 0.18s, calibration 0.11s. **Further parallelism is not
the lever it was** — the remaining stages are small, several are already fanned out, and culture
briefly got *slower* in wall-clock terms when the stages it overlaps sped up, because it competes
for the same cores rather than running beside idle ones. What has not been revisited since the
comparison-stage work is allocation: the heap was 2.78GB with a 25MB live set and `gcDrain` at 36%
of CPU, measured before four of these changes.

### Concurrency: fanned-out loops, one overlap, and one shared memo

Concurrency lives in `parseAll`, `compareAll`, `culture.buildArenas`, all three of retrieval's
admission channels, `retriever.evaluate`, three loops in `lexicon`, both of calibration's null
distributions, and `finishAnalyze`'s culture goroutine — and the constraint that decides the shape of every one of them is the determinism
guarantee: an unchanged tree must produce a byte-identical report.

`internal/parallel` is the fan-out the three loops share (`Blocks`, `BlocksWith`, plus `Workers`
so a test can ask whether its fixture is large enough to exercise the parallel path at all). It
imports nothing from this module and has **no opinion about ordering, and cannot be given one**:
determinism in every caller comes from writing results at a fixed index and reading them back in
index order afterwards, never from the order work completes in. A caller that wants to accumulate
into shared state is using the wrong tool — which is what the arena loop had to be restructured
around.
Scoring a pair reads two `ConceptDoc`s and writes one `Evidence` pointer at a known index — no
accumulation, no shared counter, no order dependence — so results land in the slots the
sequential loop would have filled and the scheduler cannot be observed. The one piece of mutable
state was the vocabulary's profile scratch, which `comparator.Fork` -> `ontology.Scorer.Fork`
now hands out per worker; a forked scorer shares the ontology, the IC and the interned
vocabulary and owns everything writable.

**The strategy was measured, not chosen.** On moby (18 461 pairs, 24 threads, best of five,
`TestCompareParallelShape` under `DOPPEL_BENCH_COMPARE`): at 24 workers a static contiguous
split reads 9.7x, a channel of pair indices 9.9x, and an atomic block counter **13.5x**. The
static split loses to load imbalance — pairs are not equally expensive, so contiguous chunks
strand workers at the end — and the channel then pays a send and a receive on a contended queue
per unit of work where the counter pays one atomic per 64 pairs. A channel is the right tool for
a stream of unknown length; this is a slice whose length is known before the first goroutine
starts. `blockSize` 64 is the middle of a plateau (8..128 all within noise; 4096 collapses to
4.0x as the tail block strands a worker), not a tuned value, and `minPairsPerWorker` keeps conc's
152 pairs sequential.

**Parsing is the same shape one layer earlier**, and the ordering constraint is sharper: the walk
now collects paths and parses none of them, and `parseAll` fans the files out under the same
atomic block counter. Everything downstream of it is positional — `docs[i]` describes `units[i]`,
a pair carries `AIdx`/`BIdx` into that slice — so a result goes into a slot per path and the
slices are concatenated in path order afterwards, which is what `filepath.WalkDir`'s lexical order
already produced. **Parse warnings are collected and printed in path order too, not as they
happen**: the progress writer is not safe for concurrent use, and a run's stderr is read by the
examples wrapper, so reordering it would be a visible change with nothing behind it.
`TestParseAllMatchesSequential` pins both orders against a sequential parse of the same paths,
warnings included, using a directory named `bad.go` to reach the warn-and-skip path on every
platform. `parser.Parse` builds its own `token.FileSet` and the frontend registry is written only
by package init, so nothing else needed to change; verified under `-race`. On moby, parse **2.88s
-> 0.47s**.

**The concept arenas are the third loop**, and the one that shows what "no opinion about ordering"
costs a caller. `culture.buildArenas` was 880ms of `culture.Build`'s 1.52s (measured with
`go tool pprof -list`, against `buildAssociations` 580ms and prototypes and habitats at 30ms and
20ms between them). Its body is already pure in the unit index, but two things stopped it being a
drop-in fan-out: `m.arenas` is a `map[int]ArenaProfile`, and the five `Stats` counters are shared
accumulators. So it splits into a parallel compute pass writing `profiles[i]`/`have[i]`, and a
**sequential merge** walking `0..n-1` that fills the map and the counters. The map type is
unchanged — `Model.ArenaProfile`'s "units with a non-empty candidate set only" semantics are
load-bearing — and the counters are order-independent sums either way, so the merge is there to
make that provable rather than argued. The one piece of per-unit state, the interaction-matrix
scratch buffer, becomes per-worker. `TestArenaParallelMatchesSequential` compares a parallel build
against one taken under `GOMAXPROCS(1)`; the pre-existing `TestArenaStatsAndDeterminism` cannot
see any of this, because its twelve-unit fixture never clears the worker floor.

**Retrieval is three fan-outs and the memo that made them possible.** Its cost was
`admitPairs` on the concept channel (1.03s) and the shape channel (750ms), plus `evaluate` (200ms)
— all three the same per-index loop over a pure `admitFor`, and all three previously blocked by two
memo maps: `simCache.seen` (the exact fingerprint `Breakdown`) and `conceptIndex.mass` (the shared
concept information). Those memos are load-bearing rather than incidental: retrieval reaches a pair
(a,b) from a's turn, again from b's, and once more when the union is evaluated, so removing them to
get the fan-out would have traded the parallelism straight back.

`retriever.pairMemo` (`memo.go`) keeps both: 64 shards, each a map behind its own `RWMutex`, padded
past a cache line so two shards' locks never share one. **A racing compute is deliberately allowed**
— two workers can miss the same key and both compute it, and the stored value is identical either
way, because every function memoized here is pure in the pair and in corpus statistics that are
fixed by this point. Holding the shard lock across the computation would serialise the expensive
part instead of the lookup. Nothing iterates a memo, so map order never reaches an output.

`concatByIndex` (`admit.go`) is the shared admission fan-out; `evaluate` fills `cands[i]` by index
and folds the channel flags and the two `OnlyConcept`/`OnlyCall` counters in afterwards,
sequentially — the same compute-then-merge split `buildArenas` makes, and for the same reason. The
`callIndex` and `shapeIndex` are read-only once built, and the concept channel's `ontology.Scorer`
is safe to share because it is unforked and therefore has no scratch: that is exactly the contract
`Scorer.Fork` was written to state.

**The lexicon is where a sequential dependency had to be respected rather than removed.** Its
820ms was `emergeConcepts` 340ms, `buildCorpus` 240ms and `assign` 170ms, and each needed a
different treatment:

- `buildCorpus` splits in two. `unitFeatures` is per unit and pure (140ms, fanned out); the `df`
  tally is one shared map and stays sequential (60ms). One extra pass over the feature slices buys
  the expensive half.
- `emergeConcepts` **keeps its selection loop exactly where it was**, because `duplicate()` tests a
  candidate member set against the sets kept *earlier in that loop* — so which of two overlapping
  cliques survives depends on visit order, and that order is the vocabulary. What moves out is
  `clique.Maximal` (210ms), a pure function of the graph and one feature's neighbourhood: it is
  enumerated for every feature in parallel first, and the deciding loop then consumes the results
  in the same order it always did. The `EdgeK+1` bound on a neighbourhood is what makes holding
  every feature's enumeration at once cheap.
- `forEachCoverage` gets per-worker scratch (the `evidence`/`touched`/`cover` buffers were one set
  reused down the loop) and a documented contract: **fn may be called concurrently and must confine
  its writes to `unit`**. `assign` already did. Its two other callers, `floors` and `dropUnfounded`,
  accumulate per *concept* instead and take a mutex — they run only under a non-default `FloorRule`,
  so the lock is never on a hot path, and both are order-independent anyway (one sorts, one sums).

On moby the lexicon went **0.93s -> 0.44s**.

**`culture.buildAssociations` is the one that needed no concurrency at all**, and it is the
reminder this section should carry. It was 800ms, and 500ms of that was one line: the TagCall
enumeration called `sortedCountKeys(tokenCount)` *inside* the per-tag loop, sorting every call
token in the corpus once per learned concept — thousands of tokens sorted 519 times on moby to
produce the same slice 519 times. Neither the sort nor the df window depends on the tag, so both
are hoisted, and the informative tokens are filtered once into a slice carrying its own df rather
than re-looked-up per pairing. Same enumeration, same order, same output: **800ms -> 90ms**, and
`culture.Build` with it **0.95s -> 0.25s**. Six stages in a row had been fan-outs, which is exactly
the frame of mind in which a repeated sort goes unnoticed — profile the stage before assuming its
shape.

**Calibration is the plainest of them.** Both null distributions are index-keyed loops over
independent pairs, sorted afterwards, so even the fill order is immaterial — writing by index keeps
it exact anyway. The shape null is pure (`SimilarityWith` over two fingerprints and the corpus
weights); the overlap null takes **one forked comparator per worker**, and it must be a fork of the
run's own `comp` rather than a fresh comparator, because the whole point is the null distribution of
the comparator that will actually score the corpus. `MinNullPairs` (1 000) sits above the sequential
floor, so a calibration that runs at all runs across cores. On moby, **0.73s -> 0.11s**.

**Culture then overlaps the retrieval chain**, which is the one piece of concurrency here that is
not a fan-out. `culture.Build`'s result is not read until the pair-annotation loop, while
calibration and retrieval — the two stages that follow it — are single-threaded and together cost
more than it does, so `finishAnalyze` starts it on its own goroutine and joins immediately before
annotation. It is safe because `units` and `docs` are read-only for the whole of `finishAnalyze`
(the pipeline's only write to a unit is `units[i].Concepts = assignments[i]`, in `index()`), and
because culture never touches `comp`, which calibration and the comparator share. **The join must
stay unconditional**: an early return between the spawn and it would leak the goroutine and leave
`res.Culture` nil.

The handoff is a **buffered channel of capacity 1** — one value, one producer, one consumer, and
the receive is the join. That is the case a channel is for, and it is not a reversal of the
measurement above: what lost there was a channel per *work item* in a hot loop.

Two consequences worth knowing. `DOPPEL_TIMING` reports this stage as `0.75s ran, 0.14s waited`
(`markOverlapped`), because either number alone would mislead — the first is what the machine did,
the second is what the wall clock contains, and printing only one would either stop the stage lines
summing or hide real work. And culture's four stderr lines (`Culture:`, `Habitats:`,
`Conventions:`, `Ecosystems:`) now print *after* the comparison lines instead of before the
calibration line. Nothing asserts that order — `parseDiagnostics` uses per-line anchored regexes,
`ci.yml` diffs only stdout and `-o` files, and hooks pass `io.Discard` — but it does move those
lines inside the `## Run diagnostics` block of the seven committed examples, so `task examples`
belongs in any change that touches it.

One consequence for measurement: `internal/bench`'s `Load` does its own sequential walk, so
`BenchmarkCorpus/parse` now times something the tool no longer does. It is still the right number
for comparing parse cost across corpora, and the wrong one for predicting a run's wall clock —
which is what `DOPPEL_TIMING` is for.

**What the retained-heap measurement found, and the proposal it killed.** Live heap is 141MB at the
end of `index()` and 317MB at the end of the pipeline, against a peak RSS of ~800MB — so roughly
`GOGC=100`'s doubling of a 317MB live set, plus allocator overhead, and **every megabyte of retained
data costs about two megabytes of RSS**. The retained set is not what it was assumed to be: at full
run it is `gofront.toSyntax` 54MB (the canonical trees), `filterByOverlap` 45MB and
`comparator.intersect` 36MB and `profileNotes` 33MB (all per *pair*, scaling with the 40 225-pair
union), `wlBagOf` 16MB, `LabelWeights` 11MB. `Fingerprint.Shingles` — proposed for removal on the
grounds that it is a per-unit slice with exactly one reader — retains **1.5MB, 0.47%**, and folding
it away was dropped on that measurement. Measure the retained set before trading a field away for
it.

**That measurement was then acted on.** `analyzer.SimilarPair` was **1 168 bytes**, of which
`A, B parser.CodeUnit` by value was 976 (84%) — two whole unit copies per pair, while `AIdx`/`BIdx`
were already on the struct and `units[AIdx] == A` held by construction at every construction site.
The fields are gone: the struct is **192 bytes**, and a consumer that renders a pair takes the units
slice beside it (`reporter.Print`, the way `PrintFamilies` always did). Removing them rather than
making them pointers was the deliberate choice — it turns every stale reader into a compile error
instead of letting one keep a value that is no longer stored, and it leaves no aliasing invariant to
maintain. The blast radius was ten production sites, eight of which already had `units` in scope.

`RankKey` was the one reader inside `analyzer`, and only to ask whether both sides are test units,
so it (and `SortForReport`/`SortForReportWith`, and `bench.RankKey`) now take the slice. **A nil or
short `units` skips the test discount rather than panicking** — that is what a pair built without a
corpus behind it did before, when its two zero-value `CodeUnit`s carried an empty `File` that is not
a test file, and several rank tests depend on it.

`filterByOverlap` was fixed in the same change: it sized the survivor slice at `len(pairs)` — the
whole union, 40 203 pairs against 18 461 survivors — so half of it was live heap for the rest of the
run. Counted first, then allocated exactly.

Measured on moby: that slice **44.79MB -> 3.39MB**, live heap **317.6MB -> 257.8MB (-19%)**, peak RSS
**712MB -> 642MB (-10%)**, `--format json` and stderr byte-identical on all seven rungs. What is
left at the top is `gofront.toSyntax` 54MB (the canonical trees), `profileNotes` 37.6MB and
`comparator.intersect` 29.3MB.

**`profileNotes` was the third instance of one pattern, and naming the pattern is the point.** An
arena equilibrium is a property of a *unit*; the annotation loop was copying one per *pair*, so moby
built 36 922 sets of survivor and extinct masses over at most 7 658 distinct units. `profileCache`
(`cmd/analyze.go`) builds each unit's note once and shares the mass slices — safe because the two
renderers only range over them, and the annotation loop is sequential, which the type says out loud
in case that loop is ever fanned out. Measured: live heap **225.3MB -> 200.3MB** (-25.0MB, against a
0.14MB floor) and **46.7MB less allocated**, so it is cheaper on both axes at once.

That is the same shape as `analyzer.BuildLabelKinds` (797MB, 21% of a run), `ontology.split` (306MB)
and `concepter.Graded` before it: **per-unit work redone per pair**. Four sites, each found by a
profile rather than by reading the code, and each invisible until the pair count made it large. When
a footprint or allocation number here looks wrong, ask first whether something that belongs to a
function is being recomputed for every pair that function appears in.

**Releasing the canonical trees was rejected, then re-measured, then adopted — and the reversal is
the lesson.** After `index()` the only consumer of `CodeUnit.Canonical` is the explain sentence's
label table, so `analyze` builds that table over the whole corpus and drops the trees, and the heavy
half of the pipeline runs without them.

Where it happens is forced from both sides. Not in `finishAnalyze`, which starts culture on its own
goroutine — culture passes `units[i]` to `CallTokens` and `flowFeatures` **by value**, so writing any
field of a unit while it runs is a data race whether or not culture reads that field. Not in
`index()` either, which is the whole of `doppel query` and `doppel fingerprint`: both want the trees,
and would pay for a table they never read. So it sits in `analyze`, between the two.

It frees ~23MB of the ~51MB that `gofront.toSyntax` allocates, `Canonical` being one of the two trees
it builds. **Measured with `DOPPEL_MEMSTATS`: live heap 249.9MB -> 225.3MB at the end of the run,
-24.6MB from calibration onward, against a per-stage noise floor of 0.18-0.82MB** — thirty to a
hundred and thirty times the floor. It costs +10.3MB of total allocation (+0.4%), the table now being
built over every unit rather than the paired ones, and the ladder stays byte-identical, explain
sentences included.

**It was reverted once, on a measurement that was simply wrong.** The sampled heap profile put live
heap at the peak point at 240.66MB before and 240.79MB after — no change — and peak RSS medians
differed by less than the before-distribution's own spread, so the change looked like it bought
nothing against a real price: a lifetime invariant on `Canonical`, a `Result.LabelKinds` coupling, and
a degraded sentence for the free `Explain` on tree-less units. Re-run under exact counters, the same
patch shows -24.6MB. The instrument, not the change, was the problem. Two rules follow:

- **A footprint change is not decidable from a sampled profile.** Use `DOPPEL_MEMSTATS`.
- **A negative result from a coarse instrument is a statement about the instrument.** Sharpening it
  and re-asking is cheaper than it looks, and here it overturned the answer.

The two prices are still paid, and they are the reason this is documented rather than merely done.
`Canonical` is nil on every unit of a `Result` that came back from `analyze`, and non-nil on one from
`index()` alone; and `analyzer.Explain`'s free form, handed two tree-less units with no table, says
"structures differ; no canonical tree to name the difference" instead of falling through to the h=0
tier, which would read an empty diff as "the same statement kinds" and be confidently wrong.

**`DOPPEL_MEMSTATS` is the answer to that problem and the way to measure the next one**: exact
counters instead of samples, a floor of 0.02MB rather than 13.6MB. Its first use was to re-open the
canonical-tree question above, which the sampled profile had closed wrongly.

That is the standing gap: `internal/bench/pipeline.go` omits culture, habitats and arenas
because "they annotate, they never rank", which is right for ranking measurement and wrong for
performance measurement — together with annotation and the snapshot encode, roughly a third of
a run is invisible to `task bench`. The CPU profile reads the same run differently again:
`runtime.gcDrain` was 36% cumulative and `runtime.scanobject` 28%, which is what put the heap
profile ahead of parallelism in the optimisation order and found the `Explain` site above.

## Key types

- **CodeUnit** (`internal/parser/parser.go`) — one function/method, projected from a
  `syntax.File` by `unitsFrom`: `Name`, `File`, `Lang`, `StartLine`, `Body`, `Signature`,
  `Package`, `Concepts`, `DocComment`, `Exported`, `ReceiverType`, `Callees`, `Fingerprint`,
  `Generated`, `Signals` (the seed rules' evidence channels), and `Canonical`/`CanonRules`
  (the frontend's canonical body and the log of what its canonicalizer rewrote — the WL bag
  and the hash-cons are built from the first, `analyzer.Explain` reads the second; both are
  empty for a language with no canonicalizer). `Lang` is what `SameBuildUnit` compares;
  `Package` falls back to the containing directory for a language with no package clause,
  which is all `culture`'s habitat model needs since it treats the key as opaque.
  Methods are named `"*Server.Start"` — the receiver keeps its
  star; `parser.MethodName` strips it back off. `Signature` is rendered text — `([]int) (int)`,
  types in order, names dropped, one entry per declared name, and names inside a function type
  dropped too (`func(f *flag.FlagSet) bool` reads `func(*flag.FlagSet) bool`) — and is what the
  `sig:` line and the interface-implementation kind read; `Fingerprint.Types` (the sorted
  `in:`/`out:` type *set*) is what the similarity score reads. (For a long time `Signature` was empty on every unit: the old
  extractor handed an `*ast.FieldList` to `go/printer`, which rejects it silently.)
- **Concept** (`internal/parser/parser.go`) — `{ID string; Confidence float64}`, one graded
  membership; `CodeUnit.Concepts` holds them ascending by ID. It replaced a bare `Patterns
  []string`, and the rename was deliberate: every reader became a compile error, so none could
  silently keep a boolean view of a graded fact. `parser.ConceptIDs` is the boolean projection —
  every caller of it is a place that must *not* see corpus-relative weights, the merge-signal gate
  above all — and `parser.Certain` builds confidence-1 memberships for the callers that legitimately
  have bare IDs (test fixtures pinning behavior that has nothing to do with confidence).
- **Fingerprint** (`internal/fingerprint/fingerprint.go`) — `WL` (the Weisfeiler-Lehman label
  bag: rounds 0..3 merged, sorted ascending by label, built from `syntax.Func.Shape` — the
  frontend's canonical body where it has a canonicalizer, the body as written where it does
  not), `Shingles` (sorted, deduped 3-gram hashes),
  `Flow` (control-flow histogram), `Depth` (nesting-entry histogram), `Types` (normalized
  param/result types) and `Nodes`. **`WL` is the only structural multiset left**: it feeds the
  `wl` code-shape component *and* the shape retrieval channel (see *Trophic structural energy*),
  so the number that retrieves a pair and the number that ranks it read one feature set. Each
  `LabelCount` carries `H` (the refinement round) and `Kind` (the node kind the label was computed
  at) alongside the count, in padding the two-field struct already wasted — `Count` is `int32` to
  keep it at 16 bytes, which is why the merge loop's cost did not move. `Shingles` now feeds only
  `snapshot.Digest` — the digest answers "did this body change" about the code *as written*, which
  is a different question from the canonical shape the score reads. `Build` reads **two** trees
  for exactly that reason: `Body` for the token stream, the histograms and the node count, and
  `Shape()` for the bag. The zero value means "no body" and never matches anything.
  `fingerprint.LabelIDF` (built once per run in `index()`) is the corpus surprisal `ln(N/df)` of
  every WL label, over presence df; an unseen label answers `ln(N)` (df 1), never 0 — a zero
  weight does not make a label neutral in a ratio, it makes it invisible.
- **Term / Ontology** (`internal/ontology/ontology.go`) — the vocabulary: four disjoint rooted trees
  (`entity`, `relation`, `concept`, `role`) carrying definitions, relation weights, and `Validate()`.
  Role IDs are exactly `ClassifyRole`'s return values. Concept leaves are per-run: the abstract
  interior is authored, the concrete leaves come from `DerivedConceptTerms` — see *The ontology*.
  `WeightedTerm` is a term plus a confidence, which is what the graded scorer methods take.
- **ConceptDoc** (`internal/concepter/concepter.go`) — the architectural context the comparator
  scores. It is no longer rendered to text anywhere; `Format()` existed only to build embedding
  input and is gone.
- **SimilarPair** (`internal/analyzer/similarity.go`) — `AIdx`/`BIdx` into the run's `units`
  slice, `Score`,
  `Breakdown` (per-component code similarity), `Evidence` (**nil until the structural
  comparison stage**), `Retrieval` (**nil for `FindSimilar`-produced pairs** — set by the
  pipeline from retriever candidates), and `NamedShape` with `HasNamedShape` (false on a pair
  nothing measured it for, which is not a zero).
- **StructuralEvidence** (`internal/comparator/comparator.go`) — the weighted overlap result.
- **Candidate / Stats / Options** (`internal/retriever/retriever.go`) — one retrieved pair with
  per-channel evidence masses, the run's channel statistics, and the retrieval knobs (the df caps
  live on `Options` so tests can shrink them; they are not flags).
- **Concept / Feature / Model / Options** (`internal/lexicon/lexicon.go`) — a learned concept with
  its weighted vocabulary, its `Scale` and `Floor`, and its `Seed`/`Anchor` provenance; `Model`
  carries the concepts, the per-unit assignments (positional, like `docs[i]`), and `Stats`. Like
  `culture`'s and `retriever`'s, none of `Options` is a flag.

### Candidate retrieval

Retrieval is an information-retrieval stage, not a similarity ranking: its job is recall — get every
pair with enough informative shared evidence in front of the comparator cheaply — and its unit is
**evidence mass in nats**, `Σ ln(N/df)` over shared rare features. All three channels share the
skeleton: build an inverted index, drop features with `df < 2` (can't pair) or `df > cap` (corpus
idiom, zero evidence), accumulate shared mass per neighbor in ascending feature order, keep each
function's top `--channel-k` (default 5) by `(mass desc, idx asc)`.

| Channel | Features | Cap (Options) | Extra gates |
| --- | --- | --- | --- |
| shape | Weisfeiler-Lehman labels (`fingerprint.WLBag`, presence-df IDF, min-count multiset mass) | `MaxLabelDF` 50 | `--min-nodes` eligibility; admits only pairs with exact `code-shape >= --threshold`, probing at most `4*ChannelK` neighbors |
| concept | learned concepts + non-root taxonomy ancestors (enumeration only) | `MaxConceptDF` 250 | none — evidence is `Scorer.SharedInformationW` (`Σ min(conf)·IC(LCS)`) over the membership sets |
| call | resolved internal callees (qualified) + import-qualified external calls via `RefPath` (full import path) | `MaxCallDF` 50 | none; bare names and variable-receiver calls are never tokens |

The union is deduped on `(min idx, max idx)`; every union pair then gets **definitive** evidence on
all three channels regardless of which admitted it, plus the exact `fingerprint.Breakdown`
(memoized). Summing the three masses into `Total` is coherent because all three are log-evidence
over the same corpus of N functions — do not normalize the components before summing.

Consequences worth knowing:

- **The absolute caps are not one number in nats, and that was measured and kept.** A cap of
  50 is `ln(N/50)` nats of required information: ≈1.5 on cobra, ≈5 on moby. `Options.MinIDF`
  replaces both caps with one floor — `cap = ⌊N·e^−MinIDF⌋` with each channel's own N
  (shape-eligible units for labels, all units for calls; a derived cap below 2 is not clamped,
  the channel is honestly empty and `Stats` says so) — and `TestMinIDF`/`TestMinIDFLadder`
  (guard `DOPPEL_BENCH_MINIDF=1`) measured it. Small corpora reproduce the fixed caps at 1–1.5
  nats (cobra: 826 candidates either way; a 1.0 floor reads merge 5.0 / fp 40.7 against the fixed
  5.2 / 40.0). The large corpora do not: a 1.0 floor derives caps of 2158/2812 on moby, grows its
  union 17 471 → 25 813 (+48%; prometheus +37%, hugo +17%), suppresses nobody, and reshuffles the
  top ten — no junk enters, but prometheus's `jaroWinkler` and `addBuckets` pairs leave its top
  eight — at half again the compare cost, with no label able to certify it as better. **Not
  adopted**: `MinIDF` is an Options-only measurement seam (no flag, default 0), and the absolute
  caps stay because what they do on the large rungs is visibly load-bearing and unlabeled. The
  adoption rule, should gin/chi labels arrive: golden green on every labeled corpus, cobra merge
  mean not worse and FP mean not lower, no corpus suppressing > 2× more functions than fixed, and
  the large-corpus top-20s reading at least as well.
- A label/token in *every* unit has `idf = ln(N/N) = 0`; zero-mass neighbors are never admitted.
  The 130-clone `Error()` bucket exceeds the df cap entirely — those functions contribute no
  structural candidates and can only enter via concept/call evidence, which is the intended
  common-idiom suppression (no name-based heuristics anywhere).
- **The df cap bites at the shallow rounds and almost never at the deep ones.** A depth-3 label
  is a near-fingerprint of the subtree under it, so on any corpus most h=3 labels have df 1 or 2
  and the `≤ 50` bound never engages there. Suppression is therefore a property of h=0/h=1, and
  the deep rounds are close to pure "is this an exact clone" evidence at maximal weight. That is
  what makes exact agreement superlinearly better rewarded than partial agreement — agreeing at
  h=3 on a node implies agreeing at h=0..2 on it, so a deep match is counted four times where a
  shallow one is counted once. It is honest under the channel's own arithmetic and it is why a
  trivial-but-unique body can now out-earn a substantial partial match; see *Trophic structural
  energy*.
- The concept channel indexes ancestors so two functions with no concept in common can still meet
  under a shared parent, but the *evidence* is always the graded shared information of the
  membership sets — a pair meeting only at a shallow ancestor earns only that ancestor's small IC,
  and a pair where either side barely carries the concept earns only what that side claims.
  **Postings are unweighted**: a unit posts under a concept it is a member of at all, so `df` keeps
  meaning "how many functions carry this", which is the quantity the cap is stated in. Confidence
  bends the evidence, not the index.
- **The channel got much louder when concepts became learned**, and that is the main behavioral
  shift of the change. On doppel's own corpus it went from 63 admitted pairs to ~1300, and
  concept-only pairs from 3% of the union to 43%; on moby, 2410 → 12050. A fixed fourteen-tag
  vocabulary simply could not distinguish enough functions to retrieve on. The golden benchmark is
  what judges whether that is recall or noise — see *Development*.
- `ontology.Scorer.SharedInformationW` exists precisely so retrieval never recomputes mass as
  `Σ ic.Of(m.LCA)` — that hits `Of("")` (the unknown sentinel) for unknown-term self-matches.
- `Stats.Suppressed` / `Stats.LargeBuckets` are diagnostics on stderr, not gates.
- On the large reference corpus (~8k functions): ~22k union pairs, a few seconds end to end (the
  old all-pairs scoring took ~20s), ~60% of pairs call-only, ~9% concept-only.

### Trophic structural energy

The shape channel's features are the **Weisfeiler-Lehman label bag** (`fingerprint.WLBag`, built
in `Build` from `syntax.Func.Shape` — the frontend's canonical body where it has a canonicalizer):
one label per node per refinement round h = 0..3, merged into one multiset. h=0 is the node kind
(`IF`, `RETURN`, `CALL/Errorf` — a call keeps its callee name, identifiers collapse to `ID`); each
further round folds in one more edge of children, so h=3 at an if-statement is that whole guard
and h=3 at a loop is its body. `LabelIDF` is the same presence-df `ln(N/df)` the other channels
use.

`wlLabel0` is the one place `syntax.Kind` and `fingerprint.LabelKind` meet, and the mapping is
total and one-to-one on purpose. `LabelKind` is this package's own enum rather than the IR's
because the label is a hash of the kind's *name*: the name has to be pinned where the scoring
lives, or the IR could reword a kind and silently move every score in the tool. `labelKindNames`
is the hash input, `labelKindWords` the reader-facing word `wlexplain` prints — one table each,
index-aligned, so a kind cannot be named one thing in a sentence and hashed as another in a bag.

**The multi-level pattern multiset this replaced is gone** — `fingerprint.Pattern`,
`extractPatterns`, `l0ExtraWidths`, `pattern.go` and `defuse.go` in full, which means the L0 token
n-gram windows at widths 3 and 5, the L1 call/operator shapes, the L2 statement renders
(`if(bin:!=(id,nil))`), the L3 loop-call summaries and statement bigrams, and the **entire L4
def-use flow pass** (`flow:call:Open→call:Close`) existed only as pattern features and were
deleted with them. Five hand-built extractors, each with its own idea of what was salient and its
own way of being wrong about it, and overlapping: an L0 3-gram over a return and the L2 render of
that same return were two spellings of one fact, both indexed, both weighted. A WL bag is that
ladder from one uniform recurrence, with no extractor deciding what is worth naming — and it is
the multiset the *score* already reads, so one feature set now serves retrieval and ranking.

What is lost is the **render**. A pattern's `Render` string was the hash's own serialization, so
explanation and hash could not drift. A WL label is a hash of a subtree and has no short faithful
name: the `shared structure:` block now prints `fingerprint.DescribeLabel` — `depth-2 IF ×3`, the
round and the node kind, with the multiplicity when above 1. That is a real, checkable claim ("a
guard two levels deep matched exactly, three times") and a strictly weaker one than
`if(bin:!=(id,nil))` was, because it does not say *which* guard. Naming the subtree would mean a
second serialization of the thing the hash already is, which is the drift the pattern levels spent
their renders avoiding. `LabelKind` is an enum whose `String()` is the hash input, so the
vocabulary cannot fork; `Label` travels on `SharedChain` so a consumer can join on the identity.

**Lost from the bag, not from the tree.** `doppel fingerprint <path> <fn> --label <hex>` recovers
the render at debug time: `fingerprint.LabelChains` re-derives every node's label vector from the
same recurrence (calling `wlLabel0`/`wlKind`/`wlHash`, never copying them — the `wlexplain.go`
rule), the lookup is a scan for every `(node, round)` whose label matches, and each hit prints two
ways. The *render* is Go text from `gofront.CanonicalRenders`, which re-parses the file, runs canon
again and pairs each canonical `ast.Node` with its `syntax.Node` by the index-wise order
`TestMapperPreservesOrder` pins; `cmd` refuses to show it unless `fingerprint.WLBagOf` over the
re-derived tree equals the unit's stored bag, label, count, round and kind alike. It is the
**canonical form** — `canon.Clone` zeroes every position by design, so bound identifiers read
`x0, x1, …` and every rule's rewrite is in place — never the source as written, and the section
says so. The *outline* is `fingerprint.Outline`: the label_0 vocabulary truncated at the label's
round, which is exactly the extent the hash folded in, printed whenever there is no render (a
`lexfront` language, a field list) or the render shows more tree than the label saw. The render
is the convenience, the outline is the claim, and nothing *stored* gained a second serialization:
the bag is still opaque hashes, and this view is rebuilt from the tree on demand.

Three quantities per pair, all from one sorted-intersection pass (`pairEvidence`):

- **Shape evidence** = `Σ idf·min(count)` over cap-surviving shared labels — shared structural
  energy, the retrieval mass.
- **TrophicSimilarity** = `2·SharedEnergy / (E_A + E_B)`, reported as `trophic:`, where energy on
  both sides is **cap-surviving (informative) energy only**. Exact clones of a rich function read
  1.00; an idiom bucket whose every label exceeds the df cap reads 0/0 = 0.00 (`DataSourceName ↔
  Error`); everything between is the fraction of informative structure the pair shares. Two exact
  twins whose shape sits *between* df 2 and the cap legitimately read 1.00 with small energy — the
  energy ranks, trophic explains.
- **Shared labels** = the highest-energy shared labels, `(energy desc, depth desc, label asc)`,
  top `ChainTopN` (3 default, 20 under `--debug`; `-1` unbounded, `0` none). Depth descending is
  the WL analogue of the old level ranking — an h=3 label folds three edges of context, so it is a
  more specific claim than an h=0 node kind at equal energy. Every shared label is a candidate now
  (the pattern channel offered only its L2+ levels), so the top N is **selected by insertion**
  rather than sorted: a substantial pair shares hundreds, and sorting them all per pair over tens
  of thousands of pairs is real cost in a stage that exists to be cheap.

Trophic explains; it never ranks (`Total` stays Shape+Concept+Call) and never blends into
code-shape or overlap.

**The consequence that moved a default.** Because every body produces `wlRounds+1` labels per
node, a *trivial* body that happens to be corpus-unique earns maximal-IDF evidence at h≥2, where
the pattern hierarchy gave it nothing (a one-liner has no loop, no bigram and no def-use edge, so
it could only earn L0/L1 mass, which the df cap ate). On cobra this put `commandSorterByName.Less
↔ byName.Less` — a 16-node one-liner, code-shape 1.00, shape mass 107.8 of which every deep label
is df=2 — at rank 20, tripping the golden benchmark's no-false-positive-in-the-top-20 assertion.
**`--min-nodes` was recalibrated 12 → 18 in the same change** (and later relaxed to 16, the
lowest value that still holds the pin — see *Fingerprint scoring*), being the guard that exists for
exactly this ("one-line accessors match each other at 1.0 and flood the channel") and whose 12 was
calibrated against the retired feature set. See *Fingerprint scoring* for the recall nuance and
*Rough edges* for the alternatives that were measured and not taken.

### Corpus culture

`internal/culture` models the repo's *local conceptual practice* from counts alone — the ontology
says what a concept is, culture says how this corpus normally expresses it. Built once per run by
`culture.Build(units, docs, cg, DefaultOptions())`; summarized on stderr as
`Culture: N concepts modeled, N associations, N unusual realizations`.

**Ecology** — PMI associations over unit-level binary co-occurrence, three kinds: tag~tag,
tag~role, tag~call (resolved call tokens, df ∈ [2, 50]). `PMI = ln(N·c(a,b)/(c(a)·c(b)))`.
Reported only when informative: positives need `count >= 3` and `PMI >= ln 2`; negatives need
`expected >= 3` and `count <= expected/2` (count 0 stores `PMI = -Inf`, rendered as "never" if
ever rendered). Ordering: positives by PMI desc, negatives by PMI asc, ties on (Kind, A, B).
**Associations are still deliberately unsurfaced per-pair** — an association annotates the corpus,
not a pair. That argument is what decided where they *do* belong: the markdown report's **Local
practice** section, which is corpus-level by construction. A `doppel culture` command would be the
next home for the full list, which the report bounds.

**Prototypes + typicality** — for each tag with **≥ 5 members**, five feature channels with
integer-percent weights (sum pinned at exactly 100): calls 40 (resolved call tokens, no df cap —
typicality measures normality, not rarity), flow 20 (binarized `FlowLabels`), cotags 15, role 15,
package 10. Channel typicality is **leave-one-out**: for member i with feature set F,
`T = Σ_{x∈F}(cnt(x)−1) / (|F|·(m−1))` — the mean over other members of `|F_i∩F_g|/|F_i|`,
computed with an integer numerator so it is order-independent. Empty F scores
`(#other empty members)/(m−1)` — doing nothing can be the norm, and no channel is ever skipped, so
no weight renormalization exists. A member never certifies its own normality; identical members
score exactly 1.0.

`Atypical(i,c) ⇔ median(c) > 0 && Typ(i,c) < 0.5·median(c)` — relative to the concept's own
median, so a legitimately diverse concept lowers its own bar and a tight concept can flag nobody.
Membership stays binary (the tag); typicality grades it. The report surfaces notes only on a
pair's **shared** tags ("you both claim transaction but B does it unlike anything else here" — the
drift-vs-duplication signal), one `culture:` line per note, per-channel detail under `--debug`.

### Habitats and conventions

The thermodynamic static layer, also in `internal/culture` (habitat.go, convention.go): how well a
function fits where it lives, and how strict each concept's practice is. Human vocabulary in
output (fit, surprise, convention); precise terms live here.

**Habitat** = a Go package with ≥ `MinHabitatMembers` (5) functions (empty package names are
skipped; smaller packages are silent). Channels are the culture channels minus `package`
(constant within a habitat): calls 44 / flow 22 / tags 17 / role 17 — integer weights summing to
exactly 100, pinned. **The smoothing identity is load-bearing**: leave-one-out counts plus one
pseudo-count collapse to the plain presence fraction, `P_i(x|h) = (cnt_-i(x)+1)/((m−1)+1) =
cnt(x)/m` — no surprisal is ever infinite, everything is integer counts over one denominator, and
a member never certifies its own normality beyond the pseudo-count.

- **Strain** = weighted mean feature surprisal (mean per channel, so richness is not penalized;
  an empty feature set scores the empty-set event — doing nothing can be the norm).
- **Temperature** = median member strain (one alien cannot heat the habitat enough to excuse
  itself).
- **Fit** = excess-energy Boltzmann factor: 1.0 when strain ≤ T; `exp(−(strain−T)/T)` above; the
  median member reads exactly 1.0 by construction. T = 0 (frozen habitat) makes any deviation
  fit 0.0 — branch order keeps all-identical habitats at 1.0.
- **Misfit** ⇔ strain > `MisfitFactor` (2.0) × T, or any positive strain when T = 0. At factor
  2.0 this is fit < e⁻¹. Only misfits produce `habitat:` report lines.
- **Subsystem rollup.** With `Options.Root` set (the pipeline passes the analysis root; tests
  leave it empty and see no subsystems), a second partition models **subsystems** — the parent
  of each file's directory, slash-relative with a trailing slash (`tpl/`, `internal/`;
  `subsystemKey`) — with the same features, weights and math (`buildHabitatModel` is
  partition-agnostic; a coarser habitat just has a larger m). A unit is a **Misfit** only when it
  is alien at every level that can judge it: a package misfit whose subsystem (when modeled)
  says it fits is **excused** — drift across a directory, not a function out of place. `Stats`
  carries `SubsystemsModeled` and `MisfitsExcused`; the stderr line becomes `Habitats: 126
  modeled, 538 misfits (121 excused by subsystem), 31 subsystems; …` and stays byte-identical
  to the old form when no subsystem is modeled; a confirmed misfit's report line adds `;
  subsystem tpl/ fit 0.30`. Package-level superlatives and every package pin are unchanged.
  `PackageMisfit` is the raw rule for diagnostics. On the ladder: hugo 659 → 538, prometheus
  340 → 195, moby 253 → 101.
- **Norm** = mean member fit — the `package norm` contrast number and the stderr superlative
  ranking (median fit would be ≈ 1.0 always; the mean is dragged by outliers, which is the
  signal).

**Convention strength** per prototyped concept: 1 − the mass-weighted mean **Bernoulli** entropy
of feature presence across members, per channel, combined with the prototype's 40/20/15/15/10
weights. Bernoulli-per-feature rather than entropy over the mass distribution, deliberately: a
concept where every member does the same two things has uniform masses (maximal mass-entropy)
but zero presence-disorder — universal co-occurrence is unanimity, not diversity. Empty channels
score 1.0 (unanimity of absence). Shown as `convention` on culture notes; superlatives on stderr.

### The concept arena

`internal/culture/arena.go`: instead of five independent booleans, each function is an arena where
candidate concepts compete for its evidence under deterministic replicator dynamics, yielding an
equilibrium **concept profile** (masses summing to 1) and an **ecosystem state**. Everything is
corpus-derived — the PMI ecology is the arena's physics.

- **Candidates**: the unit's own tags ∪ concepts with a reported positive (PMI ≥ ln 2) tag~call
  association to any of its resolved call tokens ∪ positive tag~role associations to its role.
  Empty set → silence (`ArenaProfile` ok=false), not a state.
- **Evidence(f,c)** in nats, fixed order: tag presence → `IC(c) = ln(N/df)` (plain, matching the
  retriever idiom), + each positive tag~call PMI over the unit's tokens, + positive tag~role PMI.
  Deliberately not typicality-scaled (asymmetric for unprototyped concepts; future work).
- **Interactions**: reported TagTag PMI as-is; `-Inf` (never co-occur) maps to `−ln N`, the
  largest finite repulsion the corpus can express; unreported pairs 0; diagonal 0 (the
  replicator's own mass term carries self-reinforcement).
- **Dynamics** (consts, not Options: η 0.25, 64-round cap, 1e-9 convergence, 1e-6 extinction
  clamp): `x' ∝ x·exp(η·(F − maxF))` with `F = E + Σ M·x`, all in fixed ascending-candidate
  order; the max-shift makes overflow impossible and is scan-order independent; clamped concepts
  never revive.
- **States, pinned precedence**: **weak** (TotalEvidence < ln 2 — an equilibrium over noise is
  noise) → **conflict** (≥2 survivors with a reported-negative interaction — checked before
  dominance so the smell is never masked by a big top mass) → **dominance** (1 survivor or top ≥
  0.6) → **coalition**. Survivor floor 0.05 (max mass ≥ 1/9 so someone always survives).
- **Report**: `profile A: transaction 0.39  db_access 0.34 (coalition)` under the unit lines
  (the flat `concepts:` line stays); extinct candidates + rounds under `--debug`; stderr
  `Ecosystems: N profiled (…)`. Profiles never rank.

On real corpora the flagship behavior is visible: units tagged `validation, db_access, mapping`
(fixture-string tags) equilibrate to `validation 1.00 (dominance)` — the unsupported tags go
extinct because they explain none of the surrounding evidence.

### Fingerprint scoring

`fingerprint.Similarity(a, b, idf)` blends four components; weights are constants and sum to
exactly `1.00`.

| Component | Metric | Weight |
| --- | --- | --- |
| WL labels | corpus-weighted multiset Jaccard over the WL bags | 0.60 |
| Control flow | cosine over the node-kind histogram | 0.20 |
| Nesting depth | cosine over the entry-depth histogram | 0.05 |
| Signature | Jaccard over normalized param/result types | 0.15 |

The 0.60 slot used to be Jaccard over hashed 3-grams of a flattened token stream. A shingle is a
window over a *linearisation*: it cannot tell a condition from the statement it guards, and two
shingles adjacent in the stream may be nowhere near each other in the tree. A WL label is a
subtree summary, so sharing one is a claim about shape. The metric is

    jaccard = Σ w·min(a,b) / Σ w·max(a,b),   w = ln(N/df)

with `w` the label's surprisal in *this* corpus, so **code shape is corpus-dependent now** — a
structure every function in the repo carries weighs exactly 0 and is not a finding. The blend
weights themselves did not move: re-tuning them in the same change as the metric would leave
nothing to attribute a ranking move to.

`idf` is threaded explicitly rather than read from a global, so every call site says which corpus
it is scoring against. `index()` builds exactly one `LabelIDF` after the population filter and
hands it to retrieval, calibration, family edge completion and the query probe; a nil idf means
uniform `w = 1` (plain multiset Jaccard), which is the honest answer when there is no corpus and
what the package's own unit tests score under. `analyzer.FindSimilar` counts its own over the
units it is handed — the only population a library call can claim to know.

**Containment** is a third reported quantity, `Σ w·min(a,b) / min(Σ w·a, Σ w·b)` — the same
numerator over the smaller side alone. Both fall out of one sorted merge (`Σ w·max` is
`massA + massB − shared` term by term), so a pair costs one pass. It is **never** blended into
`Score`, never enters ranking, filtering or the merge verdict, and is reported in all four
formats. A helper inlined into a long function reads low on the Jaccard and high on containment,
which is a finding no single blended number states. Both quantities are `0.0` when the
denominator is — including the case where every label a pair carries is corpus-universal, the
same convention `TrophicSimilarity` uses for a pair whose every pattern is idiom.

The depth histogram (`Fingerprint.Depth`, 6 buckets, deep tails folded into the last) records the
nesting depth each control-flow node is *entered* at; the seven statement-bearing constructs (if,
for, range, switch, type switch, select, funclit) push a level for their children. It exists
because flattened tokens carry no depth: sequential ifs and nested ifs used to have identical
token bags, identical flow histograms, and score 1.0. Depth's 0.05 was carved entirely out of
Flow (0.25 → 0.20) — nesting is flow-adjacent, so flow pays for it. Rendered as `nesting:` in the
breakdown line. A nesting change is a body change: `snapshot.Digest` hashes Depth (snapshot
Schema 4).

**The signature component reads a type's identity, not its spelling.** It is a Jaccard over
`Fingerprint.Types`, built from `syntax.Param.Type`, and `gofront.printType` renders that with the
parameter and result names stripped from every function type inside it (`unnameFuncTypes`):
`n func(f *flag.FlagSet, name string) flag.NormalizedName` contributes
`in:func(*flag.FlagSet, string) flag.NormalizedName`, which is what Go's type identity says it is.
Struct field names, interface method names and embedded types are part of a type and stay. The
names used to stay too, so a rename-only copy of a function with a func-typed parameter read
code-shape 0.85 — WL bags equal, signature sets disjoint — and the `sig:` line printed two
spellings of one type. The plant-and-recover harness found it (`rename-in-type`, mean 0.89 → 1.00
over 14 plants). The rewrite copies nodes and keeps their positions rather than going through
`canon.Clone`, whose position-free tree go/printer lays out differently (`struct{}` becomes
`struct { }`), so a type with no function inside it renders byte-identically — checked over every
declared parameter and result in every `.go` file of the ladder, vendored and test files included.
In the analysed populations it moves the type set of 5 functions on cobra, 19 on chi, 1 each on
conc and gin, 125 on hugo, 38 on prometheus and 70 on moby. At the shipped defaults it only ever
raises a score: chi 5 pairs (and its calibrated threshold 0.45 → 0.46), hugo 5, moby 96 (6
merge-worthy flips), the rest none; no top-20 set changed, and chi's top ten swapped two
neighbours. The cobra golden scorecard is byte-identical with and without it, measured both
before and after the tail-guard canon rule landed. `Digest` hashes `Types`, hence snapshot
Schema 13.

`SizeRatio` is reported in the `Breakdown` but **not** scored — Jaccard already penalizes size
mismatch through the union, so damping again would double-count it.

**Unmeasured components are left out, not scored as agreement.** A frontend says what it could
not measure: `syntax.Func.Untyped` (no types read) and `syntax.Func.Unnested` (a control-flow body
it could not attach under its statement). They reach the fingerprint as `NoTypes`/`NoNesting`.
When either side lacks one, `Similarity` leaves that component out (`Breakdown.NoSignature`,
`Breakdown.NoDepth`). It scores the rest under `Weights.Effective`, which is `Scaled(i, 0)` once
per absent component: the weights left are renormalised to the blend total, so a perfect match
on what was measured still reaches 1.0. The zero value of every flag is "measured", so gofront
and every hand-built fixture score bit for bit as before. `Effective` hands back the weights
untouched, and the four-term sum is the same expression. Measured: `--format json` is
byte-identical on all seven rungs and doppel's own tree under `--languages go`, stderr too, and
the cobra golden scorecard is unchanged.

`lexfront` sets `Untyped` on every function and `Unnested` exactly where `keywordStmt` found no
brace body for an if/for/switch/select. That is every Python suite, and every braceless C-family
statement. A switch arm (`case`, `when`) owns no body in any grammar, so it does not count, and
a body with no control flow has nothing to lose. **Flow stays scored**: lexfront really does
count if/for/switch/return from keywords. It is coarser than gofront's, and its both-zero rule
is the same one Go has always used.

Why it exists: an agent-response study (Oct–Nov 2026) found non-Go code-shape was 0.40 + 0.60·wl
on every pair. The median non-WL part was exactly 0.400 for C, C++, C#, JavaScript, Python, Rust
and TypeScript, against 0.13–0.40 for Go. Two empty type sets and two flat depth histograms each
read 1.0, and flow nearly always agreed. So every floor stated in code-shape (the notes' 0.60, the
merge verdict's 0.40, families, forks) fired on a third of the label evidence a Go pair needs.

After the fix, on four mixed and non-Go repos:
- Non-Go merge-worthy pairs fell by 54–88%: living-weather 701 → 191, 2048_ml 222 → 93, a JS
  bundle 113 → 14.
- Pairs at ≥ 0.60 fell less: 83 → 63, 65 → 59.
- Calibrated thresholds fell 0.44–0.45 → 0.34–0.39, because the null no longer has the floor.

In a mixed repository that last point moves the *Go* population a little too: the same pairs
score the same, and a lower calibrated threshold admits a few more Go candidates.

On the study's labels, non-Go code-shape ranks accepted against rejected pairs no better than
before (AUC 0.42 either way). Removing a near-constant cannot reorder pairs; what it changes is
what the absolute floors mean.

Snapshot `Schema` 15, dashboard payload `Schema` 5.

**Named-shape is the same comparison with names kept, reported and never ranked.**
`SimilarPair.NamedShape` is the vocab lens of `lens.go` — the canonical tree with identifiers,
selected names and literal values in the labels — scored as the `wl` component is, a corpus-weighted
multiset Jaccard, against weights counted over that lens's own bags. Bound identifiers are already
positional on a canonical tree, so what it adds is the free vocabulary: fields, types, package
qualifiers, constants. A pair at `wl` 1.00 and named-shape 0.65 is one structure over different
names. That is what a mirror and a scaffold over two types look like, and it is equally what a body
that could take the difference as a parameter looks like: cobra's `MarkFlags*` merges read 0.65 and
doppel's `oldMember ↔ newMember` mirror 0.74. `TestEmbedProbe` measured that no names-kept reading
tells the two apart and that no level transfers between corpora, which is why this is a number a
reader weighs and no key, filter or verdict reads it. `namedShapeClause` adds a sentence when
`wl >= 0.60` and named-shape sits `0.25` or more under it; like `containmentClause` it restates
arithmetic printed on the same pair.

`fingerprint.LensIndex` scores it (`lensindex.go`). A names-kept bag is mostly labels no second unit
carries, and such a label can only ever count towards its own unit's mass. So the index keeps, per
unit, that mass and the labels two or more units carry, as dense ids over one weight table.
`Jaccard(a, b)` is bit for bit `WLOverlap` over the full bags under `LabelWeights` of those bags;
`TestLensIndexMatchesOverlap` pins it, and `TestNamedShapeIsTheVocabLens` pins the pipeline's number
to that reading on this tree. `analyze()` builds it beside `LabelKinds`, from the trees it is about
to release: `analyzer.BuildVocab` reads every tree once, across cores, and the thin-wrappers kind
takes its small bags from the same pass (`analyzer.ThinVocab`).

Measured on moby (7 658 functions, 4 cores): about 0.22s of a 4.4s run, half the bags and half the
index; live heap 216.0MB → 226.3MB at the end of the run under `DOPPEL_MEMSTATS`; 6% more
allocation. The first form kept the 64-bit label and its weight on every row entry and retained
27MB. **Runs that render no pair skip it** (`Params.NoNamedShape`): every hook, whose digests never
showed the number, and `doppel families`. Their pairs carry none, a snapshot writes `-1`, and the
run costs what it did. `--format json` and stderr are otherwise unchanged on all seven rungs.
Snapshot `Schema` 16, dashboard payload `Schema` 6.

**`doppel fingerprint` is how a score is checked by hand.** `doppel fingerprint <path> <fn>` prints
what `Similarity` reads for one function — the flow and nesting histograms, the type set, the canon
rules that fired, and the whole WL bag as `mass / weight / count / df / depth-h KIND` rows under
this corpus's `ln(N/df)`. `doppel fingerprint <path> <a> <b>` prints the pair: every component with
its blend weight beside it so the composite is a visible sum, and the bag merge as three partitions
— shared, only in A, only in B — whose masses are the Jaccard (`shared / union`) and the containment
(`shared / min(A, B)`). `reporter.PrintFingerprintPair` reuses `fingerprint.WeightOf`,
`fingerprint.WLOverlap`, `fingerprint.DescribeLabel` and `analyzer.CanonWord` rather than restating
any of them, and `TestFingerprintPairMergeReproducesTheScore` pins that the partition sums equal
`WLOverlap`'s two ratios on every pair of its fixture. It runs `index()` like `query` does, so the
weights are exactly a report's; a name is `package.Name` or `package.*Receiver.Method`, a bare name
resolves across packages and across methods and refuses when ambiguous. The command exists because
every other surface shows a fingerprint only through a pair that retrieval already admitted — a
pair that was *not* retrieved could not be inspected at all.

Three mechanisms do the heavy lifting, and all are load-bearing. Two are canonicalization rules
shared by the token stream and the WL labels: identifiers collapse to `ID` (so renamed clones
still match), while call *selector* names survive as `CALL:Errorf` (intent-bearing) with the
receiver expression dropped (`e`, `s`, `cfg` are arbitrary). The third is the corpus weighting
above — the token stream had no way to say that a shared shape was unremarkable, so a body made
entirely of the repo's own idiom scored as high as a genuine clone.

`--min-nodes` (default `16`) excludes tiny bodies from the **structural retrieval channel** (and
from `FindSimilar`). Without it one-line accessors match each other at 1.0 and flood the channel.
Concept and call retrieval deliberately ignore it — a small function with rare tag or call evidence
is still worth comparing.

**It was `12`, went to `18` when the shape channel moved to WL labels, and is `16`.** The number
was always a property of the feature set, not of Go: under the pattern multiset a trivial body was
suppressed *implicitly*, because a one-liner has no loop summary, no statement bigram and no
def-use edge and could therefore only earn L0/L1 mass, which the df cap ate. A WL bag has no such
floor — every body emits `wlRounds+1` labels per node, and the deep ones are df 1 or 2 whenever
the body is corpus-unique, so a trivial-but-unique one-liner now earns maximal-IDF evidence. The
measured case is cobra's `commandSorterByName.Less ↔ doc.byName.Less` (`return c[i].Name() <
c[j].Name()`, **15** AST nodes a side, code-shape 1.00, trophic 1.00): at `12` it rose to rank 20
and tripped the golden benchmark's no-false-positive-in-the-top-20 assertion.

`18` cleared that pin but overshot, closing the shape channel on small corpora (see *Rough
edges*). **`16` is the lowest floor that still holds it**, and it is pinned from both sides now:
conc's `ResultContextPool.Wait ↔ ResultErrorPool.Wait` is 16 nodes a side and genuinely identical,
so 16 admits it where 18 did not. The two pins are one node apart, which is what makes an absolute
constant sufficient — `16`, `17` and `18` score identically on the cobra labels (merge 4.5,
refactor 13.7, fp 47.0, no violations) while `15` and below re-admit the false positive at rank
20. `TestMinNodesLadder` is that measurement.

The recall nuance is worth stating plainly, because it cuts the other way: **at `--min-nodes 12`
all 18 cobra labels reach the comparator; at the shipped `16` one does not — and the one that
leaves is the false positive.** Merge recall is 6/6 either way and the merge mean is 4.5 either
way. A gate measured only as "labelled pairs retrieved" would score the old value higher, which is
why the golden benchmark asserts on the false-positive side as well.

**It also interacts with corpus-derived floors, in one direction.** The shape null is drawn over
the `--min-nodes`-eligible units, so raising the floor shrinks the null population — on conc (81
functions) past the 1 000-pair minimum, which declines calibration there entirely. See
*Calibration*. The flag is hidden on every command (`MarkHidden`, alongside `--channel-k` and
`--max-per-func`) but still parses and still has its config key; `cmd.defaultMinNodes` is the one
definition.

### Comparator weights

Each weight lives on its relation term in `internal/ontology/relations.go`, not as a constant in the
comparator, so the scoring table and the vocabulary cannot drift apart. They sum to exactly `1.00` —
axiom 7 asserts it — and the composite is clamped to `1.0`.

| Signal | Relation | Weight | Graded |
| --- | --- | --- | --- |
| shared callees (raw, incl. stdlib) | `calls` | 0.210 | no |
| shared concepts (the corpus view — see *Concept views*) | `exhibits` | 0.180 | **yes** |
| shared callers (resolved, qualified) | `called_by` | 0.120 | no |
| same role | `has_role` | 0.135 | **yes** |
| same package | `declared_in` | 0.090 | no |
| neighborhood overlap | `shares_neighborhood` | 0.030 | no |
| caller concepts | `called_from_concept` | 0.050 | **yes** |
| callee concepts | `calls_into_concept` | 0.050 | **yes** |
| same visibility | `has_visibility` | 0.045 | no |
| same receiver type | `bound_to` | 0.045 | **yes** |
| shared caller packages | `called_from_package` | 0.0225 | no |
| shared callee packages | `calls_into_package` | 0.0225 | no |

Weight provenance, two carves deep: the nine original weights were scaled uniformly by `0.9` for
the two concept-context signals (no judgment applied — a pair with no caller/callee concept overlap
scores ~10% lower, which moved two unrelated test-helper pairs out of merge-worthiness when it
landed); then `shares_neighborhood` took its `0.030` entirely from `calls` and `called_by`, because
a depth-2 neighborhood generalizes exactly what those two edges measure. That second carve is the
first change to relative order — `called_by` now sits below `has_role`, deliberately.

`ContextMergeWorthy = OverlapScore >= 0.4 && countSignals >= 2` — the **architectural half only**.
The verdict itself is `comparator.MergeWorthy(ev, shape) = ev.ContextMergeWorthy && shape >=
MergeShapeFloor` (0.4, mirroring the overlap gate), surfaced as `analyzer.SimilarPair.MergeWorthy()`,
which is the one type holding both halves. The split is forced: the comparator sees two ConceptDocs
and no fingerprint, so it cannot floor on shape itself. It is also the point — shared architectural
context structurally favours same-package siblings, which share callers and callees by construction,
so context alone reached 0.4 on pairs whose bodies had almost nothing in common (measured: a
merge-worthy label at code-shape 0.31). The field rename is deliberate: every reader of the old
`Evidence.MergeWorthy` is a compile error, so no surface can silently keep half a verdict.
**`countSignals` counts only 5 of the 12**
— callees, callers, concepts, role, package. Visibility, receiver, the two package-overlap signals
and the two concept-context signals raise the score but never the signal count: context is not by
itself a reason to merge two functions.

The concept signal counts when its *best single pairing* reaches `0.5`, not when the aggregate ratio
does. Thresholding the aggregate would be a regression rather than a guard — three tags with one
exact match average to `0.33`, so a pair that counts today would stop counting at an unchanged score.

Floor effect worth knowing: `SameVisibility` is true when both are unexported *or* both exported, and
the receiver signal scores `1.0` when both are plain functions. Any two plain unexported functions
therefore start with a free `0.09`.

### Concept views

The `exhibits` slot used to be one float, and one float can hide the thing it was computed from.
`StructuralEvidence.Views` (`comparator.ConceptViews`) is the concept signal read from every
angle it can be read from, and every angle is reported on every surface — text (`concept views:`
plus a `shared vocabulary:` line), markdown, `--format json` (`viewShape` … `viewsDisagree`) and
the dashboard's own panel — while the composite still reads exactly one number from them:

| view | question | source |
| --- | --- | --- |
| shape | what the taxonomy asserts, frequency-free | `Ontology.SetRelatedness` (Wu-Palmer over `parser.ConceptIDs`) — computed in both scorer branches from the boolean projection, so a backfilled membership never reaches it |
| corpus | what this corpus's frequencies say | `Scorer.SetRelatednessW` (IC-Lin, confidence-weighted) — `PatternRelatedness`, unchanged |
| feature | what the two sides' concepts are *made of*, no tree in between | `Scorer.FeatureRelatednessW` over `ontology.Vocabulary` |
| a-in-b, b-in-a | the feature view's direction: how much of one side's vocabulary the other's concepts carry | the same merge join, `Σmin/ΣA` and `Σmin/ΣB` |

**The feature view exists because both set matchers drop zero pairings.** `Scorer.matchShared`
skips a pairing whose `IC(LCS)` is 0 and `Ontology.SetRelatedness` skips one whose Wu-Palmer is 0,
and `IC(root) == 0` exactly — so two emergent concepts hanging from the concept root (a real
case: `anchorEmergent` leaves `Anchor == ""` when no seed shares vocabulary, and `derivedParent`
then hangs the leaf on `ConConcept`) are not matched at zero, they are invisible. The feature view
therefore does no matching at all. Each side's concepts are merged into one **profile**,
`P(f) = max over its concepts c of conf_c · w(c,f)` — max, not sum, because overlapping concept
vocabularies are the norm (`MaxOverlap` collapses only near-duplicates) and a sum would count one
feature twice — and the two profiles are joined once: `Σmin/Σmax` is the view, `Σmin/ΣA` and
`Σmin/ΣB` its direction, and the top `FeatureTopN` (3) shared features by min weight are its
evidence, selected by insertion the way retrieval's shared labels are. Confidence scales a
concept's whole vocabulary, so an identical concept asserted at 0.9 and 0.5 reads 0.56 on both the
corpus and the feature view: the two agree on what a weaker claim is worth and differ only in what
they count. `TestFeatureViewSeesRootHungConcepts` pins the whole point — corpus 0, shape 0,
feature well above 0.5 on two root-hung concepts made of the same things.

**The vocabulary travels as a side table, like IC.** `lexicon.Concept.Features` never left its
package: `lexbridge.DerivedConcepts` passes ID, seed, anchor and a prose definition, `ontology.Term` has no
payload slot, and `lexicon` may not import `ontology`. `lexbridge.Vocabulary` (shared by
`cmd` and `internal/bench`, which once carried a copy each) builds an
`ontology.Vocabulary` — feature names interned once, each concept a slice of (id, weight) sorted by
id, so a comparison is a merge join over integers — and `Scorer.WithVocabulary` attaches it.
`NewScorer` is unchanged: retrieval builds its own scorer and has no use for the table, because
the concept channel is information mass and stays so. **The profile is built by a pairwise
sorted merge over the pre-sorted per-concept lists into scratch buffers on the table**
(the scratch is the package's only mutable state, so a *Vocabulary is shareable
only for reading and `Scorer.Fork` hands a goroutine its own), never by sorting per pair — and that was measured the hard
way. A learned vocabulary has no natural size: moby's median concept carries 44 features and
its largest 2 479, and the largest is carried by hundreds of functions, so the first version,
which sorted both sides' merged vocabularies on every comparison, took the comparison stage
from 0.8s to 11.8s over 38 942 pairs and the whole moby run from 10.3s to 28.0s. With the
merge, the unbounded view costs 12.1s on moby — the whole feature is under two seconds on the
largest rung. `MaxVocabularyFeatures` (4 096) is a guard above anything the ladder produces,
not a tuning, and `Vocabulary.Truncated` rides on the stderr `Concept views:` line when it
bites: a tight cap was measured and not taken, because it barely moves the clock (11.1s at
128) and removes most of the finding the view exists for — moby's 400 pairs the taxonomy
scores 0 whose concepts are made of the same things become 230 at 512, 88 at 256 and 24 at
128, since what two large concepts share is largely their tails, every feature of which still
cleared the lexicon's information window. A scorer without a table reports the view
as **absent** (`HasFeature` false), never as zero: every renderer omits the lines, the snapshot
and the dashboard write `-1` for the three feature-side numbers (the `dashboard.Unit.Fit`
precedent), and the free `comparator.Compare` is byte-identical to what it was.
`lexicon.Opaque` marks the structural channel's hash-named features (`act:depth-2 IF#…`): they
score like any other feature and yield their place in the shared-vocabulary evidence to a
legible one — the same rule that keeps them from naming a concept.

**Disagreement is a finding, and the renderer says which way.** `ViewsDisagree` is
`|feature − shape| >= ViewDisagreeSpread` (0.5, equal to `relatedEnough` — one sibling-level
relatedness, the smallest gap that could change how the gate reads a pairing). Shape against
feature only: the corpus view is the taxonomy read through frequencies and sits between the two
by construction, so a max−min spread would dilute the question "does the tree agree with the
vocabularies". Feature above shape renders `taxonomy misses shared vocabulary`; shape above
feature renders `taxonomy asserts kinship the vocabularies lack`. `Result.Views` counts both over
the compared union and the markdown overview's channel-mix paragraph states them; measured on
the ladder (`TestViewsLadder`, `DOPPEL_BENCH_VIEWS=1`) the flag fires on 7.8% of moby's 38 942
compared pairs, 6.3% of prometheus's, 7.2% of hugo's, 3.3% of gin's, 3.0% of cobra's and 0% of
chi's and conc's — and the taxonomy-only direction dominates everywhere (moby 2 652 against 390,
cobra 41 against 1), because two seeds' children read 0.67 as siblings while sharing little
vocabulary. That is the inert-interior finding, surfaced per pair. The vocabulary-only direction
is rare but real: moby's 390 are pairs the tree scores 0.00 whose concepts are made of the same
things. The shape×feature quartile grid the ladder prints is what would move the constant; at
0.5 the flagged pairs are a minority on every rung and the flag says nothing on the two rungs
too small to have an interior.

**The blend was measured and the corpus view kept.** `comparator.Options{Exhibits: ViewBlend}`
(`NewWith`; `New` is `NewWith(scorer, DefaultOptions())`) is the seam: `BlendWeighted` over the
available views (feature only when measured — an unmeasured view is not a zero, and the weights
renormalise over what was), `BlendGeometric`, `BlendMax`; the zero value is the corpus view.
`ev.Exhibits` records what the slot actually read, so `SignalVector` reproduces `OverlapScore`
under every blend and `TestSelfWeight` still means what it meant. `TestViewsBlend` scores every
candidate — the (shape, corpus, feature) simplex in 0.1 steps, the geometric mean, the max —
against the cobra labels through `Run.RescoreWith(lc.onto, opt)`. **Every one is
admissible and none is distinguishable from the corpus view**: merge 5.3 (6/6, all in the top
50) under all 68, refactor 12.8 against 12.9, false-positive 50.5 against 51.0, no violations
anywhere, and the largest movement in the whole table is one pair by one rank
(`GetActiveHelpConfig ↔ getEnvConfig`, 52 → 53, or `validateRequiredFlagGroups ↔
validateOneRequiredFlagGroups`, 31 → 32). The selection rule — zero violations, merge mean not
worse, false-positive mean not lower, then best refactor mean, ties to the least departure from
the incumbent — picks the corpus view, and the half-point false-positive gain some feature-heavy
blends show is one pair moving one rank, which by this file's own standard is noise. So
`DefaultOptions()` is the corpus view and `Schema` 10 is a shape bump only. What would change
that is a second labeled corpus: the harness, the seam and the sweep variants (`Exhibits blend`
in `TestSweep`) are all in place, and adopting a blend is a one-line change whose measurement
already exists.

Direction never ranks, like containment. The view is language-neutral by construction — it
reads the lexicon's features, which every frontend produces — so a `lexfront` language gets it
on the same terms as Go.

### Roles

Fan-in counts resolved callers, fan-out counts **resolved internal callees** — stdlib and builtin
calls no longer inflate it. The pipeline classifies with `concepter.ClassifyRoleAt` against
per-corpus `RoleThresholds`: high on an axis means strictly above that axis's median resolved
degree, floored at 2, zero-degree units included in the median. On sparse graphs (most repos,
this one included) both thresholds sit at the floor and the adaptive branch is dormant — do not
simplify it away. `ClassifyRole` keeps the fixed threshold 2 for direct callers. The truth table
itself lives in `internal/ontology/roles.go`, so there is one definition to change when a fifth
role appears.

| | few callees (<2) | many callees (>=2) |
| --- | --- | --- |
| **few callers (<2)** | `leaf` | `orchestrator` |
| **many callers (>=2)** | `utility` | `passthrough` |

Roles decompose into two independent axes, `HighFanIn` and `HighFanOut`. The comparator scores two
roles as the Jaccard overlap of the axes on which **both** are high: `utility` vs `passthrough` is
`0.5` (both high fan-in), `orchestrator` vs `passthrough` is `0.5`, `leaf` vs `orchestrator` is
`0.0`. Agreement on a *low* axis deliberately scores nothing, which the caveat below explains.

Caveat: roles are now corpus-relative twice over — resolved degrees shift as code is added, and
the thresholds themselves follow the degree distribution — so a function's role (and the `SameRole`
merge signal) can move when unrelated code changes. That is what "high for this repo" means, and it
was chosen deliberately over a fixed absolute scale.

### The learned lexicon

`internal/lexicon` learns this corpus's concept vocabulary instead of asserting one. It is the
answer to the question the tagger could not scale to: fourteen hand-written rules over string
channels are fourteen guesses about how *some* codebase writes something, they do not port to a
repository that calls its database wrapper `store`, and they do not port to another language at
all.

**The rules survive as seeds.** `tagger.Tag` still runs and still matches the same AST evidence,
but its output is a founding *member set* — which functions to look at — not a label. What the
concept turns out to be is whatever those functions share that the rest of the corpus does not.

Stages, all deterministic counting:

1. **Features.** Per unit, a channel-prefixed set from material the frontend already produces:
   `sel:` selectors (nested tail included, so `c.httpClient.Do` gives `httpClient.Do`), `imp:`
   import paths, `id:` identifier stems split on camel/underscore boundaries, `lit:` the leading
   token of each string literal, `call:` resolved call tokens, `act:` the fingerprint's
   Weisfeiler-Lehman labels at h=2 on statement kinds, `flow:` binarized control-flow labels plus
   the go/select/chan flags.

   The `act:` channel read the multi-level pattern multiset's L2/L3/L4 renders when it was
   written; that multiset is gone, and WL h=2 is its closest analogue — the round at which a
   label folds in a statement node's grandchildren is the statement *with its structure*, which is
   what L2 carried. `actionKinds` (`lexicon/features.go`) is the one judgement in that file, and
   it is about shape only: statements, calls and assignments, never what a construct is *for*. h=2
   and not h≥2, because an h=3 label at a statement describes a region and its evidence is already
   implied by the h=2 labels beneath it — indexing both would double-count one piece of structure
   in a channel whose weights are lifts. A feature name is `depth-2 IF#<hex>`: the hash keys it,
   the description keeps it minimally legible if it ever surfaces through `Concept.Definition`.
   `act:` is not in `seedChannels` and not in `nameableChannels`, so it can neither found a
   concept nor name one — it only ever adds vocabulary to a concept someone else's evidence found.
2. **Information window.** Keep features with `df >= MinDF` (2 — one function can relate nothing)
   and `ln(N/df) >= MinIDF` (1.0 nat). The upper bound is derived, `cap = ⌊N·e^−MinIDF⌋`, for the
   reason `retriever.Options.MinIDF` documents: an absolute cap of 50 means 1.5 nats on cobra and 5
   on moby, and the same number should mean the same thing.
3. **Seeded expansion** (`expand.go`). For each seed, every surviving feature is scored by lift
   over the corpus base rate — `PMI(c,f) = ln( P(f | members) / P(f) )`, kept at `>= ln 2` with
   `count >= MinSupport` — and weighted `lift × idf`: distinctive *to the concept* and rare *in the
   corpus*. This is `culture/ecology.go`'s arithmetic generalized from tag~call to concept~feature.
   A seed whose members share nothing distinctive produces no concept, which is a finding rather
   than a failure.
4. **Emergence** (`emerge.go`). Features no seed claimed are clustered on their own co-occurrence:
   an edge at `PMI >= ln 2` with `count >= MinSupport`, then **maximal cliques**, then the same
   `fit` as a seed. This is the path that makes an unseeded corpus work at all.
5. **Membership.** `E(u,c) = Σ w(c,f)` over the features the unit carries, divided by the unit's
   own information `Σ ln(N/df)` over its surviving features: **coverage**, the fraction of what a
   function carries that the concept explains. Two corpus-derived quantities then do two different
   jobs — `Floor` (the founding coverage at `FloorQuantile`, 0.25) decides membership, `Scale` (the
   founding median coverage) sets what the confidence reads, `conf = C/(C+Scale)` — and a unit keeps
   its `MaxMemberships` (3) strongest. Saturating, not normalized: a concept's weights are
   `lift × idf` rather than `idf`, so coverage has no natural maximum either, and pretending it had
   one would make the number a rank in disguise.

Nine decisions here were **measured, not assumed**, and each was wrong the first time:

- **A fixed confidence cut cannot decide membership.** Confidence saturates around the median
  founding member, so `conf >= 0.5` means "at least the median founding member" and discards half
  of every concept's own seed set by construction. On doppel's own corpus it left 527 of 546
  functions with no concept at all. Hence the separate quantile floor.
- **A membership bar cannot be stated in raw evidence, and lowering the quantile is not the
  repair.** An unnormalized `Σ w(c,f)` scales with how many features a unit has, so an absolute
  floor is largely a floor on *size*: measured on doppel's own corpus the labelled units carried a
  median of 48 features and the unlabelled 21, and **451 of 866 functions were unlabelled** — of
  which 447 carried real evidence for some concept and simply could not reach its bar (best
  `evidence/Floor` p50 0.37, p90 0.87). The floors themselves ranged from 1.285 to 94.8 across
  concepts, because `fit` draws them from a founding set that is by construction the units carrying
  the clique — so one `FloorQuantile` is at once far too strict and far too loose, and dropping it
  is a cliff rather than a dial: at 0.15 the `caching`-seeded `ontology+fingerprint` concept
  swallowed 649 functions. Coverage removes the length term from both sides and takes this corpus to
  197 unlabelled. `TestMembershipIgnoresSize` is the regression as a test: a terse function
  carrying a concept's whole vocabulary and nothing else, against verbose founders. On cobra's
  labels the move is neutral where it matters and better where it does not: merge 5.3 → 5.3
  (6/6), refactor 12.8 → 12.8, false-positive separation **43.5 → 50.5**.

  It is also *cheaper*, which is not the direction more coverage suggests. The union grows — moby
  compares 40 225 pairs against 28 065, +43%, because the concept channel has more memberships to
  retrieve on — and the run still halves, moby 11.0s → 5.2s end to end. An evidence floor admitted
  a big function to a great many concepts at once, and the stages downstream of membership
  (culture's prototypes, the arena, the comparator's concept signals) pay per membership rather
  than per pair.
- **Coverage needs a per-unit bound, and the raw-evidence bar had been supplying one by
  accident.** Unbounded, coverage assigns hugo **7.4 concepts per function** and grows a
  1 268-member concept (22% of that corpus); moby reaches 4.8 per function, gin lets one concept
  claim 37%. `MaxMemberships` (3, the bounded-per-item idiom the retrieval channels use) is the
  bound. `TestLexiconMembershipLadder`/`Labels` in `internal/bench` (guard
  `DOPPEL_BENCH_LEXICON=1`) is the measurement: every K tried (2, 3, 4, 6) fixes the tail and
  **none moves a single labeled pair on cobra** — merge 5.3 (6/6), refactor 12.8, fp 50.5, no
  violations, identically — so the labels do not choose K and the corpus statistics do. At 3,
  hugo's largest concept is 4.5% and its assignments 2.4 per function.

  Two alternatives were measured on the same harness and **not adopted**. Requiring *both* the
  coverage floor and the old evidence floor doubles the unlabelled share everywhere (moby 9.4% →
  50.0%, cobra 21.9% → 49.1%) — it is strictly stricter than either, so it can only reintroduce the
  bias coverage removes. Admitting on *either* floor is the more tempting one, and it does buy
  coverage (moby 9.4% → 7.0%, hugo 6.3% → 4.8%, gin 15.3% → 9.9%): it costs 4 points of
  false-positive separation on the one labeled corpus (fp 50.5 → 46.5, merge and refactor
  unchanged), and two of the three hard assertions are on the false-positive side. Both seams were
  deleted rather than kept, since neither is an operating point anybody should reach for; the
  variants live in the bench test.

  The flip side is real and is the price: a function that does the concept **and** a great deal
  else now covers less of itself with it and can lose the membership, where the old bar would have
  admitted it for sheer bulk. That is the intended reading of "how much of this function is this
  concept", and it is the direction the labels prefer.
- **Drawing the bar from the corpus instead of the founders is the obvious repair, and it does not
  work.** The objection to `FloorQuantile` is real and worth stating: founding members are by
  construction the units that already carry the concept, so a quantile of *their* coverage asks the
  elite where the entry line is, and one quantile over each concept's own sample still leaves the
  floors spread **5-6x** from p10 to p90 across the ladder (moby 0.44 to 2.27). Deriving the bar
  from the population being judged is what `calibrate` does for a threshold.

  What the measurement found is that the *reached* population is the wrong reference, because it is
  dominated by units carrying a trace of the vocabulary. Any rank-based bar over it lands at 2-5%
  coverage and membership stops meaning anything: `FloorTouched` at every quantile tried takes moby
  and hugo to **0.0% unlabelled**, every function saturating `MaxMemberships`, mean confidence
  0.49 → 0.40, and the largest concept *growing* (cobra 19.3% → 33.5% of the corpus, chi 15.3% →
  23.5%). A knee — the largest relative drop in the curve — was tried first and is worse in the
  goal's own terms: it widens the spread to **700x**, because a curve with no cliff still has a
  largest step, and an 8% step between two groups of equally typical members reads as one.

  `FloorRelMax` is the one that works as intended. Anchored at a quarter of the concept's own
  best-covered unit it narrows the spread to **1.7-2.2x** — the only rule that moves the number the
  change exists to move — at neutral coverage (moby 9.4% → 8.8% unlabelled, assignments unchanged
  at 2.1/fn) and neutral labels (cobra merge 5.3 → 5.2, refactor 12.8 → 13.1, fp 50.5 → 51.0, no
  violations). **Not adopted**: it drops ~30% of the learned vocabulary on the large corpora (moby
  519 → 365 concepts, whose founders cannot clear a bar set by one dominant member) and grows the
  largest concept where the founding rule shrank it (moby 9.0% → 12.3%, hugo 4.5% → 7.9%). One
  labeled corpus cannot certify that trade, and a comparable floor is a *property* rather than a
  result — nothing downstream was shown to get better for having one. Same verdict shape as
  `MinIDF`: `FloorRule` stays an Options-only seam, default `FloorFounding`, and
  `TestLexiconMembershipLadder` re-runs the question. What would settle it is a second labeled
  corpus, and a reason to care about floor comparability that is not aesthetic.
- **Membership is a hard cut in a graded system, and softening it is nearly free — nearly.**
  A unit clearing no floor gets nothing, and that is 198 of doppel's 869 functions (moby 9.4%,
  cobra 21.9%) — not because no concept describes them but because none describes them *enough*.
  `Options.BackfillN` gives such a unit its best N concepts anyway, at the confidence it earned.

  The premise it rests on — "a low-confidence membership is cheap, a missing one is invisible" — is
  true only of the consumers that *weight* a membership. **Five read it as a bare boolean**: the
  retrieval channel's postings (and so the df its idiom cap is stated in), the merge-signal gate,
  culture's PMI ecology and prototypes, the arena's candidate set, and the report's practice
  section. `parser.Concept.BelowFloor` marks a backfilled membership and `parser.ConceptIDs` drops
  it, which handles four of the five in one edit; the retriever needed its own skip, because it
  reads `Unit.Concepts` directly and never goes through that projection — **measured, and the first
  version of this was wrong about it**: marked and visible scored identically until the postings
  learned to skip.

  Marked, it does what it promises. On this repo, unlabelled **198 → 4** (the four touch no concept
  vocabulary at all, so there is nothing to backfill from) with `Culture:` and `Ecosystems:`
  **byte-identical** — 95 concepts modeled, 309 associations, 51 realizations, 459/418 dominance and
  coalition, all unchanged — and cobra's candidate union moving 1419 → 1420. Visible, the same
  coverage costs culture (309 → 326 associations, 95 → 98 concepts modeled) and shifts the arena
  hard (459 → 592 dominance, 418 → 285 coalition), which is the whole argument for the mark.

  **Not adopted**, and the reason is the one path a mark cannot close: `SetRelatednessW` is weighted,
  so a backfilled membership still moves `PatternRelatedness`, `OverlapScore` and therefore the
  ranking key — and on cobra it costs refactor 12.8 → 13.8 and false-positive separation 50.5 → 46.5
  (merge 5.3 → 5.2, no violations), with 8 gate flips on and 4 off across 1419 pairs. Both label
  means move the wrong way and do so consistently across N=1 and N=2, which is not the shape of
  noise even at this sample size. `BackfillAlways` buys nothing over `BackfillN` — the same coverage
  at 2.5 assignments per function instead of 2.2 and three times the gate flips — so it is a seam
  and not a candidate.

  This is the closest of the three membership proposals to adoptable: the structural cost really is
  about zero, and what would settle it is a second labeled corpus showing the ranking move is noise.
- **The feature co-occurrence graph is not sparse.** Features co-occur far more freely than
  functions resemble each other, so the unbounded graph is one blob: it tripped `MaxComponent` and
  produced one emergent concept, and none at all with no seeds. Each feature keeps its `EdgeK` (8)
  strongest associations — the bounded per-item top-K idiom the retrieval channels already use.
- **Components are the wrong enumeration unit, even sparsified.** A top-K graph's giant component
  is most of the vocabulary. Enumeration runs over **one feature's neighbourhood** instead, at most
  `EdgeK+1` vertices, so it is bounded by construction rather than by a budget. Every maximal
  clique containing a feature lies inside its neighbourhood — an extending vertex would have to be
  adjacent to it — so these are globally maximal, and each is rediscovered once per member: the
  **lowest-indexed member owns it**, or a clique of seven becomes seven identical concepts.
- **Not every feature may found a concept.** Seeding is restricted to `seedChannels`
  (`sel`/`call`/`imp`) — what the code *does*. Every channel still contributes to a concept's
  vocabulary once its members are known, but without this restriction doppel's own corpus produced
  concepts founded on the stem `and` and the literal `%d`: groups of functions that genuinely
  co-occur those tokens and mean nothing. That one restriction took 245 emergent concepts to 55.
- **`MinCliqueSize` is 2, not 3.** "A pair is not a practice" sounds safer and is wrong: the
  practices worth finding are overwhelmingly pairs of calls — Get/Decode, Marshal/Unmarshal,
  Open/Close — and at three a store wrapper reached through exactly two calls is invisible. The
  strictness is elsewhere: an edge needs `MinSupport` co-occurrences at `MinLift` nats, and a
  founding member must carry two of the clique's features, which for a pair means both.

**Naming.** A concept's ID is its top-weight features, short form, joined by `+`:
`sql.Open+QueryRow`, `json.Marshal+Unmarshal`, `store.Get+store.Decode`. Ordering is **channel
priority before weight** — a concept's heaviest feature is often an identifier stem, and naming by
raw weight produced `ref+decode` for a concept whose evidence is `store.Get`/`store.Decode`: a name
a reader cannot look up. Widening stops at `maxNameParts` (3) and falls back to a `~2` suffix. The
seed's name is kept as `Seed` and rendered as provenance, **never as the identity** — after
expansion the concept is its learned vocabulary, and a corpus where a rule fired on three unrelated
things does not get to inherit the rule's claim.

Overlapping cliques are the norm (one function does several things), so `MaxOverlap` (founding-member
Jaccard 0.6) collapses concepts that are the same group of functions said twice; earlier-kept wins,
and the iteration order is fixed, so which survives is deterministic.

There are **no flags**. Every knob is on `lexicon.Options`, like `culture`'s and `retriever`'s, and
`cmd` passes `DefaultOptions()`. A learned vocabulary is not an operating point a user tunes; it is
what the corpus says.

### Seeds

The seed table is `internal/tagger`, unchanged as a matcher and re-documented as what it now is.
Exactly 14, emitted in declaration order: `retry`, `http_call`, `db_access`, `validation`, `mapping`,
`transaction`, `caching`, `concurrency`, `error_wrapping`, then the five added with ontology 1.1.0 —
`grpc_call`, `circuit_breaker`, `serialization`, `file_io`, `logging` — appended after the original
nine so every pre-existing seed keeps its emission position. The rules name `ontology` concept terms
rather than bare strings, so a rule pointing at a concept that does not exist stops compiling, and
`tagger_test` enforces the other direction: every concrete concept in the authored taxonomy has
exactly one rule. `tagger.Concepts()` exposes the full list, which is what makes "this corpus has no
HTTP practice" reportable — see *Absence* below.

Rules match **AST evidence** (`parser.TagSignals`), never raw source text, and each channel has its
own semantics: selectors exact (`http.Get`, `sync.Map`), methods exact on the method or bare-call
name, receivers exact on the receiver identifier (`tx.Commit` fires, `mtx.Lock` does not), imports
and string-literal contents and identifier names by substring, plus node-kind flags
(go/select/chan) for `concurrency`. Consequences worth knowing — all of them now bear on *which
functions a search starts from*, not on what anything is called:

- A comment saying `COMMIT` or `DELETE` no longer seeds anything — comments are not evidence.
- `error_wrapping` is deliberately tight: a `%w` verb anywhere in a format string (the old rule
  only matched `%w"`) or a pkg/errors wrap helper. Bare `fmt.Errorf` and `errors.As`/`errors.Is`
  no longer fire it.
- `retry` and `circuit_breaker` are the two seeds with no structural handle — their evidence is
  lexical, in identifier names (`circuit_breaker` also matches a `gobreaker` import).
- String literals are still evidence, so a test whose fixture strings contain `%w` or `SELECT `
  seeds those searches. A function carrying SQL strings is db-flavored even when it is a test.
- `json.Marshal`/`json.Unmarshal` moved from `mapping` to `serialization` when that leaf arrived.
  `mapping` is purely the conversion vocabulary (`transform`, `convert`, `ToDTO`, …).
- `serialization`, `file_io` and `logging` are selector/method/receiver evidence only — an
  `encoding/json` or `os` import is file-level and near-universal, and an import-substring `"log"`
  would match `dialog` and half the module paths on earth.
- The pre-Go-only polyglot keywords (`axios`, `urllib`, `Promise.`, `await `) are gone.

### Absence

A learned concept can never be absent — it exists *because* functions carry it — so "does this
codebase already do X" has to be answered against the one fixed list left: the seeds. `Model.
GrownSeeds()` reports which seeds produced a concept, `cmd.unusedSeeds` subtracts them from
`tagger.Concepts()`, and the remainder travels in `Result.UnusedSeeds`, `snapshot.UnusedSeeds`,
the report overview and the session-start digest.

The predecessor compared a run's tags against `ontology.Default()`'s fourteen leaves. Those leaves
are seeds now and never appear in a derived vocabulary, so that comparison would have reported all
fourteen absent on every corpus — confidently, and always wrongly.

### The ontology

`internal/ontology` is the vocabulary the comparator reasons over, and the reason two functions
doing related kinds of work no longer score the same as two with nothing in common.

**The interior is authored; the leaves are learned.** `concepts.go` still declares the tree below,
but its fourteen concrete leaves are now the *seed* vocabulary. Every run replaces them with what
`internal/lexicon` found — `ontology.DerivedConceptTerms` builds the table and
`ontology.WithConcepts` assembles the run's vocabulary, carrying entity, relation and role terms
over untouched. A seeded concept hangs under its seed leaf's **parent** (a concept grown from
`db_access` is a kind of `data_store_access`, whatever this corpus turned out to mean by it); an
emergent one hangs under the parent of the seeded concept it shares the most vocabulary with, or
under the concept root when it resembles none. `Ontology` was already constructible — `New(tables
…)` predates this and `Default()` is just `New(entity, relation, concept, role)` — so nothing new
was needed to make the vocabulary per-corpus.

The abstract interior is the part that was never a claim about a codebase, and it is what
Wu–Palmer depth, Lin similarity and the concept channel's ancestor postings all read:

```
concept → io_operation → remote_io → http_call, grpc_call
                       → data_store_access → db_access, caching, transaction
                       → file_io, logging
        → data_transformation → mapping, validation, serialization
        → control_flow → concurrency, fault_tolerance → retry, circuit_breaker
        → error_handling → error_wrapping
```

Relatedness is Wu–Palmer, `2·depth(LCA) / (depth(a) + depth(b))`: identical `1.00`, siblings under
`data_store_access` `0.67`, cousins under `io_operation` `0.33`, different branches `0.00`. Sets of
tags are matched pairwise by a **global-descending greedy** — every candidate pairing sorted by score
and then by term name, consumed in that order. Walking one side greedily instead would let a merely
related tag consume an exact match and score *below* plain exact matching, which would let a pair
lose merge-worthiness purely by gaining a hierarchy. The tie-break on term name is equally
load-bearing: cross-branch pairings all score exactly `0.0`, so ties are the common case, and without
a total order the evidence lines would vary between runs.

Two empty tag sets score `0.0`, while two `leaf` roles score `1.0`. The opposite conventions are
deliberate — carrying no tags is not agreement, whereas two leaves are the same role — so the two
Jaccard-shaped functions must not be merged into one helper.

`ontology.Validate()` checks eight of the nine axioms and is exercised both by tests and by `doppel ontology`.
Axiom 8, the tagger/ontology correspondence, lives in `internal/tagger` instead: the check needs the
rule table, and importing `tagger` from `ontology` would be a cycle.

**Axiom 1 exempts concrete concept leaves from snake_case**, and the exemption is the point rather
than a loophole. Learned leaves are named after the evidence that produced them
(`sql.Open+QueryRow`), so a spelling convention meant to keep a hand-written vocabulary tidy would
only force those names to be mangled into something a reader cannot match against the code.
Everything still authored by hand — every abstract term, and every entity, relation and role —
keeps the rule. `doppel ontology` prints the *seed* vocabulary and says so: the leaves it shows are
not what any run reasons over.

`Ontology.LCA` walks the deeper term up to the shallower and then both together, using the depth
table and parent pointers. The chain-and-set form it replaced allocated a map per call, which was
fine for fourteen tags and became a quarter of a run once a unit carries a dozen learned concepts.

### Corpus-weighted relatedness

`ontology.NewCorpusICMass` turns this run's **summed membership confidence** per concept into
information content — `IC(c) = ln(1/P(c))`, add-one smoothed, ancestors accumulating their leaves —
and `ontology.NewScorer` wraps the ontology with it. `NewCorpusIC` remains as the integer-count
form and delegates. Mass rather than a member count because membership is graded: a concept twenty
functions carry firmly is more of the corpus than one twenty functions barely carry. Accumulation
is floating point now, so it runs in declaration order and never over a map. `cmd/pipeline.go`
builds the scorer and hands it to `comparator.New`; the free `comparator.Compare` stays
corpus-independent (nil IC delegates literally to the Wu–Palmer methods) and is what the regression
tests pin.

With IC loaded, term relatedness is **Lin** (`2·IC(LCS)/(IC(a)+IC(b))`) and set relatedness is
information-weighted: a matched pair contributes `IC(LCS)` exactly (Lin's denominator cancels the
pair weight), so the score is the fraction of the larger side's information that is shared. The
matcher is the same greedy **sorted by contribution, not similarity** — under IC a pair can be more
similar yet share less information, and contribution order is what stays optimal (verified against
a brute-force oracle in `oracle_test.go`/`scorer_test.go`, exhaustively).

**Confidence rides on top of IC, and only on the score.** `SetRelatednessW` and
`SharedInformationW` take `[]ontology.WeightedTerm`: a matched pair contributes
`min(conf_a, conf_b)·IC(LCS)`, and each side's total is `Σ conf·IC`. `min` because sharing is
bounded by the weaker claim — a concept one side barely carries cannot be strong shared evidence
however sure the other side is. The **matching itself stays unweighted**: it is the same
contribution-ordered greedy over the same term IDs, and confidence only rescales the pairs it
chose. That is not a shortcut. The greedy's optimality rests on IC decomposing laminarly over the
tree, an argument confidences break — a down-weighted exact match can be worth less than two
related pairs, the classic case where greedy matching is not optimal — so keeping the *choice* of
pairs weight-free preserves exactly the property the exhaustive oracle test verifies.

Two invariants worth knowing:

- **The merge-signal gate never sees IC, and now never sees confidence either.** `countSignals`
  reads `PatternSignalBest`, a taxonomy-only Wu–Palmer best match over bare concept IDs. Under Lin,
  sibling/cousin similarities move with concept frequencies elsewhere in the tree; membership
  confidence is corpus-relative twice over (the learned vocabulary and the evidence scale both move
  with the corpus); a pair's `MergeWorthy` must not flip because unrelated code shifted either.
  (The `OverlapScore >= 0.4` half of the verdict does include the weighted score, so `MergeWorthy`
  is not fully corpus-independent — the signal count and the shape floor are.)
- **Singleton sets cannot be discounted.** `{error_wrapping}` vs `{error_wrapping}` is still 1.0 —
  the shared information and the total information are the same quantity. The discount only
  manifests in sets of ≥ 2 tags. Fixing it would mean IC-scaling the `exhibits` relation weight,
  which breaks axiom 7; documented instead.

## Families

`internal/family` answers the census question the pair list cannot: how many near-duplicate
*groups* this corpus has. It generalizes nothing. Almost everything upstream of the report is
already n-ary — tag frequencies, IC, culture, role thresholds, and the retrieval channels, whose
posting lists are sets of arbitrary size — and the two stages that are genuinely pairwise (the
12-signal comparison, the report) are pairwise because Jaccard, cosine and nearest-shared-ancestor
have no canonical k-ary extension, not for a representational reason. So families keep pairwise
scoring, whose quadratic cost is already paid, and cluster afterward on the surviving pair graph.

Two constraints shape the whole design:

- **Non-transitivity.** A≈B at 0.7 and B≈C at 0.7 says nothing about A≈C. Single-linkage or
  connected-component clustering chains through those links until a "family" spans functions with
  nothing in common — the classic staircase failure in clone detection. A family here is a
  **maximal clique**, so every member is similar to every other member and the report can state a
  guarantee (`every pair >= 0.72 code-shape`) that a reader falsifies by opening two files.
- **Retrieval gaps.** Each function keeps a bounded top-K per channel, so an edge may be missing
  because it fell out of a budget rather than because the two functions are unalike. Enumerating on
  the retrieved graph alone would split real families. `completeComponent` therefore scores every
  unpaired member of a component directly with `fingerprint.Similarity` before enumeration —
  fingerprints are built during parsing, so this is arithmetic over sorted slices, not re-parsing.
  It is not cosmetic: on this repo it supplies 3 of the 21 edges in the 7-member `sorted*Keys`
  family, and on prometheus 6.5k edges overall.

Stages, in `Build`: adjacency over unit indices from pairs with `Score >= Min` → connected
components → per-component edge completion → Bron–Kerbosch with pivoting over a degeneracy
ordering → keep cliques of `>= MinSize` (3; a 2-clique is a pair) → order by size desc, `MinEdge`
desc, `MeanEdge` desc, members asc. Determinism is by construction: candidate sets are
ascending-index slices, the degeneracy order and the pivot both tie-break on lowest index, and no
map iteration decides anything.

Two guards, both reported and never silent: `MaxComponent` (128 — measured, the value at which
neither moby nor prometheus skips anything, for ~0.5s) and `MaxSearch` (200k recursive calls, for a
component small enough to complete but pathologically dense). A tripped guard records the component
size in `Stats.Skipped` and emits **no** families for it, rather than presenting a partial
enumeration as the answer.

**The census ranks by evidence, not size.** `Family.Evidence` sums `Retrieval.Total` over the
clique edges retrieval proposed (completed edges contribute zero — an edge retrieval never found
informative enough to propose adds shape to the guarantee but no energy to the rank), and
`sortFamilies` orders by it first. Ranked by member count, every large corpus led with its biggest
*idiom* family — moby's was 44 mutex-guarded getters, mostly stitched by completion. Under
evidence the family section and the pair list rank in the same currency and tell one story.

**Where it runs is load-bearing.** The family stage lives in the `cmd` command functions, never in
`finishAnalyze`: `cmd/hook.go` calls `analyze()` directly and snapshots `res.Pairs`, so a stage
inside the pipeline would change every baseline and delta. It reads `res.Pairs` — the full
comparator-scored, struct-min-filtered set — never the ranked slice, because `--max-per-func` is a
report-time device applied *after* scoring and a family of seven rests on 21 edges the pair list
would never show. `analyze` renders `--families N` (default 5) of them after the pair report;
`doppel families` is the census, with no presentation cutoff and its own `--format json` payload.

Families are deliberately **not** in `snapshot`: only what a consumer reads is stored, and the Stop
hook rewrites that file every turn. `analyze --format json` remains the snapshot exactly as before.

## Pair kinds

`internal/analyzer/kind.go` labels what a pair *is* when a naming rule can say so, because two
classes of finding crowded every wide corpus without the report being able to explain them. A
kind annotates: it never filters and never enters ranking — the same contract as culture,
habitat and profile notes. No kind, no line. **One exception, and only in what an agent is told:**
the kind name rides in `snapshot.Pair.Kind` (schema 14), the hook digests print it on each pair
line, and the three agent-facing digests — the Stop hook's `Notable`, the pre-tool advisory and
the user-prompt scope — leave out a pair whose kind `analyzer.NotAMerge` (mirror operations, thin
wrappers, different calls: the dashboard's default-hidden set). The field report on a month of
sessions found agents sent back to pairs whose consolidation had already happened —
`deltaPathFor`/`reviewPathFor`, folded onto `swapSuffix`, still listed at code-shape 1.00 — and
"different purpose" was the commonest reason agents gave for declining a note. The user's own
digest keeps every pair, kind attached, because it costs no turn.

**The text and markdown pair lists make the same cut by default**, as the dashboard's headline view
always has. `analyze --non-merges include|exclude|only` (config key `non-merges`, default
`exclude`; `cmd/nonmerges.go`) leaves the three `NotAMerge` kinds out of the list and says so in one
sentence above it: how many pairs the list would otherwise have held, by kind, and how many rank
below it (`reporter.NotListed`). `include` is the list as it was, and `only` is the complement, for
reading what the default hides. Four rules hold it:

- **It is cut before the cap walk** (`cutList`, then `SortForReport` over what is left), so a pair
  nobody is shown uses up no `--max-per-func` quota and no `--top` slot.
  `TestCutListComesBeforeTheCap` pins it.
- **Still never a rank.** No key reads a kind. The pair was retrieved, compared and ranked like any
  other, and the uncut ranking is what `--format json` prints and what the dashboard draws, under
  every mode (`TestAnalyzeListLeavesOutNonMerges`). A snapshot consumer filters on `Pair.Kind`.
- **Presentation, so not in `Params`**, like `--top` and `--families`. It cannot invalidate a
  baseline, and hooks never see it.
- **The decisions log follows the report.** A pair the list leaves out is logged with fate
  `not-listed`, and the ranks are the report's own (`TestDecisionsFollowTheListCut`).

Measured on the ladder and this tree: the default removes 0 to 3 pairs from each top 20 (this
tree's two `identity` mirrors and a thin wrapper; cobra's three template setters; moby's two
`networkdb` mirrors; hugo and prometheus none), and `--non-merges include` reproduces the previous
report line for line. On the two label sets available it hides 8 of this tree's 29 resolvable
labelled false positives and no labelled merge or refactor here or on cobra. A kind's rule reads
names and call lists and can be wrong, so the sentence above the list is not optional.

- **`interface implementations`** — both sides are methods with the same bare method name
  (`parser.MethodName`), the same `Signature` text, on different types (receiver names differ, or
  the same receiver name in different packages — moby's `ipvlan` and `macvlan` each implement
  `Join` on their own `*driver`; pointer and value receivers normalize to one name and never pass).
  Proving interface satisfaction needs `go/types`; this is the honest middle ground, and the label
  states the package relation (`in package x`, `sibling packages x and y`, `packages x and y`)
  because the same method across unrelated packages is the weaker claim.
- **`diverged copy`** — code-shape `>= ForkShapeFloor` (0.60, pinned equal to the family edge
  cut), same or sibling package, and names that agree once version markers are stripped:
  `evalCallOld`/`evalCall`, `scrapeLoopAppenderV2.append`/`scrapeLoopAppender.append`. Methods
  fork on either axis — same method on stem-sharing receivers, or stem-sharing methods on one
  receiver. The stem rule (`stem.go`) strips, to a fixed point, a trailing `_`, a trailing bare
  digit run, a trailing `v2`/`V3`, and the markers `Original Deprecated Legacy Orig Copy Old New`
  as suffix or prefix — with three guards that keep the near-misses apart: both names ending in
  *differing* bare digit runs are a numbered series, never a fork (`sha256`/`sha512`); a marker
  strips only at a token boundary (`evalCallOld` and `foo_old` yes, `Threshold` and `Newton` no);
  every strip must leave `>= 3` characters (`GoOld`/`Go` is nothing). `decodeToml`/`decodeYAML` and
  `loadWAL`/`loadWBL` have no marker and stay merge candidates.

Precedence: fork first. The v1/v2 appenders satisfy both rules, and the fork is the claim a reader
acts on. `ClassifyFamily` applies the same rules to every member pair of a family — one shared stem,
or one method and signature on pairwise-distinct types — and the census renders it as a suffix on
the F-line, in the markdown heading, and as `kind`/`kindLabel` in `doppel families --format json`
(families are not in the snapshot, so the JSON is their machine-readable home). On the ladder the
rules land where intended: hugo's `evalCall`/`evalField` pairs read `diverged copy`, conc's pool
`WithContext`/`Wait`, gin's `Render`, chi's `Flush` and moby's 11-member `UnmarshalJSON` family read
`interface implementations`.

**Three more kinds read what a naming rule alone cannot** (`internal/analyzer/lenskind.go`), each the
production form of a signal `TestKindLenses` measured, and each tried after the two above, in this
order:

- **`mirror operations`** — two methods on one receiver, or two plain functions, in one package
  whose names differ in exactly one word, and that word is an opposite (`EncodeBytes`/`DecodeBytes`,
  `Get`/`Delete`, `SuperClassesOf`/`SubClassesOf`). One idea run in opposite directions: a reason to keep two
  functions, not to merge them. The opposite-word table is fixed, and a word must be whole —
  `Get`/`GetRange` is not a mirror. It also carries **lifecycle verbs**, an operation and the
  one that undoes it (`CreateEndpoint`/`DeleteEndpoint`, `Mount`/`Unmount`, `Join`/`Leave`,
  `Commit`/`Rollback`, `IsAncestor`/`IsDescendant`), added because the history labels found
  those pairs co-changing with the table unable to name them. Only true inverses: `Create`/
  `Update` and `Restart`/`Stop` are one resource's verbs and stay out. Measured over the
  ladder's compared pairs: mirror firings moby 71 → 187, prometheus 42 → 53, hugo 43 → 48,
  the four small rungs unchanged; every new firing sampled is a real inverse pair, none of
  cobra's 17 hand labels is touched, and 13 history-labelled pairs (moby 12, hugo 1) are newly
  named — 10 coupled, 3 refactor. Like every kind it annotates and never ranks.
  `Old`/`New` are both fork markers and a pair of opposites, so the fork rule **yields when the
  two names are opposites** (`oldMember`/`newMember`) and the mirror rule names them — doppel
  read its own identity matcher's old-side/new-side helpers as a diverged copy until then. A name
  that *adds* the word (`evalCallOld`/`evalCall`) is still a fork; `isUnchanged`/`isUnchangedNew`
  is therefore still labelled one, because lexically it cannot be told apart from that case.

  **Plain functions were added later, and checked differently.** The rule fired only for methods,
  so `encodeHeader` beside `decodeHeader` got no kind: the fork rule already yielded and nothing
  else named them. A method beside a function, and methods on two receivers, are still never a
  mirror. Over the ladder and this tree the wider rule newly names 63 compared pairs (moby 36,
  prometheus 14, hugo 9, gin 2, conc 1, doppel 1), none of them hand-labelled, so they were read
  one by one. 50 are an operation beside its inverse or the two ends of one axis
  (`ulimitsFromGRPC`/`ulimitsToGRPC`, `Enable`/`Disable`, `funcMinOverTime`/`funcMaxOverTime`). 13
  are one verb over two things with opposite names (`NewGetRoute`/`NewDeleteRoute`,
  `NewReadClient`/`NewWriteClient`), which the word table cannot tell from a direction; one of
  them, prometheus's `DecodeReadRequest ↔ DecodeWriteRequest`, reads as a refactor a reviewer might
  want. 7 of the 63 were `thin wrappers` before and 14 `different calls`; 42 had no kind. No score,
  rank or pair set moved.
- **`thin wrappers`** — both bodies at most `ThinNodes` (30) nodes, both call at least one shared
  resolved helper, and their vocab-lens bags (the canonical tree with names and literal values
  kept, `BuildThinVocab`) overlap below `ThinVocabCeiling` (0.8, uniform weights). The
  consolidation has already happened; what is left is the call site. The vocab guard is what spares
  a real clone, which reads 1.00 there. `BuildThinVocab` reads `CodeUnit.Canonical`, so `analyze`
  builds it beside `LabelKinds` before the trees are released, and only for bodies small enough to
  qualify.

  **The guard spares little, and one-line wrappers never.** One differing literal or name, on a
  leaf at least three levels down (where a call's arguments sit), changes 10 of a body's 4·n vocab
  labels: the leaf at every round and one more ancestor per round. So the Jaccard is
  (4n−10)/(4n+10). That is 0.57 for a 9-node `return s.helper(ctx, text, "alert")`, and it first
  reaches 0.8 at 23 nodes. Two differences never reach it under `ThinNodes`. A real Stop note once
  listed two such 9-node wrappers as a new merge-worthy pair at code-shape 1.00, a week after they
  had been consolidated. The guard was not the cause. The binary predated the snapshot `Kind` field
  (schema 12), so `Notable` had no kind to read. The current build labels that pair `thin
  wrappers` on the same tree. The pair read as *new* at all because the session had cherry-picked
  the consolidating commits, and `baseMoved` did not yet read author dates, so it took them for
  the session's own (see the hook contract).
  `TestStopHookLeavesOutConsolidatedWrappers` pins the case through the hooks. It fails, with the
  real note's lines, when the ceiling drops to 0.5.
- **`different calls`** — distinct-callee Jaccard below `CallOverlapFloor` (0.25): a shared shape
  whose work is elsewhere. Two bodies that call nothing are not labelled.

Measured on the four self-review label sets: the three together label 62 of 168 false positives
(16 of 25 mirrors, 31 of 44 accessor families, 6 of 20 wrappers, 6 of 20 vocabulary pairs) and one
of 68 true matches — gowl's `labelAxiom`/`commentAxiom`, a merge the rule calls thin wrappers because
that is literally what the two bodies are. On cobra they label none of the 17 labelled pairs. The
naming kinds carry the same kind of miss: `interface implementations` lands on one merge and one
refactor in the same labels. As a ranking discount the same rules failed the held-out check (see
`TestKindLenses`), which is why they are kinds: a label a reader can overrule, never a rank.
`ClassifyFamily` does not apply them.

**`subsystem copies` reads the call graph rather than the bodies** (`internal/analyzer/subsystem.go`),
and sits between the naming kinds and the lens kinds: a claim about how the corpus *uses* two
functions outranks a shape-level reading like `different calls`. Two plain functions at code-shape
`>= ForkShapeFloor` (the calibrated value under `--calibrate`), in different packages, both called,
whose callers' packages are **disjoint**, where at least one side is already called from outside
its own package and neither calls the other. That is a local copy beside a helper the rest of the
corpus already uses — the drift a merge verdict cannot see, because shared callers and a shared
package are exactly what such a pair lacks. `PairContext` carries the callers and caller packages
for it, from the `ConceptDoc`s.

Each condition was measured in `TestCalleeDrift` and each removes a class that is not this
finding. **Both sides private to their own package** is each package keeping its own helper —
ipvlan beside macvlan, one discovery plugin beside the next — which is a parallel implementation
whose locality a merge would break: the unrestricted rule's largest class (moby 76 of 144,
prometheus 113 of 134). **Methods** are bound to their types; two one-line setters on unrelated
types read alike at 0.85 and are not one helper said twice. Restricted, the kind fires on moby 26,
prometheus 5, hugo 18 and doppel 9 compared pairs, and none on gin, cobra, chi or conc — so no
committed example and no cobra label moves. On doppel all nine are local copies of a shared helper
(four `qualifiedName`s beside `concepter.QualifiedName`, `calibrate.Quantile` beside
`lexicon.upperQuantile`), and on hugo `helpers.IsWhitespace` beside `parse.isSpace`. What remains
wrong is moby's functional-option constructors (`client.WithHTTPHeaders` against
`osl.WithIsBridge`), an idiom shape no call-graph rule separates, and **declared layering, which
doppel cannot read**: `dashboard.WriteTimelineJSON` beside `reporter.encodeJSON` is flagged though
`dashboard` is forbidden to import anything in the module. Like every kind it annotates and never
ranks.

## The decisions log

`doppel analyze --decisions <file.json>` (config key `decisions`) writes one record per pair
retrieval proposed, saying what the pipeline did with it and why — the input a golden review
needs, since the report answers "why is this here" only for the pairs it shows and never says
why a pair is *not* there. It exists for labelling and changes nothing measured.

Each record carries a **fate** — `reported` (with its rank), `capped` (with `cappedBy`, the
function whose `--max-per-func` quota was full), `below-top`, `not-listed` (left out of the list
by `--non-merges`; the mode is in `operatingPoint.nonMerges`), `below-struct-min`,
`cross-build-unit` (test against production, or two languages) or `cross-build-target` — and the
merge verdict gate by gate, as `passed` and `blocked` sentences from `comparator.Verdict`: the
overlap floor, the merge-signal count naming which of the five signals counted, and the
code-shape floor. `blocked` is empty exactly when `mergeWorthy` is true. Beside them: the pair
kind, code-shape, overlap, containment, named-shape, trophic, retrieval mass, the rank key, the channels, the
evidence reasons and the explain sentence. Sides are `a`/`aFile` and `b`/`bFile` — qualified
name and root-relative slash path, exactly the labels format — so a record becomes a label by
adding `class` and `note`. Compared pairs come in report order (`position`), then the struct-min
drops by rank key, then the build-unit drops; every count is in `counts`.

Three rules hold it to the rest of the tool:

- **One walk, not a mirror of it.** `analyzer.Place` and `SortForReportBy` share `walkCap`, so
  the log cannot disagree with the report about which pair a cap suppressed;
  `TestPlaceAgreesWithSortForReport` pins it. `comparator.Verdict` and `countSignals` read one
  signal table, `mergeSignals`, so the named signals are the counted ones.
- **The dropped pairs cost nothing unless asked for.** `Params.KeepDropped` (set only by
  `--decisions`) is what makes `finishAnalyze` keep them in `Result.Dropped`, and annotate the
  struct-min drops with kind and explain like survivors. It is not in `snapshot.Params`, like
  `Debug`. `TestDecisionsCoverEveryRetrievedPair` checks the run's pairs are unchanged with it on
  and that the log holds every pair of the retrieval union exactly once.
- **Not a hook surface.** Only `analyze` writes it. A hook run never sets `KeepDropped`.

What it cannot record is a pair retrieval never proposed: the union is the log's whole
population, and a missing pair still reads as the bench's `not_retrieved`.

## Pair explanations

`analyzer.Explain` puts one sentence on **every** reported pair, saying what canonicalization did
for it and what it left behind. It is the only place canon's work is legible: a pair scores 1.00
and the number alone cannot say whether the two bodies were identical or merely converged after a
rename and an operand swap.

```
explain: identical after rename, commutative-reorder
explain: differs by one extra defer, two extra if
```

Two tiers, decided on **WL bag equality**. Equal bags means the canonical trees agree, and the
sentence names the union of `CodeUnit.CanonRules` from both sides — "fired on either side" — in
canon's declaration order, under reader-facing names (`alpha-rename`→rename,
`unwrap-block`→block-unwrap, `negated-if`→negation-flip, `guard-return`→guard-form,
`tail-guard`→tail-guard-form, `incdec`→increment-form, `commutative-sort`→commutative-reorder). That is how "a rule whose
reversal would lower the score" is implemented: **asserted, not measured** — literally reversing a
rule would mean re-canonicalizing under a modified rule set and re-scoring, per rule, per pair.
Two known overstatements, both documented at the function and neither able to move a number: bag
equality is a proxy for tree equality (hash collisions, and WL's own indistinguishability limit),
and a rule that fired on one side into what would have been a no-op on the other still gets
credit, because `canon.Canonicalize` does not keep the per-rule before/after trees that would tell
them apart.

Unequal bags render the **residual**, and the h-split there is load-bearing.
`fingerprint.LowLabels` (in `wlexplain.go`, a new file — it calls `wlLabel0`/`wlHash` rather than
re-implementing them) re-derives the h≤1 labels of a canonical tree *with* the node kind each was
computed at, kind names taken from go/ast's own type names by reflection so no parallel switch can
drift from the node set. Counting is over **h=0 only** — a node's kind and nothing else, so the
multiset difference is literally "one more defer". h=1 labels fold in a node's immediate children
and therefore change for every *ancestor* of a changed node too; counting them would report one
added defer as "one extra defer, one extra for, one extra block". They are used only to split the
no-count case in two: same kinds arranged differently *locally*, or beyond what shallow labels can
name. Kinds sort statements first, then expressions, then scaffolding (blocks, bare identifiers,
and the `ExprStmt`/`DeclStmt` wrappers, which always accompany what they wrap), capped at three
plus a count — an explanation is a sentence, not a dump. Sides are not named: the difference is
symmetric.

**The naming table is built once per corpus, and it used to be built once per pair.**
`labelKinds` carried a written argument for the per-pair form — a shared table would be "a second
index over every label in the corpus, kept alive for a sentence printed on a few dozen pairs" —
and the premise was measured and is false. The pipeline annotates *every surviving pair*, 18 461
of them on moby, so the per-pair table re-walked one unit's canonical tree once for every pair
that unit appeared in: 36 922 walks over at most 7 658 distinct trees, which made `Explain` the
single largest allocator in the tool at **797MB, 21% of a run**. `analyzer.BuildLabelKinds(units,
idx)` is the rejected alternative, adopted on that measurement; `ExplainWith(a, b, table)` is the
seam and `Explain(a, b)` is `ExplainWith(a, b, nil)`, which builds the per-pair table exactly as
before — the free function and every test are untouched.

The widening cannot change a sentence. `wlHash` takes the round as an input, so an h>=2 label in a
bag can only match an h<=1 label from an unrelated unit by 64-bit hash collision — the caveat
Explain's bag-equality tier already carries. What does move is the tie-break: `idx` is sorted
ascending and merged first-wins, so a collision resolves to the lowest unit index where it used to
resolve to A. Both are fixed orders, and they differ only on a collision neither form could name
correctly. Verified byte-identical `--format json` on all seven pinned corpora, and the golden
scorecard is unchanged (merge 5.3, 6/6, no false positive in the top 20).

Where it renders: the text pair list (`explain:`), the markdown pair list (`**Explain:**`), the
dashboard's *What the canonicalizer did* panel, and `snapshot.Pair.Explain` — which is part of why
the schema bumped (to **6** on the line that introduced it, and **7** after the merge). `Diff` does not
diff it, for the reason `Reasons` was dropped in schema 2. The hook digests deliberately do **not**
carry it (they are bounded summaries), and neither do the census F-lines. Like culture, habitat,
profile and kind notes, it annotates: no score, no ranking key and no filter reads it, and the
golden scorecard is byte-identical with it in place.

## The report overview

The markdown report (`--output`) opens with a **What doppel sees** section: the concept vocabulary
and which concepts are *absent*, a package duplication map, per-package habitat norms, the arena
ecosystem split, the corpus metrics and the retrieval channel mix. Four mermaid diagrams carry it
(the seed map, the learned concepts, package duplication, habitats); the metrics and the channel
mix are prose and tables, and the fifth diagram in the document belongs to the families section.

The point is that all of this was already computed and then discarded. `culture.Stats`,
`retriever.Stats` and `family.Stats` went to stderr and died there; `Model.HabitatNorm`,
`HabitatTemperature` and `ConventionStrength` had no non-test caller at all outside the per-pair
notes. `internal/bench/examples_test.go` had been pasting the stderr block into every committed
example under `## Run diagnostics` to compensate, which is the clearest evidence the information
belonged in the document.

Rules that hold it together:

- **Markdown only.** `Meta.Overview` is nil for the text report and for `--format json`, and a nil
  overview renders **nothing** — a report without one is byte-identical to one written before the
  section existed. Mermaid is meaningless in a terminal, and the JSON payload is a snapshot with a
  documented shape.
- **`reporter` never learns about `culture`.** `cmd/overview.go` queries the model and fills a
  struct of plain presorted rows. `Overview` carries no maps that decide an order.
- **What crosses over.** A fact belongs in the report if it changes how a reader weighs the
  findings, and on stderr if it only helps someone tuning doppel. The channel mix crosses;
  `Suppressed`, `LargeBuckets`, `SurvivingLabels` and parse warnings do not. Both surfaces keep
  their lines — stderr is unchanged, because the hook and the examples wrapper read it.
- **`retriever.Stats` now rides on `Result`.** It was created, printed and dropped; the report
  explains its own pair list with it. `Result.Views` rides beside it for the same reason: how
  often the concept views disagreed across the compared pairs, and in which direction, is the
  per-report form of the "inert interior" finding, and it renders as one sentence in the
  channel-mix paragraph (`Overview.ViewsCompared` and friends) and one stderr line.
- **Escaping is not `mdEscape`.** That helper turns `|` into `\|`, and `|` is mermaid's edge-label
  delimiter. `mermaidLabel` emits HTML entities (`#quot;`, `#35;`) because a quoted mermaid label
  has no escape character, and `mermaidID` is positional rather than a mangled name — `a.b` and
  `a_b` would otherwise collide. Escape the identifier, *then* compose with `<br/>`: escaping a
  finished label renders the line break as a visible `#lt;br/#gt;`.
- **Diagrams departing from the wiki's unstyled house style is deliberate**, and only on `classDef`.
  A hand-authored diagram explains a mechanism; these encode a measured value, and colour is the
  only channel mermaid offers for one.
- **The Concepts section carries two pictures of one vocabulary, and the split is the point.**
  The **seed map** (`cmd.seedMap`) draws `ontology.Default()` — the authored 8 abstract nodes and
  14 seed leaves — with each leaf carrying how many distinct functions reached a concept that seed
  grew (`cmd.seedYield`, counting functions and not memberships, skipping `BelowFloor`, keyed on
  `lexicon.Concept.Seed` and never `Anchor`). It is the same 22 nodes on every corpus, which is
  exactly its value: it is the one concept diagram two runs, or two repositories, can be held
  beside each other, and the only surface that still answers "does this codebase already do X"
  pictorially. The **learned map** draws the run's own vocabulary, which has no fixed size at all.
  `reporter.taxonomyDiagram` renders both — one routine, a node-id prefix apart (`s` and `c`), so
  the abstract/absent/count rendering cannot fork.

  A red leaf on the seed map and a name in the **No practice here for** sentence are two
  renderings of one fact. They coincide only because a concept always has founders and therefore
  at least one member, so "no function reached a concept this seed grew" and "this seed grew no
  concept" are the same condition; `TestSeedMapAbsenceRestsOnConceptsHavingMembers` pins that
  assumption rather than leaving it a coincidence.
- **The duplication map is one picture read three ways, and it says which.** The edge weight
  used to be a hard-wired count of merge-worthy pairs. That is still the default and still the
  question the map was built to answer, but the verdict is a boolean over a continuum, so
  `--map-metric` also offers `pairs` (every scored pair that survived filtering — the gate taken
  off, for recall) and `evidence` (Σ `analyzer.RankKey` over those same pairs — the repo's one
  definition of corroborated evidence, so a pair barely past the gate is not worth the same as an
  exact clone). `reporter.MapMetric` owns the whole choice: `MapMetrics()` is the list the flag's
  help, its validator and the tests all read, `Resolve()` is the zero-value rule in one place (an
  unset or unknown metric draws the default, so an `Overview` built before the metric existed
  renders byte-identically), and `Format` renders counts as integers and evidence to two decimals
  so a label never claims a precision the number does not have. `PackageLink.Weight` is a
  `float64` for the same reason, and `SelfDup` with it. **The prose names the metric on every
  map**, because two maps drawn under different metrics are not comparable and nothing else on
  the page would say so. `cmd/overview.go` decides what a pair contributes; `reporter` only
  renders it — the same bridge the rest of the overview crosses. It is presentation, like `--top`
  and `--families`: no score, filter or ranking key reads it, and it is deliberately not in
  `Params`, so switching it cannot invalidate a baseline.
- **Every diagram is bounded and says so.** Package diagrams cap at `maxOverviewNodes` (12 — moby
  has 168 habitats); family diagrams cap at 8 members, because the picture must draw every edge to
  show the clique property and 55 members is 1485 edges. The seed map needs no bound — it is a
  fixed 22 nodes — but the **learned concept tree is bounded per branch** rather than globally
  (`maxTaxonomyLeaves` 3, `reporter.BoundTaxonomy`), because it is a tree: a learned vocabulary
  hangs hundreds of leaves off eight authored parents, and a global top-N lands wherever the
  largest concepts happen to sit and leaves whole branches bare — the one thing this picture exists
  to show. Three is roughly the density the authored seed taxonomy had, so the two diagrams read at
  the same density. The learned tree went unbounded for a while and moby's was **527 nodes**, which
  no mermaid renderer makes a picture of; that is what displaced the seed map, which had simply
  been overwritten by the learned leaves when `lexicon` landed rather than removed by a decision.

A **Corpus metrics** subsection carries two further numbers, in the markdown preamble, in the
dashboard's fact tiles, and in `--format json` as `corpusMetrics` (not in `snapshot.Schema`'s
Params or Pair/Unit types, so it never affects comparability). **The plain-text report does not
carry them, and that is the Overview rule rather than an oversight**: both numbers travel to
`reporter` inside `Meta.Overview`, which is nil for the text report by construction, so a terminal
report is byte-identical to one written before the section existed. Containment and `explain:` are
per-pair and reach all four surfaces — text, markdown, JSON and the dashboard — because they ride
on `SimilarPair`, not on the Overview. The two numbers are: **compression ratio**, total canonical AST nodes divided by the
count of distinct subtree shapes among them once `fingerprint.ConsCorpus` hash-conses every
canonical body (`internal/fingerprint/cons.go`, mirroring `wl.go`'s FNV idiom but preserving child
order — a hash-cons answers "is this literally the same subtree", not "the same shape", so `a - b`
and `b - a` must not collapse the way WL's sorted-children recurrence lets them); and the
**nearest-neighbour code-shape distribution**, each function's best code-shape score among the
pairs retrieval already scored (the union, before any `--struct-min` filter — every one of those
pairs already carries an exact `fingerprint.Breakdown`), reported as p50/p90/p99 (nearest-rank, no
interpolation) and the fraction at or above the run's own threshold. Both are computed once in
`cmd/pipeline.go` (`Result.ConsStats`, `Result.NN`) alongside the existing `WL` and `TagCounts`
corpus statistics, for the same reason — a corpus statistic belongs where the population is
settled — and neither feeds any score. The nearest-neighbour figure is deliberately **not** an
exhaustive search: that is O(n²) fingerprint comparisons, the same cost `--min-nodes` and the
retrieval channels already exist to avoid, so a function retrieval never paired with anyone is
excluded from the percentiles and counted separately rather than assumed to have no similar code
at all — every rendering of the number restates that caveat rather than letting the figure imply
more than it measured.

A second section, **Local practice**, describes how the corpus *writes* things rather than what it
contains, from the two models that had no caller outside their own tests:

- **How each concept is written here** — the prototype as a table of counts with a proportion bar,
  never percentages: a concept qualifies at five members, and "83%" of six is more digits than
  evidence where "5 of 6" is what was counted.

  **Prevalence alone is not house style, and filtering on it produced a section that said nothing.**
  Nearly every Go function has a `return` and an `if`, so an unfiltered prototype reported "533 of
  533 error_wrapping functions return" — a fact about the language. A feature now earns its row by
  **lift over the corpus base rate**: carried by the concept's members at least twice as often as
  by the corpus at large, the same `ln 2` the ecology uses to decide an association is beyond
  chance. `culture.BaseRate(channel, feature)` supplies the denominator, counted in `Build` from
  the same `unitFeatures` the prototypes use, so the two cannot drift. The presence floor dropped
  to 0.25 in exchange: a feature in a third of a concept's members that is nearly absent elsewhere
  says more than one in two thirds that is everywhere. Rows sort by lift, not prevalence.

  On moby this is the difference between `return` and `github.com/pkg/errors.Wrap` at 14× — the
  second is a real fact about how that codebase wraps errors. A concept with **no** distinctive
  feature says so explicitly rather than rendering an empty table: the tag groups its members, but
  no shared way of writing them exists, and that is a finding about the tag.
- **Which concepts share a function** — the tag~tag grid. It was written as the one table in the
  report that was **not** a sample, on the premise that a fixed fourteen-tag vocabulary bounds it by
  construction. That premise broke when concepts became learned: the grid is concepts², and on
  kubernetes (1 091 learned concepts) it was ~3.1MB of a 3.2MB report, with moby (519) and hugo
  (547) ~800KB each for the same reason. It is now bounded on the **axis** at `maxMatrixConcepts`
  (12, `cmd/overview.go` — eleven columns, the `maxOverviewNodes` density) and the prose says
  "showing N of M concepts" whenever it cuts. The sample is the concepts in the **strongest
  pairings**: reported tag~tag associations ranked by `matrixCellWeight` — |PMI| × ln(1 + evidence),
  evidence being max(count, expected) so both directions share one scale, and a `never` taking
  −ln N, the arena's largest finite repulsion — and both ends of each admitted strongest-first
  until the axis is full (`strongestConcepts`, ties on the two names). Selecting by cell rather than
  by a per-concept total is what keeps a shown concept's strongest partner beside it on the grid.
  Under the cap nothing changes: every concept, every cell. Within the sample every cell is still
  shown, ordinary ones included. `never` cells are the layering signal. An all-blank grid renders
  nothing, which is what doppel's own corpus produces.
- **What travels with what** — the PMI ecology, both directions, **grouped by kind**. Grouping is
  not cosmetic: there are far more call tokens than concepts, so on one shared list the tag~call
  rows crowd out every tag~tag row — this report showed zero concept-to-concept associations until
  each kind got its own budget. Each line leads with the conditional rather than the lift, because
  "13 of 15 `http_call` functions also call `NewRequest`" is what a reader acts on where "416×
  chance" only says why it is worth printing. For a tag~tag pair the *smaller* population is the
  denominator: "16 of 33 retry" beats "16 of 436 concurrency" for the same fact. Count 0 has no
  finite ratio and renders as the word, honouring `ecology.go`'s own contract.
- **Ranking within a kind is lift weighted by evidence** (`ln(lift) · ln(1+count)`), not lift
  alone, which put a 126× finding on three functions above a 31× one on six. Presentation only —
  `culture`'s own ordering contract is untouched — and stated in the section, because a list whose
  displayed lifts are not monotonic otherwise reads as a bug.
- **Functions drifting from their own concept** — named, not counted, which closes a gap the tool
  carried: a drifting function in a reported pair got a culture note, and one in *no* pair was a
  stderr tally and nothing else. Those are the more interesting ones, so they sort first and carry
  a marker. The marker column is emitted only when something is marked.

`practiceWeight` in `cmd/overview.go` duplicates the five prototype channel weights, which live
unexported in `culture`. Four integers were cheaper than widening that package's API — but the
table has to track it.

The derived `RoleThresholds`, computed in `mapper` and discarded, stay unsurfaced.

## The dashboard

`--output report.html` writes the **dashboard**: one self-contained page, no fetch, opening from
`file://`. Any other extension still writes markdown. The format is chosen by extension rather than
by `--format`, because `--format` selects what goes to *stdout* and a page of markup there helps
nobody.

**The split with Go is the whole design.** It replaced a renderer whose page lived in a 276-line
`html/template` literal fed by a flat struct of render-ready percentages and label strings, so
every visual decision was Go's and adding one meant editing a template, a struct and an assembler
across two packages. Now `cmd/dashboard.go` emits a **semantic payload** — raw scores, counts and
identifiers, no percentages, no labels — and the page's own scripts decide what a colour, an area
or a bar means. Iterating on the visuals is an asset edit.

`internal/dashboard` owns the payload types, the renderer and the assets; `cmd/dashboard.go` builds
the payload. That is the same bridge `cmd/overview.go` makes for the markdown report — `dashboard`
never learns about `culture`, and `cmd` queries the model.

- **Four screens, one question each, and every one reachable by link.** *Triage* (the default)
  is the whole repo in five headline numbers above the ranked list of what to act on first, with a
  filter rail (verdict scope, rank-by, pair kind, entry points, scope, package, name) and a context
  rail (where duplication concentrates, the heaviest seam, the strongest families, drift). *Atlas*
  is a squarified treemap of packages — or of directories — sized by function count and tinted by
  merge-worthy pairs per function, habitat norm or misfits, with a selection rail and the
  **seams** (package pairs joined by crossing pairs) as a ranked list. *Briefing* is the
  shareable, printable reading of the run: a generated lede, the top findings, the code-shape ×
  overlap heat map split into four findings, where it lives, families, drift, functions out of place (when the run measured them) and method. *Case
  file* is the drill-down all three link into: one pair (`#case/a-b`) with both bodies, the
  unblended score row and every piece of evidence, or one function (`#fn/id`) with its ranked
  neighbours. A **delta** screen was scoped and dropped here and then built as its own artifact —
  see *The timeline* — because a series is not a format of a single-run page. A
  **concept-drift-over-time** screen is still not built and the reason survives intact: concept
  identity is corpus-relative, so two revisions' `sql.Open+QueryRow` are different objects sharing
  a spelling, and nothing from `culture` is persisted in a snapshot at all.
- **One script per screen, one shared core, concatenated.** `render.go` lists the scripts
  (`ui.js`, `core.js`, `triage.js`, `atlas.js`, `briefing.js`, `case.js`, `boot.js`) and the stylesheets
  (the vendored design system, `app.css`, then one sheet per screen) and inlines each list as one
  element, so a screen is a file for the people editing it and nothing more for the page.
  `core.js` owns everything two screens would otherwise each compute — the payload indexes, the
  derived corpus tables (`packageStats`, `seams`, `quadrants`, `heat`, `drifting`), the DOM and
  formatting helpers, the shared score legend, and the hash router — and exposes them on one
  global, `DOPPEL`; a screen file registers `D.screens["name"] = { render(host, params) }` and only
  renders. Selectors are prefixed per screen (`.tr-`, `.at-`, `.br-`, `.ca-`) and anything two
  screens style goes in `app.css`. The four screens were written in parallel against that
  contract; the helpers each one grew that another also needed (`scoreKey`, `atlasHref`) were
  hoisted into core the moment doppel's post-edit hook named the second copy. The payload-free
  half of core — formatting, the DOM builders, `bar`, `chip`, `stat`, `scoreKey` — then moved one
  file down into `ui.js` (global `DOPPEL_UI`, re-exported on `DOPPEL`) when the review page needed
  it and the post-edit hook named its `el`/`comma`/`plural` as copies of core's; the timeline page,
  which had carried its own copies of five of them since it was written, moved onto it in the
  same change. `comma` reads a missing count as 0, the timeline's rule, because payloads omit
  zero fields. Anything that
  reads a payload stays in `core.js`; `ui.js` may not.
- **Routes are the integration surface.** `#triage`, `#triage/pkg/<name>`, `#triage/quad/<id>`,
  `#atlas`, `#atlas/<name>`, `#briefing`, `#briefing/<section>`, `#case/<a>-<b>`, `#fn/<id>`
  (the old `#pair/…` and `#unit/…` still resolve). The router owns `location.hash`, so no screen
  uses `#id` anchors for in-page jumps. A list screen calls `D.setCaseList(edgeIdxs)` with what it
  is showing, in its order, and the case file's previous/next walks exactly that.
- **The headline view hides what cannot be acted on, and says so.** Triage and the Briefing open
  on merge-worthy pairs minus entry points (`init`, and `main` in package `main` — the same rule
  the post-edit hook applies, since Go code cannot name either) minus the kinds that say a pair is
  something other than a merge (mirror operations, thin wrappers, different calls). Kinds still
  annotate and never rank: this is a reader's default filter, one checkbox from undone, and the
  counts beside each checkbox say what it would bring back.
- **The two scores keep one colour each on every screen** — code-shape the accent, overlap the
  second accent (`--shape`/`--overlap` in `app.css`) — and are always two bars or two numbers.
  The heat map is the one place both are drawn on one figure, and it still bins them on two axes
  rather than combining them. Its quadrant cut is 0.60 on both, the family/fork floor.
- **The cartogram is gone, and the lesson it taught is kept.** The previous map was a power
  diagram fitted to area shares, with pair evidence painted on shared borders and dashed arcs for
  related regions the packing could not seat together. Every claim it made was correct and most
  were hard to read: a border width is a poor channel for a count, adjacency was a tendency the
  page had to keep disclaiming, and the arcs existed to repair the geometry. The atlas keeps area
  as the share of functions and moves the cross-package evidence into a list a reader can rank and
  click — the seams — so nothing about the picture has to be decoded or excused. A treemap tile
  is a button, which also made the map keyboard-accessible for the first time.
- **The page draws `res.Pairs`, not the ranked report list.** Same reasoning as the family stage:
  `--top` and `--max-per-func` are report-time devices, and a neighbourhood built on a
  diversity-capped list would hide the neighbour a reader clicked in to find. So those two flags do
  not bound this page — `--threshold` and `--struct-min` do — and the page's closing note states
  the difference rather than implying there is none.
- **`Edge.Rank` is computed in Go on purpose.** `analyzer.RankKey` is this repo's single definition
  of corroborated evidence; a second one in JavaScript would drift from it silently. It is the one
  quantity the payload carries that the page could have derived.
- **Determinism holds, and CI checks it.** `TestPayloadHasNoMaps` mirrors
  `snapshot.TestSchemaHasNoMaps` by reflection, every slice is sorted before it is emitted, and the
  ubuntu leg diffs two `-o *.html` runs beside the existing `--format json` one.
- **Escaping is `encoding/json` with `SetEscapeHTML` left ON** — the opposite of
  `reporter.encodeJSON`, which turns it off for snapshot byte-comparability. The payload rides
  inside a `<script>` element, so a `</script>` in an analysed function body must come out as
  `\u003c/script\u003e` or it ends the page. `TestPrintEscapesScriptClose` pins it, and fails
  loudly when the flag is flipped.
- **One vendored asset, not hand-edited** (`internal/dashboard/assets/vendor/`, with a README
  recording source and licence): `broadsheet.css`, the design system. There is deliberately **no
  vendored JavaScript**: Cytoscape.js was vendored first and dropped, and every screen now is plain
  DOM. `TestPrintIsSelfContained` pins its absence and that every screen script reached the page.
  The bar for bringing a library back is that it does something the page cannot do in a few
  hundred lines of its own.
- **Bodies are bounded and the bound is reported.** `parser.CodeUnit.Body` already holds full source
  text, but it is the only part of the payload that scales with corpus size rather than with the
  number of findings. Bodies are admitted in descending edge rank until `maxBodyBytes` (3 MB) is
  spent, so what a reader is most likely to open survives the bound; the count dropped goes to
  stderr and onto the page, and a function without one shows its `file:line` instead.
- **The residual-difference view is a text diff, and says so.** The case file was specified to highlight
  the shared structural patterns inside both bodies. There is no data for that: a shared chain is a
  Weisfeiler-Lehman label, which is a hash of a whole subtree, so `SharedChain.Render` can *name*
  it (`depth-2 IF`, via `fingerprint.DescribeLabel`) but nothing maps it back to the tokens that
  produced it. The page lists the chains beside the bodies (the actual evidence) and runs a
  line-level LCS diff over the two sources, captioned as a textual comparison rather than the
  structural claim the score makes. Highlighting would mean carrying source spans through the
  fingerprint's hot path. What the page *can* say about the residual it now says in words, in the
  **What the canonicalizer did** panel: `SimilarPair.Explain` is the pipeline's own sentence about
  what had to be rewritten before the two bodies matched.
- **What the merge added to the page.** Three quantities from the WL line reach it, all additive
  and none of them scored: `Edge.Containment` (in the score row and as the sixth breakdown bar),
  `Edge.Explain` (its own panel), and the two corpus metrics — compression ratio and the
  nearest-neighbour median — as fact tiles. `Facts.Compression`/`NNScored`/`NNP50`/`NNP90` come
  from `Result` directly rather than through `reporter.Overview`, because a run can be built with
  no overview at all and the numbers exist either way. The breakdown's first component was renamed
  `ast` → `wl`, which is a rename of the label to match what the number has become: a
  corpus-weighted multiset Jaccard over WL bags, not a Jaccard over token 3-grams.
- **The concept views have their own panel.** `Edge.Views` is the five numbers in `ViewNames`
  order (shape, corpus, feature, a-in-b, b-in-a; the feature-side three are `-1` when unmeasured,
  and the panel is omitted then), `Edge.ViewsDisagree` is the comparator's flag, and
  `Edge.SharedVocab` names the strongest features both sides' concepts carry. The panel draws
  them as bars from the same bar-row idiom the code-shape components use, says in a note which
  way a disagreement runs, and blends nothing — `Overlap` is still one number, and the page does
  not recompute how its concept half was read. Payload `Schema` went 1 → 2 for it, and 2 → 3 for
  `UnusedSeeds`, `Facts.Unusual` and `Unit.Atypical`, which let the Briefing's drift section name
  the functions that realize a concept unlike its other members instead of only counting them,
  and 3 → 4 for `Payload.Moves` (see *Moves* → *In the analyze report*), and 4 → 5 when
  `Edge.Breakdown`'s nesting and sig entries began reading -1 for a component one side's
  frontend could not measure. The case file draws that as "not measured", and shows the
  renormalised weights beside the bars that were scored. 5 → 6 added `Edge.NamedShape` (`-1`
  when unmeasured): a cell in the case file's score row, a fact on a triage row, and a triage
  sort option.
- **The dashboard is not fed by `--format json`.** It has its own `dashboard.Payload` (`Schema` 6,
  independent of `snapshot.Schema`), marshalled by Go and inlined into the page at render time.
  That is worth knowing before assuming the snapshot and the page must agree: they share no type,
  and a field added to one reaches the other only if somebody adds it there too. It also means the
  snapshot's schema-7 additions could not have broken the page even by accident.
- **`DOPPEL_DASHBOARD_ASSETS=<dir>`** reads the assets off disk instead of the embedded copy, so
  editing a screen's script and re-running a prebuilt binary is the whole cycle (`task dashboard-dev`).
  `TestDevAssetsMatchEmbedded` pins the two paths to the same bytes. Nothing ships depending on it.

Gone with the broadsheet report: the **strip view** (`cmd/strips.go`'s declaration-span
silhouettes, the one piece of genuinely new data that page invented) and the taxonomy, habitat and
census panels, which remain in the markdown report. The strips would port cleanly to a dashboard
panel if they turn out to be missed.

## Frontends

A frontend's whole job is to produce `internal/syntax.File`. Everything downstream — the
fingerprint, the Weisfeiler-Lehman label bag, the hash-cons, `TagSignals`, the call graph, the
lexicon, culture, habitats, calibration, the report — reads that and knows nothing about any
language.

**The IR's contract is narrow but not loose.** A `syntax.Node` must exist for every node the
frontend's own traversal would visit, in that traversal's order. Node identity and order are
observable: `Fingerprint.Nodes` counts them (feeding `--min-nodes` and `SizeRatio`), the token
stream is emitted in visit order, and the nesting-depth histogram is driven by the push/pop
pairing that `syntax.Inspect`'s nil-after-children callback provides. A frontend that collapses
nodes changes scores rather than losing detail quietly. `Role` exists because position cannot
carry slot identity — a for-loop with no init has its condition first — so slots are named.

**The kind vocabulary is wider than the token stream needs, and that is the label bag's doing.**
`walk` emits a token for two dozen kinds and silently ignores the rest; `WLBag` reads *every*
node's kind, because a node whose kind collapses to `KindOther` does not vanish from its
parent's child multiset — it merges with every other unnamed node there. A collapsed vocabulary
therefore coarsens the bag rather than shrinking it, which is why `syntax.Kind` names array,
map, struct, func, interface and channel types, fields and field lists, and general
declarations, none of which the token stream has ever emitted. A frontend that can tell an array
type from a map type should say so; one that cannot leaves them `KindOther` and loses
discrimination rather than correctness.

- **`internal/gofront`** maps `*ast.FuncDecl` onto the IR and is the only package in the module
  importing `go/*` outside `internal/canon` and `internal/moves` (see *Moves*). It builds the tree **from `ast.Inspect`** rather
  than reimplementing `ast.Walk`'s per-type field ordering, so order and node count are correct
  by construction and there is no ordering table to fall out of sync with the stdlib; roles are
  recovered separately by identity against the parent's named fields. `TestMapperPreservesNodeCount`
  and `TestMapperPreservesOrder` pin both halves; `render.go`'s `CanonicalRenders` rests on the
  second, pairing a go/printer render with each canonical IR node by index, and
  `TestCanonicalRendersPairWithTree` re-checks it. It also **runs `internal/canon`** and maps the
  canonical declaration a second time into `syntax.Func.Canon` — see *Canonicalization is a
  frontend's job* below.
- **`internal/lexfront`** has no grammar: one tokenizer, one block rule, and a per-language table
  of the things that genuinely cannot be guessed — extensions, comment and string delimiters,
  which keywords introduce a function or a container, whether parameters are name-first, and how
  tests are named. Adding a language is a table entry.

**The trade is measured, not asserted.** `TestLexicalFidelity` (guard `DOPPEL_BENCH_LEXICAL=1`,
`DOPPEL_BENCH_CORPUS` to aim it) runs both frontends over the same **Go** corpus and scores the
lexical one against `go/ast` — the one language where the right answer is already known, which
is why it is the honest control for a frontend meant for languages where it is not. Measured on
the Go standard library:

| corpus | functions | recall | precision | node count | param arity |
| --- | --- | --- | --- | --- | --- |
| runtime | 7 101 | 0.995 | 1.000 | 0.98× | 100% |
| net/http | 2 904 | 0.996 | 1.000 | 0.94× | 100% |
| crypto | 3 934 | 0.999 | 1.000 | 0.96× | 100% |
| encoding/json | 1 235 | 0.999 | 1.000 | 0.94× | 100% |
| go/types | 1 055 | 0.994 | 1.000 | 0.98× | 100% |

Bodyless declarations (assembly-implemented, external linkname) are excluded from the
denominator: their `Fingerprint` is the zero value and they never match anything, so counting
them would measure a difference that changes no result.

**What the AST still buys is two things: types, and a canonicalizer.** `lexfront` fills
`syntax.Param.Type` with the empty string and marks every function `syntax.Func.Untyped`, so
the signature component is left out of its code-shape rather than scored. That was not always
so, and the old state was worse than this file then claimed. "Contributes nothing" was wrong:
`jaccardStrings` scores two empty sets as 1, so every lexical pair took the whole 0.15. See
*Unmeasured components are left out* under *Fingerprint scoring*. The second is the subject of
the next two sections.

### Canonicalization is a frontend's job

`internal/canon` stays go/ast-typed and Go-only. That is not a leftover: every rule it applies is
a claim about what Go code *means* — that `if !c {A} else {B}` and `if c {B} else {A}` are the
same shape, that `x = x + 1` and `x++` are, that operands of `&&` may be reordered. The IR
deliberately carries no semantics to make such a claim with, and a rule table shared across
thirteen languages would be asserting Go's semantics about all of them.

So `gofront` runs `canon.Canonicalize` on the `*ast.FuncDecl`, maps the **canonical** tree into
`syntax.Func.Canon`, and records the fired rule IDs in `syntax.Func.CanonRules`. `Func.Shape()`
returns `Canon` when there is one and `Body` otherwise, and that is the tree `WLBag` and `Cons`
walk. `parser.CodeUnit.Canonical` is `Shape()` projected; `CanonRules` is the plain string list,
because `syntax` cannot be typed on one frontend's rule enum. `analyzer.Explain` still imports
`canon` to map an ID to a reader-facing word, and renders an unknown ID under its own name.

**The move was arranged to change no Go score, and that was verified rather than argued.**
`label_0` is a hash of a kind's *name* plus the one token that is part of it, so as long as every
go/ast kind reaches the same `LabelKind` it did when the switch was typed on `ast.Node`, every
label at every round is the same 64 bits. That is what the widened `syntax.Kind` vocabulary and
the `IncDecStmt`/`GenDecl`/`ChanType` labels are for. Measured end to end: over all seven pinned
corpora (~19 400 functions), `doppel analyze . --format json --languages go` before and after
differs in exactly three top-level keys — `doppel`, `schema` and `params.languages`. Every unit,
every WL bag, every pair, every score and every explanation sentence is byte-identical.

### What a language without a canonicalizer gets

Every language gets a WL bag, and with it the code-shape score, the shape retrieval channel,
containment, the hash-cons compression ratio, and `analyzer.Explain`'s residual sentence. None
of that is Go-only any more. What a `lexfront` language does *not* get is the canonical tree the
bag is built over, so it is worth being exact about what its bag can and cannot claim.

**It can claim**: that two bodies share structure, weighted by how surprising that structure is
in this corpus. The recurrence is the same, the corpus weighting is the same, the bag is built
over whatever tree the frontend produced, and `LabelWeights` counts df over that same
population. Two Python functions with the same nesting and the same call names share labels, and
`Containment` still says whether one body's shape reappears inside a larger one.

**It cannot claim** the two things canonicalization buys. First, **rename invariance is only
partial**: `label_0` collapses every identifier to `ID` regardless of frontend, so a renamed copy
already matches — but alpha-renaming is what makes two functions that *bind* their locals in a
different order agree, and without it they do not. Second, **spelling variants stay apart**:
early return versus else, `x += 1` versus `x++`, `a && b` versus `b && a` are different shapes to
a bag with no canonicalizer, where in Go they are one. Both failures are in the safe direction —
less similar than they are, never more — which is the same direction `LabelIDF.Weight`'s
unseen-label fallback fails in, and for the same reason.

A shallow tree adds a third, independent limit that has nothing to do with canon: `lexfront`
builds a block tree, not a parse tree, so most interior nodes are `KindOther` and the deeper
refinement rounds fold in less. An h=3 label on a Go body summarises a whole guard; on a
lexically-segmented body it summarises a nesting region. The bag is real evidence at both ends,
but it is coarser at the second, and `CanonRules` being empty is the visible sign of it —
`analyzer.Explain`'s "identical after rename" tier keys on bag equality, which still works, and
simply reports "identical structure, no normalization needed" where a Go pair would have named
the rules that got there.

**Five defects the harness caught that review had not**, kept as tests in `internal/lexfront`
because each was silent: statement keywords matching the declaration shape (`except ValueError:`
was 46% of everything found on the Python standard library); a class with a parenthesised base
swallowing every method inside it; the indent rule measured from the method's name rather than
its `def`, ending each body on its own first statement; an unbounded body scan walking forward
from `print("x")` to an unrelated `if` two lines later; and anonymous literals emitted as units
called `func` (11% of this repo). A lexical frontend fails quietly by construction — there is no
parse to fail — so the measurement *is* the correctness argument.

**A sixth was caught by agents rather than the harness: Rust pattern bindings read as functions.**
`if let Some(x) = f() {` has the declaration shape (a name, a parenthesised group, a body) and the
type-led rule accepted any identifier before the name, so `let` admitted it; let-else, match arms
after a block arm, `x @ (…) => {`, `let (a, b) = match … {` (a unit called `let`) and
`dyn Fn(…) -> T| {` did the same. The units paired with each other at code-shape 1.00 and filled
hook notes in Rust repositories, and agents dismissed every one. `Spec.KeywordRequired` is the fix:
a language whose every declaration has its keyword immediately before the name (Rust's `fn`)
accepts that shape and no other, because there the grammar says where a declaration is and the
keyword-less shapes only ever match something else. It is per-language rather than implied by
`FuncKeywords` because TypeScript and Swift declare a keyword *and* have methods without one
(`static isInPast(`, `init(`; 33 of 85 functions in one TypeScript repository).
Adding `let` to `stmtKeywords` was the smaller candidate, and it would have left the match arms,
`@` bindings and `dyn Fn`. Measured: living-weather 1 031 → 982 units, horizon
52 502 → 49 365, horizon_mods 349 → 320. Every unit lost is one of three things: a pattern; an
enum tuple variant after a lifetime (`Res(&'static str),`); or text inside a multi-line string,
mostly GLSL/WGSL shader source. Every `fn` unit is unchanged in digest, file, line and WL bag. One
`fn` nested in a lost span became visible.
`TestRustPatternsAreNotFunctions` pins it, and it needs a lifetime in the enclosing signature
to reproduce: patterns inside a function that *is* found are nested and dropped, so these
escaped only from functions the lifetime defect below had already lost.

**Three more were most of what Rust still lost, and a ground truth measured them.** The census
parsed every `.rs` file and checked the units against every `fn NAME` a regex finds once comments,
string and char literals are blanked, counting only declarations with a body that are not inside
another `fn`. Recall was 0.886 on living-weather, 0.907 on horizon and 0.809 on horizon_mods.
Each fix is a `Spec` fact, and `rust()` in `spec.go` sets them together:

- **`Lifetimes`.** `'` was a string quote, so `Game<'_>` opened a literal that ran to end of
  line and took the header's `(` with it. Now a `'` that does not close one character later
  (`'x'`, `'é'`) and does not start an escape (`'\n'`) is a lifetime or label (`'a`, `'_`,
  `'static`, `'outer`), lexed as one identifier token. A token starting with `'` is never a
  parameter's name, so `&'a self` names `self`. It is per-language because C's `'ab'` is a
  multi-character constant. Recall went to 0.975 / 0.949 / 0.954.
- **`MultilineQuotes`, `StringPrefixes`, `RawFence`.** A Rust `"…"` may span lines and was ended
  at the newline, so the rest of the literal lexed as code. In horizon those literals are GLSL
  and WGSL shader sources, which declare functions of their own, and each became a unit.
  `r#"…"#` ends only at its fence. `b"…"` and `c"…"` keep their escapes, because `RawPrefixes`
  treats every prefix as raw (Python's approximation, left alone). Read raw, `b"\"key\""` ends at
  its first escaped quote, and once strings span lines the rest of the file lexes inside out.
  Horizon has a couple of hundred such literals. The shader units are gone: 51 on living-weather,
  85 of 86 on horizon. The 263 horizon `fn`s that a stray quote had given the wrong body end now
  end where they should. Recall went to 0.975 / 0.955 / 0.962.
- **`AngleTypeParams`.** Only `[…]` was allowed between a name and its `(`, so `fn f<T: Clone>(`
  was never a declaration. `angleEnd` counts the `<`/`>` operator tokens: `>>` closes two levels
  and `->` closes none, and bracket groups inside the list are skipped whole. The list must close
  before a `;` or a brace, so a comparison cannot read as one. Recall went to 0.982 / 0.981 /
  0.987. TypeScript writes its type parameters in the same place and is on too. Across
  ForestRisk_Frontend, skogs-dashboard-frontend and two private trees it only adds units, all
  generic functions except one bodyless `.d.ts` declaration whose object-type return reads as a
  body. A non-generic declaration already gets that wrong the same way. Swift and C# write the
  same form and stay off until a tree of either is measured. Kotlin writes `fun <T> f(`, with
  the list before the name, which this rule does not reach.

On veloren, which none of this was developed against, recall went 0.785 → 0.911. Every unit lost
across the three trees was shader text or a nested `fn` that had surfaced because its parent was
lost. 4% of the units found both before and after have a different body tree, because the
lifetimes, char literals and multi-line strings inside them now lex as what they are. Python,
JavaScript, Java, C#, C and C++ units are byte-identical before and after across a spread of
local trees. `GoSpec` sets none of the new fields. `TestRustLifetimesAreNames`,
`TestRustGenericFunctions`, `TestAngleEnd`, `TestRustMultilineAndRawStrings` and
`TestTypeScriptGenericFunctions` pin the fixes.

**What the census found next was `KeywordRequired` stopping halfway.** Two guards exist to keep a
call from reading as a declaration: a name in `stmtKeywords` is never one, and `bodyStart` looks
for the body only on the header's line and the next. Where the keyword is required, it has
already settled that, and both guards then only cost real functions. `new`, `from`, `select`,
`delete`, `with` and `end` are all statement words, and `fn new(` is Rust's commonest constructor:
620 of horizon's 947 remaining misses, and 514 of veloren's 814 together with `from`. A `where`
clause or a return type wrapped onto more lines lost about 50 more in horizon and about 150 in
veloren. Under `KeywordRequired` the segmenter checks the keyword first, skips both guards, and
reads the header to its `{` or `;` however many lines it takes. Every found unit stays the same.
The census then reads recall 1.000 on living-weather, horizon, horizon_mods, veloren,
living-herds and living-wildlife. That figure is agreement with a regex ground truth that blanks
literals by the same lifetime and string rules the lexer now follows. It is not an independent
parse. Other languages are byte-identical, because `KeywordRequired` is set only for Rust.
`TestRustKeywordSettlesTheDeclaration` pins it.

**Cross-language pairs never exist.** `parser.SameBuildUnit` is one predicate over two rules:
test and production code are different build units, and so are two languages one step further
out. It replaced the `_test.go` suffix check that had been copy-pasted into `cmd/analyze.go`,
`internal/bench`, `internal/calibrate` and `internal/analyzer/rank.go` — a clone doppel would
have flagged on itself, and four places to miss when a second language arrived.

**Nor do pairs across build targets.** The third rule of `SameBuildUnit` (`parser.CoBuildable`)
refuses two units whose files no build compiles together — `_amd64.go` against `_arm64.go`, a
`//go:build windows` file against a `_linux.go` one, a `!amd64 && !arm64` fallback against
either kernel. `syntax.File.Targets` carries it: a bitset whose bit meanings belong to the
frontend, **zero meaning unconstrained**, so every `lexfront` language, every plain Go file and
every hand-built fixture keeps the old answer through the zero value. `gofront/target.go` fills
it from the two things `go/build` reads — the GOOS/GOARCH filename suffix (`goodOSArchFile`,
including the android⇒linux, illumos⇒solaris and ios⇒darwin implications) and the
`//go:build` line, falling back to `// +build` — as the set of `go tool dist list` ports the
file can build for. `knownOS`/`knownArch`/`unixOS` mirror go/build's unexported syslist, and
the port table is Go 1.25's; a file constrained to no listed port (a known arch with no port)
gets a reserved off-list bit rather than reading as unconstrained.

Three properties are deliberate. **It refuses the pair, never the population**: both files are
code the repository maintains, so they stay in every corpus statistic — unlike `--tests`, which
picks a population. **Non-platform tags are free and read permissively**: a port counts when
*some* assignment of `purego`, `cgo`, `go1.N` or a custom tag satisfies the constraint there, so
`amd64 && !purego` against `!amd64 || purego` both reach amd64. The target set therefore cannot
tell those two apart, and the declarations do (next paragraph); past eight free tags a constraint
is treated as satisfiable everywhere. **It reaches every place `SameBuildUnit` does**: the pipeline's pair
materialisation (a separate `cross build-target pairs dropped` stderr line, printed only when
non-zero), the calibration null, the bench harness, and family edge completion — which never
checked `SameBuildUnit` before, so completion could hand back a test/prod edge under
`--tests include` as well.

Why it exists: on a SIMD-heavy corpus the per-architecture twins were 14 of the top 30 pairs
and all of the top five families, none of them mergeable. Measured on the ladder: moby drops
1 788 cross-target candidates and prometheus 66 (one top-20 pair, `statfs_linux_386` against a
darwin/freebsd-386 file, giving way to `addBuckets ↔ kahanAddBuckets`); moby's calibrated
struct-min moves 0.31 → 0.30 because the null no longer samples unmergeable pairs; hugo, gin,
cobra, chi and conc are byte-identical on `--format json` apart from the build string.

**Files chosen by a custom tag are told apart by what they declare** (`parser.alternatives`, inside
`CoBuildable`). Two files of one package under different constraints that declare the same name are
alternatives: Go rejects the second declaration, so no build holds both, and no pair across them can
be merged. `syntax.File.Variant` carries the evidence, nil for a file every build includes: the
constraint text, and the package-level names (funcs, types, vars, consts, methods as `Type.Method`,
never `init` or `_`). Every unit of a file shares one. It is a file-level answer on purpose.
Refusing only same-named pairs was the first design, and on prometheus it caught 99 pairs of 299.

- **Declarations, not tag logic.** Solving the two constraints jointly reads as the exact check and
  is the weaker one: prometheus's `dedupelabels` and `slicelabels` files, and gin's `go_json`,
  `jsoniter` and `sonic` backends, exclude each other only by convention, and nothing in their tags
  says so. Tag logic found 218 of prometheus's 299 and 12 of gin's 26. It also found 4 on prometheus
  that share no declaration (`labels_stringlabels.go` against `sharding.go`), which are still paired.
- **Consts and types count.** gin's JSON backends name their types and methods apart, and the one
  name all four declare is a const, `Package`. Function names alone miss all 25 of those pairs.
- **The constraints must differ by a tag no port decides.** Otherwise a shared name is not a choice:
  a function declared twice by mistake (which is what a half-finished edit looks like, and the
  post-edit hook must still say so), two standalone programs under `//go:build ignore`, or two
  platform files that do meet somewhere (moby's `debugtrap_unix.go` and `debugtrap_unsupported.go`
  both build on netbsd). Those stay paired. A condition `Targets` fully expresses is recorded as an
  empty constraint, so `//go:build linux` and a `_linux.go` suffix read as the same one.

Measured against the build before it: prometheus loses 299 scored pairs (98 merge-worthy), gin 26
(all merge-worthy), moby 5, hugo 2 (1), and every one crosses two such files. No surviving pair
changed a number. gin's calibrated struct-min moved 0.49 → 0.48, because the null stopped sampling
those pairs, and that admits 74 others. cobra, chi, conc and doppel's own tree are byte-identical.
No rung's default top 20 changed; the family census did (prometheus 936 → 907, gin 32 → 26). A moby
run costs the same.

**Scope is an extension allowlist, never a content heuristic.** A file is in the corpus because
a frontend claims its extension and `--languages` admits that language. Prose, markdown, config
and data are out by construction; nothing inspects a file to judge it code-like, which is the
same refusal the tagger and retriever make everywhere else. `--languages` defaults to every
registered frontend, so a Go repository with a vendored `.js` asset now analyses that asset too
— which moves the calibrated thresholds, because the corpus genuinely changed. `--languages go`
or the `languages` config key restores the old population exactly.

## Configuration

`.doppel.json` at repo root, or `--config <path>`. A missing file is not an error; malformed JSON is.
**Keys are kebab-case** (they mirror the flag names), not snake_case:

```json
{
  "threshold": 0.38,
  "top": 10,
  "min-nodes": 16,
  "struct-min": 0.4,
  "output": "doppel-report.md",
  "channel-k": 5,
  "debug": false,
  "max-per-func": 2,
  "tests": "exclude",
  "generated": "exclude",
  "languages": ["go"],
  "exclude": ["generated", "!bin", "internal/proto/*"],
  "calibrate": 0.01,
  "families": 5,
  "family-min": 0.60,
  "map-metric": "merge-worthy",
  "decisions": "doppel-decisions.json",
  "moves": true,
  "moves-share": 1,
  "non-merges": "exclude",
  "hook-notify": "agent",
  "hook-probe": "off"
}
```

Flag semantics after the retrieval redesign: `--threshold` floors code-shape for
**structural-channel admission only** (concept/call candidates bypass it); `--top` caps the
**final report** after comparison, filtering and evidence ranking — not the candidate set;
`--min-nodes` gates the structural channel only; `--channel-k` is the per-function per-channel
top-K; `--debug` adds retrieval provenance lines to the report; `--max-per-func` caps how many
final-report pairs any one function may appear in (0 disables); `--families` bounds the report's
family section (0 removes it) and `--family-min` is the code-shape every two members of a family
must reach; `--map-metric` (`merge-worthy` | `pairs` | `evidence`) picks what the markdown
overview's package duplication map weighs an edge by, `--moves` / `--moves-share` turn the
functions-out-of-place section off or relax its share, and `--non-merges`
(`include` | `exclude` | `only`) decides whether the text and markdown lists show the pairs whose
kind says they are not a merge — all presentation, so none is in
`Params` and none can invalidate a baseline; `--languages` picks which
frontends are read (defaulting to all of them) and is corpus-defining, so it travels in `Params`
and in `snapshot.Params` and a run reading Go alone is correctly incomparable to one reading Go
and TypeScript; `--exclude` adds directory patterns to `parser.DefaultExcludes` (a `!` prefix
takes one back) and is corpus-defining for the same reason, travelling in both `Params` and
`snapshot.Params`; `--tests` and `--generated`
pick the population (`include`/`exclude`/`only` each, both defaulting `exclude`) before any
statistic is computed — tests because they are conventionally similar by design, generated files
(Go's "Code generated ... DO NOT EDIT." marker, detected via `ast.IsGenerated` at parse time)
because they are near-identical by construction and unactionable. `--calibrate <rate>` (config
key `calibrate`, **default 0.01**) derives `--threshold` and `--struct-min` from the corpus's own
null distribution and sets the family edge cut and fork floor to the same code-shape value — see
*Calibration*; it overrides both flags outright, and an explicitly pinned threshold turns it off
for the whole run instead. `--min-nodes`, `--channel-k` and `--max-per-func` are `MarkHidden` on
every command that registers them: they are retrieval and report budgets, not judgments about a
corpus, and no question about a codebase answers what to set them to. Hidden, never removed —
each still parses and still has a config key, so `internal/bench` and every script keep working;
only `--help` shrinks. The three similarity floors stay **visible** because they are the
documented escape hatch from calibration, and a hidden escape hatch is not one.

### Where the shipped floors come from

`--threshold` defaults to **0.38**: the median of the code-shape floors `--calibrate 0.01` derives
across the public ladder — prometheus 0.33, moby 0.35, hugo 0.35, gin 0.41, cobra 0.44, chi 0.45,
with conc declining for want of eligible null pairs (351, against the 1 000 the calibration
requires). The declined rung is **excluded from the median rather than counted at the old
default**: a declined calibration is missing data, and letting the incumbent value vote for its own
retention is not a measurement. Six values, so the median is the midpoint of 0.35 and 0.41.

The old `0.60` was not wrong so much as *differently strict on every corpus* — it admitted far
fewer than 1% of random unrelated pairs everywhere it was measured, which is exactly the
"`--threshold 0.60` is loose on 81 functions and strict on 8 000" problem *Calibration* exists to
name. `TestThresholdLadder` is the evidence that moving it is safe: on the cobra labels **every
metric is flat across the whole 0.30–0.60 range** (merge 4.5, refactor 13.7, fp 47.0, no
violations) while the candidate set grows 793 → 1 016. The threshold gates shape-channel admission
only, and the labeled pairs all reach the comparator through concept or call evidence regardless,
so the change buys recall at no measured labeled cost. Where it is visible is the small rungs:
conc's top ten used to bottom out on call-only pairs at code-shape 0.13–0.24 and now ends at
0.40–0.51.

**`--family-min` deliberately does *not* follow it, and stays `0.60`.** Under `--calibrate` it
does — `familyMinFor` moves the edge cut to the calibrated value — because that run has opted into
corpus-relative semantics for every "alike enough" in it. The static default is a different
question, because the two numbers are different *kinds* of number: `--threshold` is an admission
gate, where being generous costs compute and lets ranking sort it out, while `--family-min` is the
floor of a **guarantee the report prints** ("every pair >= 0.72 code-shape"). A cut at the 99th
percentile of random pairs would make that guarantee read "these functions are not quite random
with respect to each other", which is not a near-duplicate claim. Measured at 0.38 the census
degrades exactly as that argument predicts: moby goes 179 families / 636 functions to 670 / 1 554
with a **77-member** largest family and edge completion supplying 7 653 edges rather than 589, and
cobra's tightest family — the three `MarkFlags*` bodies at code-shape 1.00 — falls out of the
default top five, outranked by looser families whose evidence sums over more edges. `ForkShapeFloor`
stays pinned to it at 0.60 for the same reason.

`--struct-min` keeps its `0.0` default (off). Calibration derives it (0.30–0.44 across the ladder)
but it is a *selection* stage, and turning a filter on by default would drop pairs from every
report to no labeled benefit.

`hook-notify` (`agent` | `user` | `off`) is read only by `doppel hook stop` and has no flag — there
is no CLI surface a hook setting would belong to. `hook-probe` (`on` | `off`, default `off`) is read
only by `doppel hook post-edit`, for the same reason, and is likewise not in `Params`: whether an
edit gets probed has no bearing on what a run measures. It defaults off where `hook-notify`
defaults on because it decides whether an analysis runs at all — one `index()` per Edit/Write —
rather than who hears about one that runs anyway; this repository opts in. `format` (`text` or `json`) is a key like any
other. Every functional flag except `--config` has a
config key. Precedence: `applyConfig` only calls
`Flags().Set` when `!Flags().Changed(name)`, so explicit CLI flags always win over the file.
Unknown keys are ignored rather than rejected, so a stale config file does not break a run.

## Calibration

`internal/calibrate` answers "what does a random, unrelated pair score *here*", so a threshold can
be stated as a rate instead of a number. `--threshold 0.60` is loose on a corpus of 81 functions
and strict on one of 8000; "admit 1% of random pairs" means the same thing on both. **This is the
default** (`defaultCalibrateRate` = 0.01, in `cmd/config.go`): the three similarity floors are
corpus-derived unless someone pins one, because a fixed floor is an operating point calibrated for
somebody else's repo and no end user has a basis for moving it.

Measured at rate 0.01 **on the merged tree**, where the code-shape null is drawn against the
corpus-weighted WL Jaccard rather than the old token-3-gram one: threshold **0.33 prometheus,
0.35 hugo, 0.35 moby, 0.41 gin, 0.44 cobra, 0.45 chi**, with struct-min from 0.29 to 0.51. The
whole ladder sits *lower* than the fixed 0.60 and lower than the same measurement on the
pre-merge tool (which read 0.45 moby / 0.53 cobra), which is what a WL score distribution looks
like: a WL bag weights every shared label by corpus surprisal, so two unrelated bodies agree on
far less of what is being counted than two unrelated token bags did, and the 99th percentile of
the null moves down with it. Nothing here says the operating point is *better*; it says the same
question now has a different answer, and pinning the old numbers by hand would be answering the
old one.

**`--min-nodes` and calibration are separate knobs, and the merge made that visible.** Calibration
derives a *score* floor from the null distribution; `--min-nodes` (16, raised from 12 for the WL
shape channel) is an *eligibility* rule about which functions the channel indexes at all. Neither
subsumes the other — a corpus of accessors has a null distribution made of accessors, so a rate
would happily admit them — and the shape null is drawn over exactly the `--min-nodes`-eligible
units, so raising the floor shrinks the null population. On **conc** (81 functions) that is
decisive: too few eligible shape null pairs remain against the 1 000 the calibration needs (351
measured at floor 18), so calibration is **declined** and conc runs at the static fallbacks
(threshold 0.38, struct-min 0.0). At `--min-nodes 12` the same corpus calibrates to 0.85. That is the guard doing its job — eight samples above a 1% cut is not
a calibration — and it is stated on stderr, not silent. Whether 16 is right for a corpus that
small is a measurement question, not a merge question; the seam is here for it.

Mechanics, all deterministic by construction: each unit gets an identity hash (`package.name`,
its file **relative to the analysis root and slash-separated** — `parser.RelSlash(root, File)`,
the root arriving as `calibrate.Options.Root` — and an ordinal for a repeated name in one file;
never the line, which moves whenever code above it does); each unordered pair's priority is a splitmix of its two identities; the null is
the **bottom-k** sample — the 20 000 lowest-priority pairs (all of them when the population is
smaller), rejecting pairs `SameBuildUnit` refuses, like the pipeline does; pairs are scored in
ascending index order. Finding the bottom k scans every pair once against a cut near `k/total`,
doubled until enough survive — O(m²) mixes, 0.2s on moby, across cores.

**The identity hashed the walk's own path until it was found to be platform-dependent.**
`CodeUnit.File` is whatever `filepath.WalkDir` produced: backslash-separated on Windows, and
absolute when the root is given as an absolute path. Every identity moved with it, and with them
the sample, the quantile and the floors. At one commit and one pinned corpus, moby calibrated to
struct-min **0.30 on Linux and 0.31 on Windows**, gin to 0.49 and 0.47, doppel's own tree to 0.42
and 0.41. On one Windows machine gin read 0.47 at `.`, 0.49 under an absolute root and 0.48 as
`gin` from its parent. Every run was deterministic on its own platform, so CI's repeat-on-Linux
check passed, and Windows-generated examples kept conflicting with the bot's regenerations without
anything failing. Hashing `RelSlash` instead changes no string a Linux run at `.` hashed. Measured
by cross-compiling: Linux `--format json` is byte-identical before and after on gin, moby and
doppel's own tree. A Windows run now matches it byte for byte, all three root spellings agree,
and a Windows `task examples-check` reproduces all seven committed Linux reports.
`TestIdentityIgnoresPathSpelling` is the regression: its native-separator case can only fail on
Windows, which is why `go test` runs on every leg, and its absolute-root case fails everywhere.
`DefaultOptions` takes the root as an argument so no caller can leave it out. The bench passes its
corpus root, so its identities are now the CLI's. Before, it hashed absolute cache paths, so its
null sample depended on where the cache lived. On cobra the rounded floors happened to coincide
(0.44/0.52 before and after), but a threshold a bench run recorded before this change is a
property of the machine that took it.

**Bottom-k replaced a seeded LCG because the LCG made the operating point chaotic.** Its seed was
FNV-1a over *every* name and it drew positions in the canonical order, so adding any function — a
one-liner in an unrelated package — redrew all 20 000 null pairs, and the 0.01-rounded floors moved
on half of all additions. Measured on doppel's own tree over twelve additions (a third copy of a
helper, a novel body, a one-liner, each in four packages): the LCG moved threshold or struct-min on
**6 of 12**, dropping up to **130 of 1 840** reported pairs nobody touched (22 merge-worthy); bottom-k
moved them on **0 of 12** and dropped **none**. A pair's priority is a function of its two functions
alone, so an added function displaces the sample only where one of its own pairs outbids an
incumbent — about 2/m of it (`TestSampleStableUnderInsertion`). The switch itself is a one-time
redraw: moby 0.36/0.30 → 0.35/0.31, gin 0.41/0.49 → 0.40/0.47, cobra struct-min 0.53 → 0.52, the
other four rungs unchanged; the cobra golden scorecard stays green. Those "after" values are
exactly the Windows readings under the backslash identity described above, and the Linux-generated
examples have read moby 0.35/0.30 and gin 0.40/0.49 since. That is what every platform reads now. The **code-shape null** is drawn over `--min-nodes`-eligible units — the shape channel's own
gate — and scored with `fingerprint.SimilarityWith`; the **overlap null** is drawn over all units
and scored with the run's own corpus-weighted comparator. Each threshold is the nearest-rank upper
quantile at `1 − rate` (a score some null pair actually had, never an interpolation), **rounded up
to 0.01** so the printed value is the used value and the admitted null fraction is at most the
rate. Below 1 000 eligible null pairs the calibration is **declined** and the defaults are kept —
eight samples above a 1% cut is not a calibration — and stderr says so.

When applied, `p.Threshold` and `p.StructMin` are replaced and the fork floor
(`analyzer.ClassifyPairWith`) and family edge cut (`familyMinFor`) follow the calibrated
code-shape value, so every "alike enough" in the run is one number. The effective values travel in
`Params` and therefore in `snapshot.Params` (which also records the rate, `calibrate`): a snapshot
compares on what was actually used, and a calibrated run against an uncalibrated baseline is
incomparable, correctly. Calibration **replaces both thresholds unconditionally** — `applyConfig`
sets flags through `Flags().Set`, which marks them Changed, so "explicit flag wins" is not
honestly implementable once a config has applied, and a half-calibrated run is the mixed question
Params equality exists to forbid. `doppel query` does not calibrate (it stops at `index()`), so it
alone still runs at the fixed 0.60.

**Opting out is all-or-nothing, and by design.** `calibrationOptOut` (`cmd/config.go`, called from
both `PreRunE`s after `applyConfig`) turns calibration off for the whole run when `--threshold`,
`--struct-min` or `--family-min` is `Changed` and `--calibrate` is not. Without it a default-on
calibration would accept an explicit `--threshold` and then silently discard it. Reading `Changed`
rather than the values is what makes it run *after* `applyConfig`, and that ordering is
load-bearing in the useful direction: config keys are applied through `Flags().Set`, which marks
them Changed, so **an existing `.doppel.json` pinning `threshold` or `struct-min` keeps its
behaviour byte-for-byte** and only a config naming `calibrate` opts back in. Verified: `analyze`
under `--calibrate 0`, under an explicit `--threshold 0.60`, and under a config pinning
`threshold` each reproduce the pre-change `--format json` byte-for-byte on a fixed tree.

The stderr calibration line is now part of **default** output — it was previously suppressed to
keep the default byte-identical, and that reason is gone. Printing it is the point: the operating
point is the first thing a reader needs when it is no longer a constant.

On cobra's golden labels calibration is neutral at every rate from 0.005 to 0.05: the retrieved
set grows from 816 to 1 029 candidates and the overlap gate keeps between 83 and 384 of them,
without a single labeled pair changing rank (`TestCalibrate`, guard `DOPPEL_BENCH_CALIBRATE=1`).
That is the evidence that calibration changes *what is admitted and shown*, not the ordering —
which is what made it safe to default on.

**Where it pays is the corpora the fixed floor got wrong, and doppel is not one of them.** On this
repo the derived floor lands just under the fixed 0.60 (0.48 at the time of writing; it moves as
the corpus does, which is the point) and the top 20 comes out **identical** to the fixed-threshold
run, pair for pair — 0.60 was already about right here, so calibration correctly changes nothing.
Re-check it with `doppel analyze . --format json` against `--calibrate 0` rather than trusting the
number above, which is exactly as stable as this repo is. conc is the opposite end and the real
argument: at
a fixed 0.60 its report is ten pairs of which seven are one-line builder methods,
`WithMaxGoroutines` alone four times over. Calibration measures that looking alike is *normal* in
that corpus, puts the floor at 0.85, and what surfaces instead is the `Go` methods across pool
types, `addErr` beside `resultAggregator.add`, and the `panics.Catcher` trio. Same rate, opposite
effect, because the two corpora genuinely differ — which is the whole claim. The gin/chi labels
are still what would turn a direction into a verdict.

**The `--struct-min` change is the largest behavioural one here.** Its flag default is `0.0`,
meaning no overlap filter ran at all by default; calibration gives it a real value (0.29–0.51
measured across the pinned ladder), so pairs are now dropped that previously reached the
report. That is the intended behaviour — 0.4 is what the config example and the merge gate always
suggested — but it is the thing to look at first in a regenerated example.

## Impact measurement and the Claude Code plugin

`internal/snapshot` gives the tool the one noun it lacked: a **run**. `comparator` compares two
functions, `analyzer` compares two fingerprints, `reporter` renders one result — nothing could
compare two *analyses*. A `Snapshot` is one run reduced to comparable plain data, `Diff` produces a
`Delta` from two of them, and `doppel hook` wires both to Claude Code.

Four rules hold the schema together. The first three exist because breaking them produces a
confidently wrong answer rather than a missing one; the fourth is what keeps the file small enough
to rewrite on every turn:

- **No maps, no wall-clock, no absolute paths.** Every map is flattened into a sorted slice before it
  reaches JSON, and unit paths are stored relative to the analysis root and slash-separated. A
  timestamp or an absolute root inside a `Snapshot` would break byte-identical reproducibility the
  moment `--format json` exists, so both live in the baseline file wrapper in `cmd/hook.go`, where
  nothing compares them. `TestSchemaHasNoMaps` enforces the first rule by reflection.
  Path normalisation is what lets a hook run rooted at an absolute cwd be compared to
  `doppel analyze .` at all.
- **Identity, never position.** Units are keyed by `package.Name`, disambiguated with `@file` when
  that collides (`init`, or two directories sharing a package clause). Pair sides are ordered by
  name, *not* by the `AIdx`/`BIdx` order `FindSimilar` emits — those are file-walk positions and
  shift the moment a file is added, which would reorder the whole pair list in a diff for no reason
  anyone caused.
- **Hooks diff the full candidate set.** `hookParams` honours the `.doppel.json` keys that define the
  *corpus* (`threshold`, `min-nodes`, `channel-k`, `tests`, `generated`) and overrides the ones that only decide
  what gets *shown* (`top`, `max-per-func`, `struct-min`). A pair that fell past rank 20 has not
  changed; reporting it as a session's impact would be a lie.
- **Only what a consumer reads is stored.** `Schema` 2 dropped every field nothing read back:
  `Unit.Qualified`/`Exported`/`Receiver`/`Nodes`/`Callers`/`Callees`, and on `Pair` the four
  `fingerprint.Breakdown` components and the evidence `Reasons`. The text report renders both of
  those straight off `analyzer.SimilarPair` and never through a snapshot, so they were write-only
  — and `Reasons`, free-text English restating counts, was a *quarter* of a baseline's bytes.
  Removing them cut a 280-function baseline from 461KB to 189KB (59%). `Unit.Role` is the one
  deliberate exception: no internal consumer reads it either, but the `--format` row in `README.md`
  documents it as part of the `--format json` payload, so it stays until that promise changes.
  Anything added back needs a reader, or it is weight in a file the Stop hook rewrites every turn.
  `Schema` 3 added no field: it changed what `Pair.MergeWorthy` asserts (the shape floor). A
  meaning change with no shape change is exactly what the version exists for — the two files would
  otherwise compare cleanly and report a merge-worthy drop nobody caused.

  **5 and 6 were assigned twice.** Two development lines diverged for a while and neither knew
  about the other, so a file claiming `"schema": 5` could have been written by either. On the
  *shape* line 5 changed what `Score` means and 6 moved shape retrieval to WL labels; on the
  *concept* line 5 replaced the tag list with graded concept memberships. Both narratives are kept
  below, and both are kept in the `Schema` const's own doc comment, because a reader holding an old
  baseline needs to know the number is ambiguous. **`Schema` 7 is the reconciliation** — the first
  version carrying both worlds, and the first whose number means exactly one thing. Nothing was
  dropped from either line: 7 has `RuleSet`, `Labels`, `Unit.WL`, `Pair.Containment`,
  `Pair.Explain` and `CorpusMetrics` from one, and graded `Unit.Concepts` plus `UnusedSeeds` from
  the other. The bump is not cosmetic even for someone who has both halves: a baseline written by
  either predecessor is missing half of what 7 records, and the missing halves are exactly the
  corpus-relative ones a diff must never guess at.

  **And then 6 was assigned a third time**, on the *language* line, where it added
  `Params.Languages` — which languages a run read decides what the corpus *is*, so it sits with
  `TestsMode` and `Generated` among the parameters that make two runs comparable, and a schema-5
  baseline records no language at all. `Params` gained an explicit `Equal` in the same change: a
  slice field stopped `==` from compiling, and joining the list into one string to keep the
  operator would have hidden a real fact behind a convenience. **`Schema` 8 is the second
  reconciliation**, and unlike 7 it is a numbering bump rather than a metric one. Nothing a
  snapshot stores changed meaning: moving the WL bag onto the neutral IR was arranged to leave the
  label vocabulary exactly where it was — same `label_0` names, same recurrence, same canonical
  tree — and verified byte-identical over all seven pinned corpora, so a schema-7 `Unit.WL` and a
  schema-8 one over the same Go body are the same bag. 8 exists because `Params` gained
  `Languages`, which a schema-7 baseline cannot supply and this run must not invent.

  **`Schema` 10 is a shape bump.** `Pair` gained the concept views — `viewShape`,
  `viewCorpus`, `viewFeature`, `viewAInB`, `viewBInA`, `viewsDisagree` — which are annotations in
  the sense `Containment` and `Explain` are (reported, rounded to two decimals like `Concept.Conf`,
  never diffed; `TestDiffIgnoresViews` pins it) and are every one of them corpus-relative, since the
  vocabulary they read is learned per run, so a schema-9 baseline cannot supply them. The three
  feature-side numbers are `-1` when the run measured no feature view (nil evidence, or a scorer
  with no vocabulary table): an unmeasured view is not a zero, and the `dashboard.Unit.Fit`
  precedent already used the same sentinel. Nothing a schema-9 snapshot stores changed meaning:
  the composite's `exhibits` slot still reads the corpus view (see *Concept views* for the
  measurement that kept it there), so `overlap` and `mergeWorthy` are the numbers they were.

  **`Schema` 11 adds `Params.Exclude`**, and it is the language line's bump one level out. Which
  directories a walk skipped decides what the corpus *is* — a run that read a repository's
  `node_modules` and one that did not counted different dfs, learned a different vocabulary and
  scored every pair against a different population — so it sits beside `Languages` among the
  parameters that make two runs comparable. A schema-10 baseline records no exclusions, and
  defaulting it to "none configured" would assert something the older run never stated.
  `DefaultExcludes` is deliberately not recorded: it is a property of the build, like the
  registered frontend set, and a baseline already refuses across builds. `Params.Equal` gained
  `sameStrings`, the slice comparison `Languages` had inline, rather than a second copy of it.

  **`Schema` 12 is a meaning bump, like 3.** `Unit.Key` was documented as corpus-unique and was
  not: `@file` disambiguates a name across files, but two same-named declarations in *one* file
  — `init`, which Go allows repeatedly, and functions the lexical frontend finds in a bundled
  script — shared a key. hugo had 31 such keys (one is the two `init`s in
  `config/configLoader.go`, the rest mostly a minified KaTeX bundle) and prometheus 8. The second
  and later declarations of a name in a file now take an ordinal in declaration order
  (`config.init@config/configLoader.go#2`); the first keeps the plain `@file` key, so no key that
  was already unique moved — measured: the other five rungs are byte-identical, and hugo and
  prometheus differ only in those keys. A schema-11 baseline holds the collapsed key, so against
  it every such function would read as added by a session that never touched it.

  **`Schema` 13 is a meaning bump too**, and changes no field: it changes what a type *is*. The
  Go frontend renders a function-typed parameter or result without the names inside it (see
  *Fingerprint scoring*), so `Fingerprint.Types` moves for every function whose signature
  carries a named function type — 70 of moby's 7 658, 125 of hugo's 5 737. `Digest` hashes
  `Types`, so against a schema-12 baseline each would read as edited by a session that never
  touched it, and `Pair.Score` moves for every pair one of them is in.

  **`Schema` 14 adds `Pair.Kind`** (and `Drift.Kind`, the head run's), the pair kind name. It
  annotates like `Explain` and is never diffed, but the agent-facing hook digests read it (see
  *Pair kinds*), and a schema-13 baseline would have them read every pair as a candidate merge.

  **`Schema` 15 is a meaning bump** and changes no field. It changes what `Pair.Score` means for
  a language the lexical frontend reads. Code-shape used to score that frontend's unread types
  and lost nesting as agreement, and now leaves them out (see *Unmeasured components are left
  out*). Go scores are bit-identical. Against a schema-14 baseline every non-Go pair would
  read as drifted by a session that never touched it.

  **`Schema` 16 adds `Pair.NamedShape`**, a shape bump like 10's. It is an annotation in the sense
  `Containment` is: reported, rounded to two decimals, never diffed (`TestDiffIgnoresNamedShape`),
  and `-1` where the run did not measure it, which is every hook baseline. A schema-15 file has no
  such field, and reading its absence as 0 would say two bodies share no named structure. The same
  bump covers the mirror kind's wider reach: `Pair.Kind` keeps its shape, and which pairs carry
  `mirror operations` does not.

  `Schema` 5 (shape line) was the same kind of bump as 3, one step further: `Pair.Score` changed metric (token shingles → corpus-weighted WL
  Jaccard) *and* became corpus-relative, so a schema-4 baseline and a schema-5 run would disagree
  about pairs nobody edited. It also added `Containment`, which earns its bytes the way rule four
  requires: containment is reported on every pair in all four output formats now, and
  `--format json` is the machine-readable form of that same report, so the field has a reader
  rather than being write-only. `Schema` 6 (shape line) is four
  changes shipped as one bump. The shape retrieval channel indexes WL labels instead of the pattern
  multiset, so a schema-5 baseline and a schema-6 run hold *different candidate sets* — pairs appear
  and vanish with neither body touched, which is exactly the movement `Attributable` exists to avoid
  claiming, and unlike a top-K budget shift it is systematic rather than incidental, so the honest
  result is incomparability rather than a delta. The same bump adds
  `Unit.WL` — every unit's Weisfeiler-Lehman label bag — and `Snapshot.RuleSet` (`canon.Version`,
  recorded once per run rather than per unit, since every unit in a run shares one canonicalizer).
  The bag's encoding is not a plain per-unit delta-varint of raw labels: a WL label is an FNV hash,
  essentially a uniform random 64-bit value, so the gap between two labels in one function's own
  small bag is itself close to the full 64-bit range — sorting cannot cluster values that were
  never clustered — and measured naively this put moby's `--format json` at just over 5x its
  schema-5 size. `internal/fingerprint/wlcodec.go` instead builds one corpus-wide dictionary of
  every distinct label the run's bags carry (`Snapshot.Labels`, via `EncodeLabelDict` — 131,350
  entries behind 648,305 total bag occurrences on moby, a ~4.9x reduction before a byte is counted,
  because the same structural labels recur across many functions) and encodes each `Unit.WL`
  as delta-varint over that dictionary's *positions*, not the raw hashes (`EncodeWLBagIndexed`) —
  positions range over the dictionary's size rather than 2^64, so they compress far more tightly.
  base64.RawStdEncoding throughout — picked once, documented, fixed forever. Measured end to end:
  moby's `--format json` is 5,877,513 bytes against a schema-5 baseline of 2,077,641 — 2.83x,
  inside the `<3x` budget; the baseline-wrapper file (pretty-printed) is 1.60x. Both fields earn
  their bytes the way rule four requires: the bag is what lets a consumer of `--format json` or a
  session baseline recompute the WL Jaccard and Containment components of a stored pair from
  stored data alone, rather than only reading the two floats the pipeline already produced —
  `fingerprint.WLOverlap` (a thin export of the same `wlOverlap` the pipeline calls) plus a
  `LabelIDF` rebuilt with `fingerprint.LabelWeights` over every decoded bag in the snapshot's own
  `Units` is that computation, and the round trip is exact because that population is exactly what
  the live run's `res.WL` was built from. RuleSet is what makes a canon rule-set change an
  incomparability result instead of silent drift: adding or changing a canonicalization rule moves
  every WL label a body produces, which is the schema-4-vs-5 failure one layer lower — the same two untouched functions
  scoring a different WL Jaccard and Containment under two rule sets — so `Diff` refuses across it
  exactly like Schema, Doppel and Ontology. Score itself still cannot be recomputed from a
  snapshot: Flow, Depth and Signature are not stored (no reader needs them back), so the bag only
  ever reconstructs the WL component and Containment, never the four-term composite.

  `Schema` 5 (concept line) replaced `Unit.Patterns []string` with graded `Unit.Concepts`
  (confidence rounded to two decimals — the Stop hook rewrites this file every turn and full float
  precision is bytes of noise) and added `UnusedSeeds`. A schema-4 baseline's tags are names from a
  vocabulary that no longer exists: they would not fail to compare, they would silently match
  nothing. Both fields survive unchanged into 7.

  **`Diff`'s incomparability reasons are the union of both lines' refusal conditions**, which is
  the only safe resolution: each line refused for something the other could not see. A diff is
  declined when `Schema`, `Doppel`, `Ontology`, `RuleSet` or `Params` differ. `RuleSet` is the
  shape line's contribution and it is not implied by any of the others — a canonicalization rule
  can change with the doppel build string unstamped (see the `(devel)` trap below), and it moves
  every WL label two untouched bodies produce.

**What a delta may and may not claim.** `UnitsAdded`, `UnitsRemoved` and `BodiesChanged` are solid:
they come from names and from `Digest`, an FNV-1a hash of the unit's own fingerprint, so nothing
outside a function can move them. Pair changes are one tier down and each carries an `Attributable`
bit, because retrieval keeps a bounded top-K per function and a pair can enter or leave the candidate
set without either side being touched. Everything else corpus-relative — role changes, caller/callee
counts, overlap movement, tag totals — is deliberately **absent from `Delta`**: those move when code
nobody touched moves, and reporting them would blame a session for something it did not do.

Incomparability is a result, not an error. A mismatched schema, doppel build, ontology version,
canon rule-set version or param set means the two runs measured different questions, so `Diff` sets `Comparable=false` with a
reason rather than returning a partial delta.

**The hook contract**, in `cmd/hook.go`:

- All four subcommands read the hook payload on stdin and write a hook response on stdout. **None ever
  exits non-zero or writes to stderr** — every failure path ends at `emitNothing`. A SessionStart
  hook's stderr surfaces to the user as a broken-tool notice, and blocking a session over a
  measurement would be indefensible. **An unknown subcommand is silent too**: `hookCmd` has a
  `RunE` that emits nothing and accepts unknown flags, because without one cobra answers
  `doppel hook <name-this-build-lacks>` with usage text on stdout, which the harness hands the
  model. A binary older than the plugin did exactly that 414 times in 40 sessions.
- **Every hook subcommand measures at one operating point, derived once.** `hookParams` sets
  `Calibrate` to the same 0.01 default and `NoOverlapFilter: true`; `session-start` derives the
  thresholds and they land in the baseline's `snapshot.Params`, and `stop` / `user-prompt` supply
  them back through `pinThresholds` (`Params.Pinned` skips the derivation). Recalibrating per turn
  is what this avoids: the session is editing the corpus, so the null distribution moves, a
  threshold shifts by a hundredth, `Params` compare unequal and the Stop hook goes silent for a
  turn nothing was wrong with. A nil baseline means derive, and only session start reaches it
  with one: `stop` and `user-prompt` both return before that point when there is no baseline.

  **The analysis those three run has 30 seconds** (`hookDeadline`, in `snapshotAt` over `within`,
  which `post-edit` runs its probe under too). It had no limit but the plugin's 120, and a session
  opened on a folder that holds many repositories spent all of them before its first reply: 20
  session starts out of 20 in a month, for nothing, since a killed hook records no baseline. Of
  1 065 session starts that did finish, nine took longer than 30 seconds. The price is a very large
  repository: one of 49 000 functions takes 60 seconds here, and its sessions run without doppel.
  `user-prompt` needs a baseline for the same reason: a tree session-start gave up on would
  otherwise be analysed to the deadline again on every prompt that names a path.

  `Params.NoOverlapFilter` exists because calibration derives an overlap floor as well as a
  code-shape one, and a hook run must not gain one: it diffs the **full** candidate set, and
  `StructMin` zero is how it says so. It is not a half-calibrated run — there is no overlap gate
  at all, and the recorded `StructMin` is 0, so two runs still agree exactly when they measured
  the same thing.

  `hookParams` also sets `NoNamedShape`: no digest shows a pair's named-shape, so no hook builds
  the index behind it, and a hook run costs what it did before the number existed
  (`TestHookParamsSkipNamedShape`). It is not in `snapshot.Params`, like `Debug`.
- `session-start` emits `additionalContext` (the corpus concept inventory — deliberately only
  what is session-stable: concept member counts, the seeds this corpus grew no practice for, roles,
  one pair-count line; per-target findings live in the two hooks below, where a target exists) and writes the baseline **only if one does
  not already exist**. SessionStart also fires on resume and after compaction; re-recording then
  would silently move the origin mid-session.
- `user-prompt` (UserPromptSubmit) scopes the corpus's duplication facts to the packages the
  prompt names **by path** — a token with a `/` or `\`, `@` optional, never a URL, confirmed
  against the corpus, capped at 3 in first-mention order (multi-matches resolved in sorted order;
  map order deciding who wins the cap would break run-to-run stability). It emits **one line per
  package**: the function count, the merge-worthy pairs inside it and the ones connecting it
  elsewhere. A prompt with no path in it ends before any analysis, and a path that names nothing
  analyzed says nothing.

  **It was quieted on a measurement of what agents did with it.** Over a month of transcripts
  (Oct 9 – Nov 18, 2026, 599 firings) it was 44% of all the text doppel put in front of an agent,
  and none of its 827 listed pairs was acted on. Three changes followed. **Bare package names
  stopped counting**: they are ordinary words, and it fired 88 times on `git` and 62 on `main`.
  **Harness envelopes are cut out before the prompt is read** (`<task-notification>`,
  `<agent-message>`, `<cross-session-message>`, `<system-reminder>`, `typedText` in
  `cmd/scope.go`): UserPromptSubmit fires on background-task completions and other sessions'
  messages too, and 17% of firings were one. **The pair list became a count**, because the pairs
  themselves are what the pre-edit and post-edit hooks name once a file in the package is touched.
- `pre-tool` (PreToolUse, matched on `Edit|Write`) advises on the merge-worthy twins of the file
  about to be edited, from the **session-start baseline**, labeled "as of session start". This is
  a deliberate widening of the baseline's role — fact sheet as well as measurement origin — with
  the original boundary intact: `analyze` never reads it and no pipeline stage is ever skipped
  because it exists; the advisory is not a pipeline, and recomputing instead would cost a full
  analysis per edit. **Advisory-only, permanently**: `additionalContext` is emitted,
  `permissionDecision` never is — a blocking dedupe hook misfiring on a genuine near-duplicate
  (exactly what it fires on) would be worse than none. An `Advised` ledger in the baseline
  wrapper (same mechanism as `Reported`) makes each file's advisory fire once per session.
- `post-edit` (PostToolUse, matched on `Edit|Write|MultiEdit`, opt-in via `hook-probe: on`)
  probes every function the edited file now holds whose key is absent from the session baseline
  or whose `Digest` moved, against the corpus **as it stands after the edit**, and names the near
  duplicates in `additionalContext`. After rather than before, because before the edit the file on
  disk still holds the old body and a changed function's nearest match is its own former self;
  after it, a plain `index()` reads the true post-edit corpus and `retriever.Probe` accepts any
  unit index, so no pipeline stage changed. `probeMatches` (in `cmd/query.go`) is the per-probe
  retrieval `doppel query` runs — one function, both callers — and `doppel query`'s output was
  verified byte-identical across the extraction.

  What fires: a match at code-shape >= `postEditShapeFloor` (0.60, `analyzer.ForkShapeFloor` —
  the family/fork guarantee floor; the calibrated threshold is the 99th percentile of *random*
  pairs, a fine admission gate and far too weak a claim to interrupt an edit with), that was **not
  already a pair in the baseline** (`pre-tool` covered those, and the session did not create
  them). `init`, and `main` in package `main`, are never probed or matched: Go code cannot refer to
  either, so "reuse it" is impossible, and flag-registering `init`s were the largest noise class in
  the replay. Pair kinds annotate (`analyzer.ClassifyPairIn`, same context as the pipeline) and
  never filter. The note is at most three matches per probe and closes with one sentence: reuse or
  extend it, or say in one line why not.

  It is the one hook that catches what the merge-worthy gate cannot: a cross-package copy of a
  shared helper (the `subsystem copies` kind) shares no callers and no package with the original
  by construction, so the Stop hook's `Notable` bar — merge-worthy pairs only — never sees it.

  The ledger is the baseline's `Reported`, with two keys per finding shown: `probe:<probe>|<match>`
  and the Stop hook's own `new:<A>|<B>`. A match is skipped when **either** is present, so a pair
  is said once per session whichever side was probed, and the end-of-turn note does not repeat
  it. The baseline is re-read immediately before the ledger write, so a concurrent hook's ledger
  entries are not dropped by this one's. Like `pre-tool` it needs a baseline (no baseline, no
  "before", silence) and pins its operating point from it; `index()` runs under a 20-second
  deadline (`postEditDeadline`, under the plugin's 30) and an expired or panicking probe emits
  nothing. A file no frontend reads, a `_test.go` file outside the population, or a file that does
  not parse mid-edit all end silent before or after the index.

  **Measured before the floor was fixed** — `scripts/postedit-replay.sh`, one session per
  non-merge commit (baseline at the parent, every added/modified non-test Go file as one edit):

  | history | file-edits | fire at 0.50 | **at 0.60** | at 0.70 | at 0.90 | latency mean / max |
  | --- | --- | --- | --- | --- | --- | --- |
  | cobra, last 200 commits (95 with Go edits) | 185 | 3.2% | **2.7%** | 1.6% | 1.6% | 0.8s / 4.6s |
  | doppel, last 161 commits (109 with Go edits) | 483 | 20.5% | **14.5%** | 9.5% | 7.5% | 0.9s / 5.0s |
  | moby, last 25 commits | 126 | 0.8% | **0.8%** | 0.8% | 0.8% | 3–5s / 11.5s |

  Rates are after the two rules the first doppel run motivated (no `init`/`main`; a pair said once
  per session). The doppel rate is high because doppel's history *is* that duplication: at 0.60 the
  hook re-finds, at the commit that wrote them, the clones this file later records as consolidated —
  `relSlash`, `shouldSkipDir`/`skipDir`, `printType`, `derivedConcepts`, `validate*Mode`,
  `qualifiedName`, the `sortedKeys` family. Precision, read by hand and rough: above 0.70 about
  three findings in four are real copies, and most of the rest already carry a `thin wrappers`,
  `interface implementations` or `mirror operations` kind saying what they are; the 0.60-0.70
  band reads about one in three — but it holds `lexicon.upperQuantile ↔ calibrate.Quantile` (0.68)
  and `identity.WriteJSONDelta ↔ reporter.encodeJSON` (0.69), both documented here as genuine
  local copies and both `subsystem copies`, the class the hook exists for. On cobra every firing
  that meets a hand label is a true match (the `MarkFlags*` merges, the `validate*FlagGroups` and
  `stripFlags`/`argsMinusFirstX` refactors) and no labelled false positive fires. So 0.60 is kept,
  and 0.70 is the one-constant alternative if the doppel rate proves too chatty in practice.

  **The cost is `index()`, not the probes**, and it is why the hook is opt-in. Profiled on a slow
  moby edit: ~0.4s of probing inside a ~5s run, the rest parse and corpus build under heavy GC.
  `retriever.Prober` (the three indexes `Probe` builds, held across the probes of one edit —
  `Probe` is `NewProber(...).Probe`, verified equal by `TestProberReuseMatchesIndependentProbes`)
  keeps a many-function Write from paying the index build per function, and `walkSkips` answers an
  edit under `vendor/` or any directory the walk skips without indexing at all.
- Both digests rank the pairs they have room to print by **corroborated evidence**,
  `shape x overlap` (`impactKey` in `reporter`), then shape, then names. Not by overlap, and not by
  the merge-worthy flag: shared context favours same-package siblings by construction, so overlap
  alone promotes intentional variants over cross-package copy-paste, and the flag is a boolean over
  a continuum that cannot separate a pair three signals past the gate from one barely over it. The
  flag stays on the rendered line. This is presentation only — `snapshot.Diff`'s own total order
  (attributable, merge-worthy, score) is untouched, and nothing here feeds a score.
- **The user's `stop` digest leads with the delta report** — the identity classification since
  the baseline, then the pairs those changes created or dissolved, each line carrying its stored
  `explain:` sentence. See *The delta report* below for the model. **The agent note does not carry
  it**; it carries the classification as a label on each pair side instead
  (`svc.Clip [unchanged] <-> svc.Trim [new]`, `AgentDeltaDigest`). What belongs here is where the
  line was drawn:

  **The classification never buys a model turn.** `reporter.Notable` alone decides whether
  `additionalContext` is emitted. A rename with no pair consequence is a fact about code the model
  just wrote and the user digest already carries; paying a turn to restate it would make the
  feature hostile. What the classification buys, *once a notable finding has already justified the
  note*, is attribution: which side of each pair the session wrote. `AgentDeltaDigest` returns ""
  for an empty `notable` list however much the delta found.

  **It used to lead the agent note too, and was measured out of it.** Over a month of transcripts
  (Oct 9 – Nov 18, 2026, 250 Stop notes) the scoreboard and the first few classified functions and
  created pairs were 55% of the text Stop notes put in front of an agent, and no agent acted on
  anything that section listed. The label says the one thing it was there for in a word, at the
  place it is read, and it names the shape most of the merges agents made had: a new function
  beside an unchanged one. The section's own ledger keys (`class:`, `created:`, `dissolved:`) went
  with it, so the `Reported` ledger holds only the notable findings' keys. The user digest is
  deliberately not ledgered: it lets the turn end, and it is a cumulative statement of where the
  session stands rather than a feed.

  **`identityDelta` in `cmd/hook.go` recovers.** An error (a corrupt WL codec) and a panic both
  degrade to no delta section, never to a non-zero exit or a byte on stderr. The identity pass can
  only *refuse* on schema or rule set, both of which `snapshot.Diff` refuses on first, so the
  refusal path is unreachable from the hook and the error path is the one that matters.

  **`SessionDigest` composes and truncates once.** Two finished digests concatenated would bound
  each half at `digestMaxChars` and the sum at twice it, past what the harness carries — so
  `ImpactDigest` was split into `impactBody` plus the truncation, and nothing was re-rendered. It
  returns "" exactly when `ImpactDigest` would: every class but `unchanged` moves a key or a digest,
  so an identity finding always implies a non-empty `snapshot.Delta` and the impact half is the
  stricter emptiness test.
- `stop` emits `systemMessage` to the user and, under `hook-notify: agent` (the default),
  `additionalContext` to the model. **`additionalContext` on a Stop hook continues the turn** —
  verified against the shipped Claude Code binary, because the public docs do not document Stop's
  decision-control fields at all. The hook's message is appended to the same list the harness
  returns as `blockingErrors`, and a non-empty list re-enters the query loop
  (`transition: {reason: "stop_hook_blocking"}`). There is no way to put text in the model's
  context from a Stop hook without the agent working again.

  Four things make that affordable, and removing any one of them makes the feature hostile:

  1. **The `stop_hook_active` guard.** The harness sets it on the re-entry; `runHookStop` returns
     before any analysis when it is true. Without it the turn never ends until Claude Code
     overrides it with a warning (`CLAUDE_CODE_STOP_HOOK_BLOCK_CAP`). It also spares a second full
     pipeline run per reported turn.
  2. **`reporter.Notable`, a much higher bar than the user digest's.** Two kinds only: a new
     merge-worthy attributable pair at code-shape `analyzer.ForkShapeFloor` (0.60) or above, and an
     existing pair with an edited side whose code-shape **rose across** that floor by at least
     `notableDrift` (0.05) — an edit that turned two functions into copies. Attribution gates both,
     and measurement proved it must: merge-worthiness is corpus-weighted, so adding two functions
     anywhere nudges untouched pairs across the 0.4 boundary. The floor is the post-edit floor,
     not the merge-worthy gate's 0.40: over a weekend of real sessions (61 sessions, 66 agent
     notes) the pairs that gate let through had a median shape of 0.49, which agents rejected
     almost without exception ("both open a handle", "both print a table"); the two notes an agent
     acted on read 0.56 and above. The user digest keeps the gate alone, because it does not cost a
     turn. A pair whose kind says it is not a merge (`analyzer.NotAMerge`) is left out as well —
     see *Pair kinds*.

     **Movement in any other direction was measured out.** Four more line types used to qualify:
     a shape that fell, a pair that stopped being merge-worthy, a pair that crossed the gate on
     context alone, and a shape that rose while already above the floor. Over a month of
     transcripts (Oct 9 – Nov 18, 2026) they were 102 of 802 Stop lines and bought one deferred
     merge between them, and 42 of 250 notes held nothing else, each one a continued turn. The
     rising-across-the-floor lines, 20 of them, carried a merge and a deferral, which is why
     that kind alone was kept. A pair getting less alike is good news the user digest still
     carries.
  3. **The `Reported` ledger** in the baseline wrapper. A delta is cumulative against the
     session-start origin, so an unremembered finding is re-reported — and re-continues the turn —
     every turn thereafter. The ledger rides in the baseline file rather than a second one, and
     never touches its `Snapshot`. **A backlog is said once**: `AgentDigest` prints up to
     `maxAgentListed` (10) lines and a count of the rest, and returns the *whole* list for the
     ledger. It used to return only what it printed, so that nothing merely counted was retired
     unseen; measured, that was a drip-feed — a 28-finding backlog came out three per turn
     (28 → 25 → 23 → 20 …), each three continuing the turn again. Nothing is lost to the user,
     whose digest and impact file still carry the whole delta.
  4. **The baseline follows the branch** (`followHead`, `cmd/hookgit.go`). Agents move the branch
     under a session — a rebase onto main, a merge of origin/main, a fast-forward, a branch
     switch — and every function that arrives that way reads as the session's work. The
     `Attributable` bit cannot see it, since those functions really did change in the tree, and it
     was **34 of 66** agent notes over that weekend, each a continued turn spent saying "that
     isn't mine". The baseline wrapper records `Head`; at Stop, a HEAD that moved by anything other
     than the session's own commits **re-baselines silently** at the current tree, carrying both
     ledgers over. The session's own commits are recognised without reading history as evidence:
     they extend the old HEAD linearly (`merge-base --is-ancestor`), contain no merge commit, were
     both authored and committed after the baseline's `CreatedAt`, and by the local `user.email` —
     a squash-merged PR pulled down is committed by the forge. Then only `Head` moves. The author
     date is the check that sees replayed work: a cherry-pick, `git am` or rebase of commits
     written earlier commits them again now, by the local identity, and keeps only the author
     date. It was added after a rebase session reset to the main branch and cherry-picked a
     branch written eight days earlier: all four findings in its Stop note were that branch's
     work, a consolidation already done among them. A rebase of the session's own commits keeps
     their author dates, which are after the baseline, so it still reads as the session's. The
     rules lean towards "moved", the cheap direction: re-baselining forgets session work not yet
     reported, while not re-baselining blames the session for someone else's code on every
     following turn. The author date pays that price in two places — amending a commit written
     before the session reads as moved, and so does rewriting the session's own commits after an
     earlier re-baseline moved `CreatedAt` past them. Any git failure answers "unknown" and keeps
     the old behaviour. Three cases it does not reach: an uncommitted change by another actor in
     the same tree (a user editing beside the agent), read-only sessions on another repository that
     saw edits at an unmoved HEAD — not yet explained — and an analysis that reads the tree while a
     merge is still writing it, before HEAD moves, which costs one wrong note and is re-baselined
     on the next turn.

     **HEAD is read before the analysis and again after it** (`snapshotAtHead`), and a Stop whose
     HEAD moved in between is silent and leaves the baseline alone. Read only afterwards, as it was,
     a merge landing in the background while the analysis ran filed the tree from *before* the merge
     under the commit *after* it. HEAD then matched on every later turn, so nothing could correct it,
     and everything the merge brought in read as the session's work until the session ended. Two
     notes in one morning were that, and both stored baselines lacked a function their recorded
     commit holds. `session-start` reads HEAD first for the same reason and keeps its snapshot
     either way, since a session with no baseline has no hooks at all: the older commit is the safe
     one to record, because the next Stop then sees HEAD elsewhere and judges the move.

     This is the module's one use of git, and it reads one fact: which commit the tree sits on.
     `doppel verdict` reads the same fact to record which tree a decision was made on, and
     nothing reads it back into a score. It reads one more fact about where trees are, never
     what happened in them: which checkout is the repository's main one (`git worktree list`),
     which is where the verdicts file every worktree shares lives.
     It is not history as evidence — no score, ranking or annotation reads it — but a validity
     check on the measurement origin, the way `Params` equality is. Widening it to anything that
     feeds a score is a design change.

  `hook-notify` (`agent` | `user` | `off`) is the escape hatch; `user` is the pre-existing
  behaviour exactly. It is deliberately **not** in `Params`, because who gets told has no bearing
  on what was measured and must not invalidate a baseline.
- The session id is **hashed, not validated**, to build the baseline path. Against a fixed-length hex
  digest, traversal, absolute paths, drive letters and reserved device names are impossible by
  construction rather than by a blocklist somebody has to keep correct.
- **The user side has a third channel: a mod** (`plugin/hooks/register.tsx`, named under `modules`
  in `plugin/hooks/hooks.json` beside the settings hooks). It exists because of the Stop-hook
  constraint above: `systemMessage` is a transcript line, `additionalContext` costs a turn, and
  nothing else reaches anyone. A mod draws in Claude Code's UI in-process and never touches the
  model's context, so it costs no token and no turn, and can afford to show everything the session
  did where the agent note shows only what clears `Notable`. It draws a one-line **band** above the
  prompt and a **pane** (`/doppel` toggles it; the command answers `{}`, because a command's `text`
  is a row the model reads). **Nothing about the agent path changes.**

  **It renders nothing and analyses nothing.** `reporter.SessionViewOf` renders every text in Go —
  the band is `deltaScoreboard`, the line `DeltaSection` opens with; the pane's full report is
  `identity.PrintDelta`, what `doppel diff` prints — and is silent exactly when `SessionDigest` is.
  **The pane opens on `overview`, not the report** (`sessionOverview`, a toggle away from it),
  because the full report grows with every function a session touched and every pair a rename
  re-keyed, and by the end of a long session it was a list to scroll rather than a picture. The
  overview selects and never rewords: merge-worthy pairs created and dissolved, one line each with
  `identity.CauseLine`; one line per classified change without its evidence line; every other pair
  change as a count, split into attributed and retrieval re-ranking; each list capped
  (`overviewPairs` 5, `overviewChanges` 8) with a count of what it left out. A binary from before
  the field leaves `overview` empty and the mod shows the report with no toggle.
  The Stop hook writes the view into its existing impact report as `view`, beside the flattened
  `snapshot.Delta` (`impactFile` embeds it, so every key the file carried is still at its top level).
  `doppel hook view` reads that file for a session id on stdin and prints the view: no pipeline, the
  same silent-on-every-failure contract. The mod calls it from `classic.Stop` **after** `await
  next(e)` — a plugin's settings hooks run as the engine's own behaviour beneath every mod, so by
  then the Stop hook has written — and from `session.start` and `classic.SessionStart` (a `/clear`
  changes the session id without a `session.start`). One pipeline run per turn, as before. The mod
  holds only display state (the last view, the dismissed band) in module variables, re-derived from
  the binary on every load; that is display, not a cache.

  **The pane opens the review page.** When the identity delta is comparable and non-empty, the
  Stop hook also renders `<hash>.review.html` beside the impact report — `buildAudit` over the
  baseline and the tree now, labelled `session start` and `now`, the page `doppel diff -o
  review.html` writes — and records its path as `SessionView.Review`. It costs a render, not a
  second match: the identity delta is the one the turn already computed. The page is a report like
  the impact file, written atomically (`writeFileAtomic`) and never read back; `removeReports`
  removes the two together, so they share the band's lifetime. The pane draws an `open review page`
  button with the path beneath it. A button and not a `Link`, because the desktop surface sends a
  pane no link but `https:`, so a `file:` link would be dead text where most sessions draw it. The
  mod picks the opener from the path's shape — `rundll32 url.dll,FileProtocolHandler` for a drive
  letter, else `open` then `xdg-open` — as an argument vector with no shell, and toasts the path
  when none answers. A binary from before the field sends no `review` and the pane shows no button.

  **The impact report now has the band's lifetime.** Every silent exit of `runHookStop` after the
  baseline is read — incomparable, `hook-notify: off` or malformed, an empty digest, a failed write —
  removes `<hash>.impact.json`, so the band can never keep describing a delta the session no longer
  has. Before this the file survived a later quiet turn and went stale. `off` silences the band for
  that reason too: it was a statement about the measurement, not about which surface shows it.

The plugin itself is `plugin/`, published through the one-entry marketplace at
`.claude-plugin/marketplace.json`. Its hooks use **exec form** (`command` + `args`), which takes no
shell and behaves identically on Windows and Unix. The command is the literal `doppel`, found on
`PATH`, and the plugin declares **no `userConfig`**: Claude Code (verified in 2.1.296) substitutes
`${user_config.*}` in a hook command from *saved* options only and never applies the manifest
default, so a `doppel_binary` option defaulting to `doppel` failed every hook on a fresh install.
The mod runs the same literal name, so the two cannot run different binaries.

## Moves — `doppel moves`

`internal/moves` finds functions in the wrong package. Every static reference to such a function
comes from one other package B, so it could move there, and its own package's exported surface would
shrink. This is the "functions out of place" half of the goal, stated plainly. A function written
beside the code that first needed it, whose every caller since sits elsewhere, broke no rule and is
invisible in a diff. Only every reference in the corpus shows it. It was first built in huginn
(LukasSelin/huginn#32) and ported here.

**It reads Go through the type checker, deliberately.** The IR's call graph
(`concepter.BuildCallGraph`) resolves by name and drops anything ambiguous. That is fine for a merge
signal, where a missed edge costs a signal. Here a missed edge means suggesting a move out from under
a caller nobody saw. So `Load` runs `go list -e -export -deps -json ./...` under the path. It
type-checks every main-module package from source, in the order `-deps` lists them (dependencies
first). Everything outside the main module is read from the export data the build cache already
holds, through `go/importer`'s gc reader. It needs the toolchain on PATH and a module that builds.
Type errors are warned and never fatal, as parse errors are elsewhere. A package with errors is still
graphed from what the checker resolved.

**The graph** has one `Sym` per package-level declaration: func, method, type, var and const, plus
`init` and blank names, whose references still count. A `Use` is one referring *declaration*, not one
site, so a share counts declarations. A struct-field use counts against the owning type. So does a
field reached implicitly through embedding, found from the index path in `types.Info.Selections`. A
method selected on an interface, or on a type parameter through its constraint, gets a **dynamic**
edge. The edge goes to the method of that name on every non-generic graph type whose value or pointer
satisfies the interface. That is class hierarchy analysis, restricted to the graph's types, without
SSA. Dynamic edges never make a package a user, never block a move, and never keep a helper out of
the closure. Generic types are skipped as dispatch candidates because `types.Implements` is
unspecified on uninstantiated types.

**A candidate** is a plain function whose static referrers sit at least `--share` (default 1) in one
other package B, with B strictly ahead of the function's own package. Methods, `init`, `main` in
package `main` and anything in a generated file are never candidates. The **closure** adds every
unexported symbol of the function's package that only the group refers to, repeating until nothing
more joins, and a type brings its methods. **Anchors** are own-package types in the signature that do
not move. They separate constructors and entry points (`git.Open`, `web.New`, which were huginn's
noise) from misplaced helpers. The command hides anchored moves unless `--anchored` is passed, and
JSON carries every move with a status.

**Blockers**, each reported as a sentence:

- an unexported symbol, field or method the group shares with code that stays;
- a name B already declares;
- an import cycle;
- the `internal/` rule, applied both to the group's dependencies against B and to staying referrers
  against B;
- a build-excluded file (`IgnoredGoFiles`) that names something that moves.

Test files and build-excluded files are never type-checked, so `files.go` finds them by name, through
each file's own import binding (aliases and dot imports included). That can only over-report.

**The cycle check runs on the import graph as it would be after the move.** B gains an import of
every package the group refers to. B loses its import of the function's package when nothing else
there is left for it to use. Every package with a staying referrer gains an import of B. A gained
edge whose target already reaches its source is a cycle. At share 1 it cannot fire. B uses the
function, so it imports the function's package, which already imports every dependency, and nobody
stays. That was huginn's finding, and it is why the check only earns its place at a relaxed share.
There, a staying referrer in a package B already imports is exactly the cycle
`TestFindRelaxedShareCycle` pins.

**Determinism** goes through `Graph.Syms`, sorted by import path and then by position within one
package. Positions are only ever compared within one package, so file sizes (CRLF on Windows) cannot
reorder anything. Every reported path goes through `parser.RelSlash`.

**Measured.** On doppel's own tree (29 packages, 1 125 functions) it reports 4 clean moves, 16
blocked and 61 anchored. Among the clean ones, `clique.Components` is used only by `family`, and
`ontology.RoleRelatedness` and `ReceiverRelatedness` only by the comparator. On huginn's PR branch it
finds the same nine candidates as huginn's own `moves`, and all nine are anchored. The two huginn
called clean, `journey.ParseStep` and `moves.Load`, each return their own package's type. Most of
doppel's blocked moves are `reporter` renderers whose one caller is `cmd`. That is right about the
references and wrong about the design, because the renderer layer is deliberate. doppel cannot read
a declared layering, the same limit the `subsystem copies` kind carries.

**What it cannot see.** References from outside the path analysed, and from other modules: an
exported library function with one internal caller is reported though its real users may live
elsewhere. References from files this build excludes become blockers, not referrers. Reflection,
`//go:linkname` and code generators' templates are invisible.

### In the analyze report

`analyze` runs the same analysis as a stage of its own (`cmd/movestage.go`) and renders it in three
places: a one-line count at the end of the text report, a *Functions out of place* section after
the families in the markdown report (clean moves as a table of target, users and helpers; blocked
and anchored ones counted and left to `doppel moves --blocked --anchored`, whose sentences say why),
and `dashboard.Payload.Moves` (`Schema` 4), which the Briefing renders as its own section and the
function case file (`#fn/<id>`) as a chip and a note saying which package uses it and why it can or
cannot move. `reporter.MoveRow` is the one plain row both `doppel moves --format json` and the report
are built from (`cmd.moveRows`), and `reporter.PrintMovesJSON` writes the command's JSON through `encodeJSON` like every other JSON write, so the command's output is byte-identical to what it was. Five rules
hold it together:

- **It runs in the `analyze` command function, never in `analyze()` or `finishAnalyze()`.** Hooks
  call `analyze()` directly; a stage there would put a `go list -export` into every turn, change
  nothing a baseline records yet cost every hook, and could write to stderr. It is not in the
  snapshot either (no reader), and `--moves`/`--moves-share` are not in `Params`. The family stage's
  reasoning, one stage later.
- **It never fails a report.** No toolchain, no `go.mod` (moby has none at its root — it uses
  `vendor.mod`), a load error, or no package in the graph: the section is omitted and one stderr line
  starting `Moves: skipped (` says why. It runs only when the population holds a Go function, only
  when a surface renders it (not a bare `--format json`), and not under `--tests only`. Packages
  with type errors are still graphed, as in `doppel moves`, and `Moves.Unclean` counts them; every
  surface states that count, because an unresolved reference is a user the section cannot see. On
  gin 3 of 7 packages are unclean (missing `go.mongodb.org/...` in the local cache); on prometheus 90
  of 113.
- **It is built for `linux/amd64` with `CGO_ENABLED=0` on every host** (`movesEnv`). `go list`
  resolves GOOS, GOARCH and cgo from the machine, so a tree with a `_windows.go` file or a cgo
  package would otherwise type-check a different file set per platform, and the `cross-platform`
  CI job byte-compares the dashboard. A file only another target compiles still surfaces as the
  build-excluded-file blocker. `doppel moves` keeps the host's build, which is what someone running
  it on their machine is asking about. `moves.LoadFor` is the seam; `Load` is `LoadFor` with no env.
- **It is offline.** `GOPROXY=off` and `GOTOOLCHAIN=local`: `analyze` may not download a module or a
  toolchain to describe a tree. A dependency missing from the cache becomes type errors (and
  `Unclean`), never a fetch.
- **It is off for the committed examples and the per-rung pages** (`--moves=false` in
  `generateReport` and `TestGeneratePagesSite`), which is why each example's `Command` row says so.
  With it on, a report would depend on which modules the machine's cache holds — the CI bot's and a
  developer's differ, so the committed reports would flip between them. doppel's own `report.html`
  keeps it: its only dependency is cobra, which every leg that built doppel already has.

Joining a move to a dashboard unit is by root-relative file and bare name (`dashboardMoves`), which
is unique because only plain functions move; both sides spell the path through `parser.RelSlash`,
so the section is byte-identical under `.` and an absolute root. A move the walk did not read
carries `Unit: -1` and is cited by `file:line`. On doppel's own tree the stage costs about a second
on a warm build cache.

## Structs — a lookup, not a list

`docs/design/types.md` proposes structs as a second population: scored by the field names two of them
share (`fingerprint.WLOverlap` with every count at 1, over weights of their own), reported beside the
function pairs and never mixed into them. Feeding types through the function pipeline as extra units was
built first and rejected there: 83-88% of the struct pairs it called merge-worthy shared at most one field
name, and 23-31% of the *function* pairs left the report, because every number here is corpus-relative.
That is why a struct is a `parser.TypeUnit` and not a `CodeUnit` with a kind field.

**The list failed its gate, so no report or hook shows structs.** Pre-registered in `examples/types.md` before kubernetes was
unpacked: 8 of its first 20 pairs not labelled `boundary copy` had to be worth acting on, in the pair list and
in the list that shows a family once. It read 5 and 3, and two readers who did not see the ranking agreed on
all 28 rows. About half of the misses are versions of one kubeadm type side by side. Labelling those would not
have saved it (5, at most 7, of 20 family rows), because the next rows are published API types that run in
parallel, and nothing in the source says a type is published.

What stays of the list is `members.Build`, `TestTypes` (`task types`, guard `DOPPEL_BENCH_TYPES=1`), and the
readings in `examples/labels/types/`: all agents' readings, none reviewed by a person.

**`doppel query` answers for a struct, and that is the only surface.** The owner chose it after the list
failed, and it has its own gate in `examples/type-lookups.md`. `members.NewLookup` scores the draft
against every struct at the same 0.50 floor, with the draft counted into the name weights as a function
probe is. Two rules are its own. It adds one declaration with a name nothing else has, because a name
every struct carries weighs `ln(N/N) = 0` and an exact copy of a tree's only struct would read 0/0.
And more than `Options.Convention` (10) matches is answered as a habit of the codebase and not as
something to reuse: every Kubernetes list type is `TypeMeta`, `ListMeta`, `Items`. It refuses no match
for being in a test or behind a build tag, since `--tests` already chose the population.

**Measured by replay** (`TestLookups`, `task lookups`, guard `DOPPEL_BENCH_LOOKUPS`): every struct a
codebase added between two releases is looked up in the older one. Over telegraf, nomad, consul, argo-cd
and cilium, pre-registered before they were unpacked, two readers found 29 and 27 of 44 first answers
worth having (half was needed) and 22 and 20 of them worth reusing. It answers for about 1 new struct in
17. At 0.70 overlap and over it was about 8 in 10, below that 4 in 10; that split was read after the
result, so the floor did not move. All five are read now, so a changed rule needs others. The post-edit
hook does not look structs up: it interrupts somebody who did not ask, which this did not test.

`analyze` and the hooks read none of it. `parseAll` hands the declarations back beside the functions and
`index()` drops them, and `--format json`, the text report, stderr and every function lookup are
byte-identical over the ladder with and without it.

## Identity matching — `doppel diff`

`internal/identity` answers the question `snapshot.Diff` deliberately refuses to: given two
snapshots, *what happened to each function*. Diff keys on `package.Name` alone, so every rename
reads as one deletion plus one addition and a moved function reads the same way — the right rule
for a hook that must never claim more than it can attribute, and useless for reading a refactor.
Identity matches **bodies**, using the Weisfeiler-Lehman label bags schema 6 put on every `Unit`,
and reports one of eight classes per function: `unchanged`, `edited`, `renamed`, `moved`, `split`,
`merged`, `new`, `deleted`. **`snapshot.Diff` is untouched and stays the hook path**; nothing here
feeds a hook, a score or a ranking. The command is `doppel diff <old.json> <new.json>`, over two
files written by `doppel analyze --format json`.

**Two kinds of evidence, and each line says which it used.** `Unit.Digest` is exact — it hashes a
function's own fingerprint and nothing about the corpus, so equal non-empty digests mean the same
body, full stop, and body identity is decided nowhere else. The WL bag decides *similarity*, which
is what matching needs and digests cannot give: `fingerprint.WLOverlap` turns two bags into the
weighted Jaccard and the containment. Every reported line prints jaccard, containment and whether
the digests agreed, so a reader falsifies it by opening two files.

**The label IDF is counted over the union of both snapshots' bags.** Any other population makes the
answer asymmetric — `ln(N_old/df_old)` and `ln(N_new/df_new)` are different numbers for the same
label, so scoring one direction under each side's own norm would let a pair be each other's best
match one way and not the other, and the greedy matcher would then depend on which file was passed
first. The consequence worth knowing: these numbers are *not* the ones either snapshot's `Pair`
records carry, which were computed under one run's own weights. Nothing here reads `Pair` at all.

**Three matching passes, strongest evidence first.** Key equality (an unchanged `package.Name` is
the same function, whatever its body now says — a rewrite under an unchanged key is an edit, not a
deletion plus an unrelated arrival); then equal non-empty digest (the same body under a new name or
package, consumed in ascending key order within a bucket because identical bodies score identically
against everything and greedy would be deciding by index anyway); then greedy bipartite matching on
the exact WL overlap, admitted at `RenameFloor` and consumed by `(jaccard desc, containment desc,
old key asc, new key asc)`. Greedy rather than optimal deliberately: an assignment maximising total
similarity moves a pair off its own best match to improve someone else's, and the resulting report
has lines that cannot be checked in isolation. Greedy's invariant is local and printable — every
match was the best still available to both sides when it was made.

**One label per function, by this total order** (first rule wins; the facts the winning rule did not
use are still recorded and printed on the same line):

1. **moved** — the packages differ. A function that changed package is a move whatever else happened
   to it: relocation is what makes it unfindable where it was. `moved` + renamed + edited all report
   `moved`, with `(renamed X -> Y; body edited)` as secondary evidence.
2. **renamed** — same package, different name. A rename plus a small edit reports `renamed`, with
   `(body edited)`.
3. **edited** — same package and name, digests differ.
4. **unchanged** — same package and name, equal digests. Two empty digests count as equal.

**split / merged** run after matching, over the same candidate table, and absorb their participants
so every function still appears in exactly one finding. F is *split* when two or more distinct new
bodies each read containment ≥ `SplitContainment` against F. Three exclusions, all decided on
digests rather than on a second threshold: F is ineligible if **any** new function carries F's
digest (a body that still exists byte-for-byte was not divided — something was copied out of it,
which is duplication and what the rest of the tool reports); a participant carrying F's digest is
ineligible (a piece identical to the whole is not a piece); and an `unchanged` participant is
ineligible (a helper that already existed was not produced by F). The second exclusion is
load-bearing and was measured: without it, a corpus already holding two copies of one body reads as
a split the moment one copy is renamed, at containment 1.0000 on both parts. Splits are detected
before merges, over old functions in key order, and a function absorbed by a split cannot join a
merge — that ordering is what makes the two rules a total order rather than a race.

**Floors and knobs** live on `identity.Options`, zero value meaning defaults (the `retriever.Options`
convention): `RenameFloor` 0.5, `SplitContainment` 0.8, `CandidateK` 8, `MaxLabelDF` 200. The last
two are a **recall** bound and nothing else — candidate generation is the same inverted-index shape
retrieval uses, because all-pairs bag merges are fine on a few hundred functions and minutes on
moby, and every number reported is the exact `WLOverlap` of two bags, never the accumulator's
approximation. Measured: 0.03s on cobra (269 functions), 0.85s on moby (7,644).

**What it refuses, and the three mismatches it does not.** Schema and `RuleSet` refuse — a
pre-schema-6 snapshot has no bags at all, and a different canon rule set makes the same two
untouched bodies produce different labels, so matching across it would report a whole corpus as
edited. `Params`, `Ontology` and the doppel build are **allowed and noted in the report**, which is
looser than `snapshot.Diff` on purpose: Diff reads `Pairs`, whose every number is corpus-relative,
and identity reads only `Units`, whose key, digest and bag are properties of that function's own
AST. A population change (`--tests exclude` against `--tests include`) is not hidden either — it
shows up as new and deleted functions, which is a true statement about the two files. The build
check is the loosest, and refusing on it would block comparing a release binary's snapshot against
a local one while still not catching what it aims at: two plain `go build` binaries both report
`(devel)`.

**Refusal is a `Result`, not an error, inside the library** — mirroring `snapshot.Diff` so the two
surfaces cannot disagree about what "cannot be compared" means. At the CLI boundary it becomes a
non-zero exit, because a script must not read an empty change list as "nothing happened". Codes:
**0** compared, **1** a file is missing, is not JSON, or its WL codec is corrupt, **2** the two
snapshots refuse comparison.

**Presentation.** The text report groups by class and prints `unchanged` as a count only unless
`--unchanged` is passed — it is the bulk of any nearby comparison and burying six real findings
under eight hundred "still there" lines defeats the point. `--format json` has no such cutoff: it
carries every change, unchanged included, because a machine consumer filtering is trivial and one
missing data is not. All eight class counts are always emitted, zeros included, so the payload
shape is stable.

## The delta report

`identity.Since` is `Compare` plus one set difference: the near-duplicate **pairs those changes
created or dissolved**. Both snapshots already carry their pair lists, so this costs a walk of two
key sets and no re-scoring. `identity.Delta` is the pair of halves, and it is what both the
`doppel diff` renderings and the Stop hook's two digests lead with.

**It exists only where two snapshots exist.** `analyze` never reads the session baseline — the
hard convention — so a plain run's markdown and HTML *cannot* carry this section, and do not.
Four homes, in the order they matter:

1. **The Stop hook's user digest**, which leads with it. The agent note carries only its
   classification, as a label on each pair side; see the hook contract above.
2. **`doppel diff`'s text form**, where the classification is already the whole output and the pair
   sections follow it under one `Delta since the baseline` title.
3. **`doppel diff -o <file.md>`**, a markdown form whose first section is the report because
   it is the only section.
4. **`doppel diff -o <file.html>`, the review page** — the extension rule `analyze --output`
   already uses. It is still not the single-run dashboard with a second run bolted on: that
   argument has not moved, the dashboard's payload is a per-run index and crosses no runs. The
   review page is the third sibling (`dashboard.AuditPayload`, its own `AuditSchema`, its own
   shell), and its payload is the timeline's: one `StepChange`, built by the same `stepChange`
   with the same bounds, so the two pages cannot disagree about a transition. What differs is
   the reading. A timeline is stepped through; a review is acted on, so the page leads with a
   generated net-effect line and the merge-worthy pairs **introduced**, then the ones
   **removed**, then what happened to each function, with unattributed pairs counted apart and
   tagged "not this change's doing". Each pair can be copied as a markdown review comment.
   It carries the head run's operating point and identity's allowed-mismatch notes rather than
   refusing on them (the timeline refuses; `diff` never has), and warns, as the timeline does,
   when the snapshots were written with `--top`/`--max-per-func` on. Pair kinds are absent, as
   they are from every snapshot surface — a `thin wrappers` pair reads merge-worthy here.

**Attribution is the reason the classification leads.** `snapshot.Diff` can say a pair appeared and
that one side is new; only this can say the side is new *because a function was renamed into it*.
So a `PairChange` carries the class of each of its two sides — from the changes' `New` members for
a created pair, their `Old` members for a dissolved one, which is the case where looking a key up in
the other side's index would be silently wrong — and `Attributable()` is "either side is classified
as something other than `unchanged`". That is strictly wider than `snapshot.Delta.Touched()` (added
or digest-moved), and the two never disagree about a fact, only about how much they can name.

**Ordering is `snapshot.sortPairChanges`, mirrored**: attributable first, then merge-worthy, then
score desc, then the two keys. Only the first key means something different. In the hook, "pairs
involving functions in files the session edited come first" is exactly what that first key does —
**the classification is the edit signal**, and no per-file edit tracking is invented to improve on
it. The baseline wrapper's `Advised` ledger is not one: it records only files whose pre-tool
advisory actually rendered, and only when that hook is installed, so ordering on it would be a
partial record presented as a complete one. `BodiesChanged` is a strict subset of what the
classification already reports as `edited`.

**Every line carries the stored `explain:` sentence** — a created pair's from the new snapshot's
`Pair.Explain`, a dissolved pair's from the old one's. Read back, never recomputed: the sentence
names the canonicalization rules that fired on two specific bodies, and this package has neither
body. That is also why `snapshot.Diff` still does not *diff* the field — a reworded sentence is not
a session's doing — while the delta report renders it verbatim.

**One rendering, three surfaces.** The class lines are `identity.Lines` and the pair lines
`identity.PairLines`, in the text report, the markdown and both digests alike. A digest that spelled
these differently would be a second rendering to keep in step with the first.

**`--format json` gained the two lists without moving a field.** `Delta` embeds `Result`, so the
payload is what `WriteJSON` produced with `created` and `dissolved` appended, and a consumer written
against the classification alone keeps reading exactly the keys it always did.

Known limits, both inherent: a rename **re-keys every pair its function held**, so a single rename
produces N created and N dissolved pair changes that are one fact restated — the bounded head is
where the new duplication is and the tail is the restatement, which is why the pair bound is
tighter than the class bound. And two snapshots from `analyze --format json` carry the *ranked* pair
set (top-N, `--max-per-func`), so a pair can appear in one list purely because a presentation cutoff
moved; the hook path does not have this, because it snapshots the full candidate set.

## The timeline

`doppel timeline <a.json> <b.json> …` reads N snapshots as one history and renders a page you step
through: what happened to every function at each revision, which near-duplicate pairs those changes
created or dissolved, and each function's lifeline across the whole series. `-o *.html` writes the
page, `--format json` the payload, and the default prints a per-revision summary to the terminal.

**It is a sibling of the dashboard, not an extension of it**, and the two "deliberately not built"
notes it falsifies were right about the reason while being wrong about the conclusion.
`dashboard.Payload`'s own doc says identity is a per-run index and that nothing crosses runs — so a
time axis could not be added to it, and was not. `TimelinePayload` is a second type with a second
`TimelineSchema`, keyed on `snapshot.Unit.Key` (the only identity that survives a revision), and
`internal/dashboard` still imports nothing from this module. What the two share is `render.go`: one
`page` value each naming a shell, a stylesheet list and a script, and one `printPage` doing the
inlining, the `</script` guard and the `SetEscapeHTML(true)` that keeps a function key from closing
the element carrying it. Copying that file into a new package would have been a clone doppel finds
on itself.

**The git walk is outside the module, and that is the load-bearing split.** "No git history" is a
construction constraint of this tool — it is why authorship, age and churn are invisible and why
every claim is corpus-relative rather than history-relative — so `doppel timeline` shells out to
nothing. Argument order **is** series order, which needs no timestamp inside a `Snapshot` (there is
none, by the schema's third rule) and no sorting the tool could not justify. `scripts/timeline.sh`
walks `git rev-list`, materializes each revision in a detached worktree, analyses it, and calls the
command; `task timeline` wraps it. That script and `scripts/historylabel` are the only things in the
repo that read git history (the Stop hook reads HEAD, and `doppel verdict` HEAD and where the main
checkout is, and nothing more; see the hook contract).

### One operating point for the whole series

**This is the constraint that makes the feature honest, and the command refuses rather than
warns.** Calibration is on by default, so a series of independently calibrated runs derives a
different code-shape floor per revision and its pair sets are answers to different questions.
`sameOperatingPoint` in `cmd/timeline.go` requires `snapshot.Params.Equal` across every step and
requires `Calibrate == 0`, naming the first offending file. The reasoning is `pinThresholds`'
one layer out: the hook pins its thresholds for a session because the corpus moves under it, and a
series is the same problem with the revisions made explicit.

**It is deliberately stricter than `internal/identity`, which allows a Params mismatch and notes
it.** That looseness is correct there — `Compare` reads `Units`, whose key, digest and bag are
properties of a function's own AST — and wrong here, because a timeline puts each run's pair counts
and corpus metrics on one axis and those are exactly the corpus-relative numbers a moved threshold
invalidates. The judgment lives at the command boundary so `identity`'s documented contract stays
one thing.

**A second bound is at the source and can only be warned about.** `analyze --format json` stores
the *ranked* pair list, so at the shipped defaults a snapshot carries twenty pairs however large
the corpus — a series produced that way shows a pair list that barely moves and reads as a quiet
history. `warnReportCaps` says so on stderr and `Bounds.ReportTop`/`ReportMaxPerFunc` say so on the
page; the fix is `--top 0 --max-per-func 0`, which is what the script passes and what `cmd/hook.go`
already overrides for the same reason. It warns rather than refusing because a capped series is a
true history of the pairs it carries — what would be wrong is letting it read as a complete one.

### Tracks

`identity.Chain` is `Since` applied to each consecutive pair plus a union-find over `(step, key)`
nodes. **Nothing is matched across a gap**: a match between step 0 and step 7 inferred by chaining
is a claim about seven intervening comparisons rather than a measurement of one, and the weighted
Jaccard it would have to print does not exist. A `Track` is the transitive closure of consecutive
one-to-one matches and claims exactly that much — so its points are contiguous by construction, and
a function that vanished and returned under the same name is two tracks.

**Only the one-to-one classes join a track**: `unchanged`, `edited`, `renamed`, `moved`. Split and
merged do not, because no evidence decides which of several parts inherits the lifeline and picking
the lowest-keyed one would be an arbitrary answer presented as a finding. A split ends its track,
the ending is recorded as `Track.Fate`, and the page says "split at this revision" rather than
pretending one part continued.

Every unit of every snapshot appears in exactly one track at exactly one point — the tracks are a
partition, which `TestChainCoversEveryFunctionExactlyOnce` pins. `cmd` then drops the **flat**
tracks (whole series, nothing but `unchanged`), which are the bulk of any history and the least
informative part of it — the same cut identity's text report makes for `unchanged` — orders the rest
by event count so the display cap takes the quietest rather than an arbitrary tail, and reports
both counts on the page.

### What it does not carry, and why

**No source bodies.** They are the only part of the single-run payload that scales with corpus size
rather than with findings, and N revisions of them would dominate the file outright. The page cites
`file:line` and leaves bodies to the per-revision dashboard, which already renders them.

**Nothing is recomputed.** Every classification, score, verdict and `explain:` sentence is read back
from what `identity` settled or the run that held the pair stored. This page has neither body nor
bag, which is the same reason `identity` reads a stored `Pair.Explain` rather than re-deriving one.

**A concept-drift screen is still not built**, and the reason is now the sharper one: concept
identity is corpus-relative, so two revisions' `sql.Open+QueryRow` are different objects that share
a spelling, and a line drawn between them would be asserting a continuity nothing measured. Nothing
from `culture` is persisted in a snapshot either. That is a data problem, not a rendering one.

### The fixture trap, worth not rediscovering

Label weight is `ln(N/df)` over the union of both snapshots' bags, so on a corpus of two
near-identical functions every label has `df == N`, every weight is 0, and the weighted Jaccard of
any two bodies is `0/0`. The matcher then refuses every similarity match and a rename classifies as
one deletion plus one arrival. That is correct behaviour on a corpus with no information in it, and
it makes a two-function fixture useless for testing a matcher — the series tests carry six filler
functions for exactly this reason, and the first version of them did not and failed.

## Conventions

- **Language-neutral by construction, Go-first by fidelity.** Everything from `fingerprint`
  outward reads `internal/syntax`, never any language's AST, so a frontend that can fill a
  `syntax.File` gets the fingerprint, the evidence channels, the call graph, the learned
  vocabulary and every corpus statistic without writing any of them. Two frontends exist:
  `internal/gofront` (go/ast, full fidelity, the only package importing `go/*`) and
  `internal/lexfront` (a tokenizer and a block rule, no grammar, 13 languages). No external
  parser dependency, and none is wanted — `go/ast` ships with the toolchain and the lexical
  path has no dependency at all. See *Frontends* below for the measured trade.

  **`internal/canon` is the one deliberate exception, and it is a frontend's business.**
  Canonicalization is a claim about what code *means*, which the IR carries nothing to make, so
  it stays `go/ast`-typed and Go-only, runs inside `gofront`, and reaches everything else as
  `syntax.Func.Canon`. A language with no canonicalizer still gets a label bag, a code-shape
  score, containment and the compression ratio — over its body as written. What it loses is
  recall on pairs that differ only in a spelling canonicalization would have removed, never
  correctness: the failure direction is "less similar than they are". *Frontends* states the
  boundary exactly.

  **`internal/moves` is the second, and it sits outside the pipeline.** It answers a question
  the IR cannot (which declarations refer to which, exactly), so it type-checks Go and nothing
  else, and no stage of `analyze` reads it. See *Moves*.
- **Floating point is the same on every architecture, by construction.** Releases ship amd64 and
  arm64, and a report must be byte-identical on both. A baseline written on an arm64 Mac gets
  compared against a run on amd64 Linux, and any pair or floor can sit on a rounding boundary.
  At `0ff7b04` the arm64 build differed from amd64 in every rung's `--format json` (the last bit
  of a `score`, `overlap` or `containment`) and in four rungs' dashboards (chi, hugo, moby,
  prometheus); stderr, and so the calibrated floors, agreed. Two causes, both real:

  1. **The compiler fuses.** The Go spec lets `x*y + z` become one FMA instruction, "possibly
     across statements", and the arm64 backend does so where amd64 (at the default `GOAMD64=v1`)
     cannot. doppel had 45 such sites: the comparator's twelve-term overlap sum, code-shape's
     four-term blend, the WL Jaccard's mass sums, the shape channel's evidence, the culture
     weighted means, and calibrate's `roundUp`, which decides the floors. Building arm64 with
     `-gcflags=github.com/LukasSelin/doppel/...=-d=fmahash=n` (fusion off in this module only)
     made every rung's snapshot byte-identical to amd64's. On doppel's own tree,
     `-gcflags=math=-d=fmahash=n` (fusion off in `math` only) did not.
  2. **The standard library differs.** `math.Log` is assembly on amd64 and Go on arm64, compiled
     with fusion, and 1.2% of all `n/df` with n ≤ 3000 came out a bit apart. `math.Exp` is
     assembly on both, as two different algorithms, and amd64's own takes an FMA branch or a plain
     one depending on the CPU. With fusion off in this module, the same four dashboards still
     differed, in units' concept confidences. The lexicon builds those from logs, the dashboard
     carries them at full precision, and the snapshot rounds them to two decimals. That half was
     the standard library.

  The fix has two rules. First, a product that feeds an addition or subtraction anywhere a
  score, threshold or report value is computed is written `float64(x*y)`: the conversion rounds,
  and the spec forbids fusing across it. Second, nothing calls `math.Log` or `math.Exp`;
  `internal/detmath` has both.
  - `detmath.Log` is math/log.go's algorithm with every product rounded. amd64's assembly computes
    exactly that, instruction for instruction, so on amd64 nothing changed (`TestLogMatchesAmd64`,
    4M inputs).
  - `detmath.Exp` is amd64's FMA branch, with the fused steps written as `math.FMA`, which rounds
    once by definition. On any amd64 with FMA nothing changed either (`TestExpMatchesAmd64`).
  - `TestGolden` pins both functions' results on whatever architecture runs it, so CI's macOS leg
    checks them across architectures directly.

  Verified end to end, with arm64 under qemu-user: on all seven rungs and doppel's own tree,
  `--format json`, the dashboard and stderr are byte-identical to the previous amd64 build, and the
  arm64 build matches them byte for byte. Test code is not exempt when it compares across
  architectures. The first draft of `detmath`'s own test drew its inputs as
  `rng.Float64()*1460 - 750`, arm64 fused that, and the two architectures tested different inputs.

  `scripts/fma-check.sh` (`task fma-check`, and CI's Linux leg) is the guard. It disassembles an
  arm64 cross-compile and fails on any fused instruction in this module's functions outside
  `detmath`. It sees every site the compiler fused, on any corpus, where the cross-platform job
  sees only the sites whose rounding moved one of this tree's numbers. Four things stay outside
  it:
  - `math.Pow` still runs at a non-default `ShapePower` or `TrophicPower` and under
    `BlendGeometric`. Those are bench seams; the defaults are `s*s` and `t*t`.
  - Test files and `internal/bench` keep `math.Log`. They compare with tolerances or only measure.
  - An amd64 CPU without FMA used to take `math.Exp`'s plain branch, and now gets the FMA branch's
    answers like every other machine. That changes results on that hardware alone, and only where
    an exp reaches: arena masses, habitat fit, the overview's lift ratios and the lexicon's df cap.
  - A float-to-int conversion of NaN, an infinity or an out-of-range value is
    architecture-specific in Go. Nothing here is known to do one, and nothing checks for it.
- **No caches.** No run ever reads persisted state to avoid recomputation: `doppel hook stop`
  re-runs the whole pipeline from source every time, exactly as `analyze` does. The one persisted
  artifact is the **session baseline** written by `doppel hook session-start` — a measurement
  origin, not a cache. It is scoped to a single Claude Code session, lives in the OS temp
  directory under a hash of the session id, is discarded whenever the schema, the doppel build,
  the ontology version or the run params differ, and is swept after seven days. `analyze` must
  never read it, and no code path may short-circuit a stage because a baseline exists. If you find
  yourself adding a second state file, or reading this one to skip work, that is a design change,
  not an optimization. (`--format json` and `--output` write reports, not state.)

  **A timeline's series of snapshot files is not a cache either**, and the distinction is the one
  above rather than a new exemption: they are `--format json` reports, no run reads one to avoid
  recomputation, and `doppel timeline` neither produces nor consults them as pipeline state — it
  is a reader of reports, like any script piping `--format json` somewhere. It runs no pipeline
  stage at all.

  **`.doppel/verdicts.json` is not state either: it is input, like a labels file.** `doppel
  verdict` writes it (one file per repository, in the main checkout, shared by every worktree)
  when somebody decides what to do with a pair, and the benchmark reads it
  as ground truth. Nothing in `analyze` or the hooks reads it — no pair is hidden, reranked or
  skipped because a verdict exists. Letting a hook skip decided pairs, or a report annotate them,
  would be the first pipeline read of a persisted input since `.doppel.json`, and is a design
  change of its own.

  **One documented exception, `pinThresholds` in `cmd/hook.go`:** a hook run reads the baseline's
  recorded `Threshold` and `Calibrate` and skips the calibration derivation. It is a supplied
  *parameter*, not a cached *result* — the thresholds arrive exactly as `--threshold` would supply
  them, every pipeline stage still runs from source every turn, and nothing analytical is reused.
  The justification is that a session baseline exists to pin the question being asked, and the
  operating point is part of that question; the alternative is the mid-session incomparability
  described under the hook contract. It is the only such read, and widening it is a design change.
- Cobra is the only direct **Go** dependency. Keep it that way unless there is a strong reason.
  `internal/moves` is the test case. The version it was ported from used `golang.org/x/tools`
  (`go/packages`, SSA, `callgraph/cha`). doppel's reads the same graph with the standard library
  instead: `go list -export` for the loader, `go/importer`'s gc reader for dependencies, and a
  class hierarchy analysis over `go/types`.
  Browser assets are a separate question and live vendored under
  `internal/dashboard/assets/vendor/` with their version, source and licence recorded — they never
  reach `go.mod`, and they are never hand-edited.
- Skipped directories: anything dot- or underscore-prefixed (the go tool's own ignore rule, so
  `_examples/` demo trees never join the population), plus `parser.DefaultExcludes` — the
  dependency directories of every ecosystem doppel reads (`node_modules`, `vendor`,
  `site-packages`, `Pods`, `Carthage`, `bower_components`, `jspm_packages`, `third_party`) and
  the build-output ones (`target`, `dist`, `out`, `build`, `obj`, `coverage`, `DerivedData`,
  `testdata`). The
  walk root itself is exempt — `doppel analyze .` hands the walker a directory named `.`, and a
  user pointing doppel at `_examples/` directly has already made the call.

  **The blocklist is a scope rule, and it is load-bearing for the same reason `--tests` and
  `--generated` are.** Every judgment doppel makes is corpus-relative, so a `node_modules` in
  the population is not merely noise in the pair list: the learned vocabulary is named after
  somebody else's code, IC and every df are counted over functions nobody in the repo
  maintains, the calibrated floors are drawn from a null that is mostly dependencies, and the
  top findings are duplication between two copies of a package. The two categories restate
  arguments the tool already makes — an installed dependency is `vendor` spelled twelve other
  ways, and build output is what `--generated exclude` says about a generated file — rather
  than introducing a new one. It is a **fixed list of names**, never a content heuristic and
  never a path shape, which is the same refusal the tagger and the retriever make; names are
  compared case-insensitively, because a rule that was not would put one tree in two corpora
  depending on which platform analysed it.

  **What is deliberately absent bounds it**: a default may not shadow first-party source in a
  language doppel reads. `deps` is Elixir's install directory and doppel has no Elixir frontend,
  while hugo's own `deps/deps.go` is a Go package by that name — measured against the ladder,
  and the reason the rest were reasoned the same way. `packages` is legacy NuGet and also where
  every pnpm, Lerna and Yarn workspace keeps the repository's own code; `bin` is .NET output
  whose extensions no frontend claims anyway, and where an npm package keeps `bin/cli.js`;
  `godeps` and `virtualenv` are dead weight. Each is one `--exclude` away where it does apply,
  and the trimmed list leaves every rung of the pinned ladder byte-identical.

  `--exclude` (config key `exclude`) adds to the list: a glob over a directory's base name, or
  over its root-relative slash path when the pattern contains a `/` (`path.Match`, so `*` does
  not cross a separator — that is what makes the two forms different rules rather than one
  loose one). A leading `!` **re-admits**, which is the escape hatch for a repo whose real
  source lives in a directory the defaults call build output. Negation wins outright rather
  than by position, so the same set of patterns means the same thing whether it arrived from a
  flag, a config file, or both. A malformed glob is an error rather than a pattern that matches
  nothing: an exclusion decides what the corpus is, and a corpus changed by a typo is what
  nobody notices until the report is already wrong. Corpus-defining, so it travels in `Params`
  and in `snapshot.Params` — the *configured* patterns only, since `DefaultExcludes` is a
  property of the build, like the frontend set behind `Selection.Names()`, and a baseline
  already refuses to compare across builds.
  `_test.go` files are always parsed; **`--tests` decides the population** (default `exclude`).
  Tests are conventionally similar by design, so they form their own population: `exclude`
  models production practice, `only` is test-suite hygiene mode, `include` mixes both but
  **cross test/prod pairs are never reported** (different build units are never merge
  candidates). The filter runs before the lexicon, so every corpus statistic — the learned
  vocabulary itself, IC, dfs, culture,
  habitats, arenas — models exactly the population the report describes; filtering at report
  time instead would be the worst of both. `_test.go` is a compiler-recognized suffix, not a
  naming heuristic.
- Tested: `ontology`, `fingerprint`, `analyzer`, `comparator`, `tagger`, `parser`,
  `concepter/role`, `retriever`, `culture`, `lexicon`, `reporter`, `snapshot`, `moves`, `cmd` config
  precedence and hook baseline handling. Untested and worth covering: `clique`, `clique` (covered
  only through `family`'s tests).
- `lexicon`'s `TestNoSeeds` is the language-portability claim as a test: the learner must produce
  usable concepts from a corpus with **no seed labels at all**, because that is what a frontend for
  another language starts from. It is no longer a promissory note — the Python standard library
  reports `Lexicon: 108 concepts (5 seeded, 103 emergent)`, and the emergent path is carrying the
  whole vocabulary exactly as the test says it must. Do not let it become a formality.
- **Measurement harness** (`internal/bench`), four jobs in one package:
  - `scoreLabels` ranks a corpus and scores a human-reviewed labels file against it: every
    labeled pair gets a rank or an absence reason, three assertions are hard (merges retrieved,
    no false positive above the worst merge, no false positive in the top 20), the rest is a
    logged scorecard. A **partial** review is fine — only labeled pairs are scored, so a
    genuinely contested pair is better left unlabeled than guessed. The schema lives in
    `internal/labels`. Beyond the verdict, a label may record a `decision` (outcome `merged`,
    `left` or `deferred`; who; date; the commit the tree sat on; a reason), a `blocker` (why a real
    duplicate stays, the counterpart of `kind`), a `target` (what the merge makes) and the
    decisions it replaced (`earlier`); `doppel verdict` writes all of them. A label's weight is
    its explicit `weight`, else 3 for a merge or refactor somebody carried out and 0.5 for one
    somebody left, else 1: a revealed verdict counts more than a reading of two bodies. The
    weight bends the class and kind means only; presence, merge recall and the three
    assertions count every label once, and a file with neither weights nor decisions scores
    byte-identically. A label describes the tree it was written on: a pair merged since then
    survives as two wrappers the ranking rightly buries, and scoring the old label against the
    new tree reads that as a badly ranked merge, so score a labels file against its own commit.
  - `TestGoldenRanking` scores a **private** review: both inputs come from outside the repo
    (`DOPPEL_BENCH_CORPUS` + `DOPPEL_BENCH_LABELS`) and **no name, path, or labeled pair from
    that corpus may ever be committed**. Run:
    `DOPPEL_BENCH_CORPUS=<corpus> DOPPEL_BENCH_LABELS=<labels.json> go test ./internal/bench/ -v`.
    Labels declare their own population; the harness mirrors the `--tests` filter before any
    corpus statistic, and drops cross test/prod pairs like the pipeline.
  - `TestGoldenCorpora` scores the **committed** reviews in `examples/labels/<corpus>.labels.json`
    against the matching rung of the public ladder, skipping corpora that are not fetched. The
    public/private split is the whole point: the committed reviews make the benchmark
    reproducible by anyone, the env-driven one keeps the private corpus private.
  - **History labels** (`scripts/historylabel`, `task history-labels`) are the second label source,
    and the only one doppel's own numbers cannot have produced: a hand review judges two bodies,
    history records what maintainers did with them. Over the candidate pairs at the pin it replays
    every non-merge commit and reads `consolidated` (one side removed and a call site rewritten
    verbatim from it to the other → merge), `extracted` (code moved out of both into one new
    helper) → refactor, `synced` (the same change, adding code, landed on both in at least
    `-min-cochanges` (2) separate commits) → **coupled**, `diverged` → false_positive only under
    `-w`. `coupled` is a bench class of its own (`bench.Classes`) because a co-change proves the two
    are kept in step and nothing about merging them: mirror and lifecycle pairs (Create/Delete,
    Encode/Decode) co-change exactly as clones do, and the hand reviews call those false positives,
    so labelling them refactor put the two label sources in contradiction. The scorecard gives
    coupled a mean rank and no assertion, and the agreement report marks it `~` rather than
    counting it for or against a hand verdict. Three verdicts are
    reported and never labelled: `synced-once` (one shared change — on moby real about 3 times in
    15, against about 11 in 12 for pairs sharing two or more: one shared edit is mostly a
    code-health pass that happened to reach both, and no subject list keeps up with how those are
    worded), `lagged` (the same change reached the other side in a later commit — about 2 of 8 on
    kubernetes, where a rollout reaches unrelated functions over years) and `unpropagated` (a fix to
    one side whose old lines the other still carries — history cannot say which side was wrong; on
    cobra it was the fixed side, a bad copy). Not evidence for a parallel edit: sweeps over more
    than 10 functions, a change applied alike to more than 4 functions in one commit, an exact edit
    delta made to more than 4 functions anywhere in the history (a campaign: `klog.Infof` →
    `ErrorS`), and commits whose subject says a tool, a move or a refactor made them. Extraction and
    consolidation ignore the subject — they demand code moved or a call site rewritten, and
    "Refactor: extract selectSeriesSet" is exactly the extraction it names. Output is the bench
    labels format plus an `evidence` list naming commits, so `DOPPEL_BENCH_LABELS` scores it
    unchanged; `-r <url> -p <pin>` runs it outside the ladder. Pairs between two same-named
    functions in one file (two `init`s, or functions in a bundled script) are skipped and counted on
    stderr — hugo 157, prometheus 6: the labels format names a side by name and file, and the walk
    follows a name through a file, so neither could say which one a verdict is about. hugo's 22nd
    label was one of them, its two sides one key until schema 12.

    **Measured over the whole ladder and kubernetes** (labels emitted, refactor + coupled): cobra
    0 + 4, chi 6 + 2, conc 0, gin 7 + 7, hugo 9 + 12, prometheus 43 + 73, moby 33 + 67; kubernetes
    (v1.31.0 pin, 95 867 pairs, 41 544 commits, ~17 minutes, ~4GB) 459 before the split, not re-run.
    Ranked, coupled pairs sit *higher* than refactor ones on every rung with both (moby mean 689
    against 1 684, prometheus 623 against 1 359, hugo 399 against 1 072): a pair maintainers
    pulled a helper out of shares a part, not a body, and the shape-squared key buries exactly
    that. On the large rungs both classes sit deep: recall is fine (2 of ~260 never retrieved) and
    ranking is not. Hand-checked samples read extracted 8 of 8 plausible on
    each of prometheus, moby and kubernetes, and synced about 9 of 10 on kubernetes and 11 of 12 on
    moby. **No consolidation survived anywhere**: every candidate an earlier rule accepted was a
    rename, a replacement, a move or a coincidental line match, so history is a source of refactor
    and coupled labels, not merge labels. **On cobra it now decides 0 of the 18 hand-labelled pairs** — the two
    it agreed with under `-min-cochanges 1` each share a single change, and the hand-labelled merges
    were written once and barely edited. It covers a different region from a hand review: pairs
    maintainers had to keep in step. Every exclusion above was added because kubernetes or moby
    produced the false evidence; the small rungs are too small to show any of it. Treat the output
    as proposed labels to review, never as a committed review; a co-change proves coupling, not
    mergeability, and accessor families and mirror pairs (Create/Update) co-change too.
  - **The cost study** (`scripts/cost-study.sh`, `task cost-study CORPUS=…`, `historylabel study` /
    `summarize`) reuses that walk on a time split. doppel analyses the tree at T, two years before
    the pin. Its top 50 and ranks 51-500 are then compared with three matched controls per pair
    (same locality class, same size buckets, never a reported pair) on what happened in T..pin.
    The walk starts at T (`walk`'s `since`), so `judge` runs unchanged on in-window edits only.
    The design, metrics and decision rule were committed before any number was read, and they
    live with the results in `examples/cost-study.md`.
    **Measured on cobra, gin, prometheus, hugo and moby: evidence of cost by that rule (4 of 5).**
    That rests on controls that almost never co-change, on clustered events (gin is one commit),
    and on an instrument that favours alike bodies. So it says doppel's pairs cost more than
    matched random pairs, not that doppel beats a cheaper similarity detector.
    `interface implementations` is the kind that carries the lagged/unpropagated drift, and
    `thin wrappers` carry none. The study found `histName`: doppel names generic methods
    `*T[K].M` and the walk's parser `*T.M`, so before it every generic method was untracked,
    in `history-labels` too.
  - **Rolling origins** (`scripts/rolling-origin.sh`, `task rolling-origin CORPUS=…`, `historylabel
    rolling-summary`) re-run the ranker- and clone-outcome comparisons at earlier origins T_k,
    each judged only on its own window T_k..T_{k−1}, so no outcome is counted twice. T_k steps
    back from the cost study's T by its window length; `ranker-outcomes.sh -t/-p/-n` is the
    explicit-window seam, and with neither it reads the cost study's T as before. The rule, the
    pooled verdict (a unit-stratified bootstrap, corpora weighted equally) and the results are
    in `examples/rolling-origin.md`.
  - `Corpora` (corpora.go) pins seven public Go repos at release tags, ordered old-and-complex
    to new-and-narrow (moby 8003 funcs → conc 81). Only coordinates are committed; `Fetch`
    shallow-clones into `Root()` (`$DOPPEL_CORPORA`, else user cache) and verifies HEAD against
    the manifest, so a moved tag fails loudly instead of silently changing every example.
    `Root()` is deliberately outside the working tree — a corpus under it would be walked by
    `doppel analyze .` on this repo. Annotated tags need their **peeled** commit
    (`git ls-remote <repo> refs/tags/<tag>^{}`), which is what bit the first version of the
    manifest.
  - `pipeline.go` is the ranking-relevant pipeline as a library (`Load` + `Run` stages +
    `Analyze` + `RankKey`), shared by the golden scorer and `BenchmarkCorpus`. Culture, habitats
    and arenas are deliberately absent: they annotate, they never rank. `bench.RankKey` is a
    call to `analyzer.RankKey(p, DefaultRankOptions())` — one definition, so the scorecard's
    printed key cannot drift from the ranking. `Reretrieve(opt)` re-runs retrieval → pairs →
    compare under different `retriever.Options`, reusing tags, IC, graph and docs (exact: none of
    Options reaches them); `Rescore(onto)` re-runs compare alone.
  - **Measurement seams**, all no-ops at defaults and pinned as such: `fingerprint.Weights` /
    `SimilarityWith` (the production path is `Similarity` = `DefaultWeights()`; the blend is the
    same four-term sum in the same order, bit-identical), `retriever.Options.Weights` (zero value
    = defaults; cmd never sets it), `analyzer.RankOptions{TrophicPower, TestCallDiscount}` /
    `SortForReportWith` (power 2 uses `t*t`, not `math.Pow`, so the default key is byte-identical),
    and `ontology.WithWeightsOver(base, overrides)`. Options and arguments, never package globals.

    The last one is reweighted **over the run's own vocabulary**, and that is a rule with a history.
    `ontology.WithWeights(overrides)` is the same seam over `Default()` — the fourteen-leaf *seed*
    concept table — and for a while every bench variant used it: `Rescore(WithWeights(…))`, then
    `Rescore(Default())` to restore. But a run reasons over `WithConcepts(Default(), …)`, whose
    concept leaves are the learned IDs, and `Ontology.LCA` fails for any ID it has not heard of —
    so under the seed vocabulary every non-exact concept pairing (`sql.Open+QueryRow` against a
    sibling under `data_store_access`) silently dropped, the `rel.*` rows measured "weight change
    plus taxonomy collapse", and the restore left the run under the seed vocabulary so every
    variant scored after it was measured against a baseline taken under the derived one. The
    seam now takes the base explicitly; bench snapshots `run.Onto` into `labeledCorpus.onto`,
    reweights that, and restores that. `TestRescoreKeepsDerivedTaxonomy` is the regression: a
    synthetic corpus that grows three learned concepts under production lexicon settings, and a
    retrieved pair whose only concept evidence is a shared ancestor — reweighting the derived
    vocabulary keeps the match and `PatternRelatedness` bit for bit, the seed vocabulary loses it.
    On cobra the correction moved a tenth here and there (three ablation rows by 0.1–0.5, one
    rank variant), because its labeled pairs mostly share concepts exactly; the point is that the
    number measured was not the one the row named.
  - `TestSelfWeight` (guard `DOPPEL_BENCH_SELFWEIGHT=1`) is the label-free weighting experiment:
    `comparator.SignalVector` (the twelve graded signals in `ScoredRelations` order; pinned to
    reproduce `OverlapScore` exactly) over the candidate set versus a null sample
    (`calibrate.SamplePairs`, cross test/prod dropped), Fisher ratio per signal normalized to
    weights, an entropy variant for contrast, each scored via
    `Rescore(WithWeightsOver(run.Onto, …))`. **Measured on cobra and not adopted:** Fisher loads
    0.40 on `exhibits`, 0.18 on `shares_neighborhood`, 0.15 on `calls` and 0.14 on
    `calls_into_concept`, and cuts `called_by` to 0.01 and `declared_in` to 0.01; the labels
    split rather than agree — merge 4.8 / refactor 13.7 / fp 60.5 against the default 5.3 /
    12.8 / 50.5 (entropy 4.8 / 15.3 / 53.0), so the merge and false-positive means improve while
    the refactor mean worsens. The contrast is confounded: what separates *retrieved* pairs from
    random pairs is what retrieval selected for — shared concepts and call-graph adjacency, and
    the concept channel retrieves on exactly the quantity `exhibits` scores — so the experiment
    measures what retrieval wants, not what a reviewer judges. (An earlier reading of this table,
    Fisher on `shares_neighborhood` and `calls` with every label mean worse, was taken before
    membership became coverage-based and under the seed-vocabulary seam described above; the
    weight vectors do not depend on that seam, the rescored means do.) Label-free weighting from
    this corpus alone cannot replace the hand-set table; the harness that could is the labeled
    fitter, once more corpora are labeled.
  - `TestMinIDF` and `TestMinIDFLadder` (guard `DOPPEL_BENCH_MINIDF=1`) measure the information
    floor against the absolute df caps: derived caps, union size, suppressed functions and
    surviving labels per floor on every fetched corpus, plus the labeled rankings where labels
    exist. Asserts nothing; see *Candidate retrieval* for the measured result and why the caps
    stayed absolute.
  - `TestLexiconMembershipLadder` and `TestLexiconMembershipLabels` (guard
    `DOPPEL_BENCH_LEXICON=1`) measure the membership rule: per corpus and per variant, the
    unlabelled share, assignments per function, concept count, largest concept as a share of the
    corpus, the p10/p50/p90 spread of the floors across concepts and how many concepts a
    corpus-relative bar drops, plus the labeled rankings where labels exist. `Run.LexOpt` (and
    `AnalyzeLexicon`) is the seam they score through, the membership analogue of `AnalyzeWith`'s
    vocabulary seam. They assert nothing; see *The learned lexicon* for the measured result and
    why `MaxMemberships` is 3.
  - `TestCalibrate` (guard `DOPPEL_BENCH_CALIBRATE=1`) scores null calibration at rates 0.005,
    0.01, 0.02 and 0.05: re-retrieves at the calibrated threshold and scores both the candidate set
    and the struct-min-filtered view, listing the labels that moved. Asserts nothing.
  - `TestThresholdLadder` (guard `DOPPEL_BENCH_THRESHOLD=1`) and `TestMinNodesLadder` /
    `TestMinNodesDistribution` (guard `DOPPEL_BENCH_MINNODES=1`) are the two floor derivations,
    kept so the shipped defaults are re-runnable rather than numbers in a commit message. The
    threshold ladder scores 0.30–0.60 (flat on cobra, which is why the calibrated median was safe
    to adopt); the min-nodes pair prints each corpus's node quantiles with the two pins that bound
    the floor from both sides, and scores 12–20. Both assert nothing.
  - `TestAblateFingerprint` (guard `DOPPEL_BENCH_ABLATE=1`, `task ablate`) zeroes each of the four
    fingerprint blend components in turn **without** renormalizing the rest — the question is
    whether a component pulls its own weight, not what happens once the others compensate.
    **Measured on cobra: nothing is dead and nothing is harmful.** The merge pairs are completely
    inert (4.5, 6/6, no violations in every row); every single ablation *lowers* the false-positive
    mean, i.e. each component is pushing false positives down and removing any one brings them up
    — WL 47.0→31.0, Flow →39.5, Signature →40.0, Depth →41.0. Zeroing WL improves the refactor
    mean (13.7→11.9) while costing 16 points of false-positive separation, which is a compression
    of the whole ranking rather than a quality gain. Note the contrast with the shingle metric this
    replaced, where zeroing the 0.60 slot *improved* the label means: the T3 metric change is what
    made that slot load-bearing. Depth buys the most separation per unit of weight (6.0 points for
    0.05) and that is *not* a licence to raise it — a single-point ablation on one corpus is a
    direction, not a gradient.

    Two further reasons the table must not be read as a tuning gradient. **It is not stable under
    changes that are not weights**: re-run after the `--threshold`/`--min-nodes` floors moved, the
    same ablation reads Flow and Depth fully *inert* on the false-positive mean and zeroing
    Signature as a 2-point *improvement*, where before the floors moved all four cost separation.
    Only the WL row keeps its sign and magnitude across both. With 2 false-positive and 9 refactor
    labels on one corpus, a 2-point mean move is one pair shifting four ranks — noise, and the
    instability is the proof of it. **Halving the `wl` blend weight is the concrete proposal this
    rejects**: it reads refactor 13.7 → 12.2 (better) against fp 47.0 → 42.0 (worse), and two of
    the three hard assertions are on the false-positive side, so it trades the corroborated
    quantity for the uncorroborated one in the same direction the ablation shows WL is carrying.
  - `TestLenses` (guard `DOPPEL_BENCH_LENSES=1`, `DOPPEL_BENCH_LENSES_EXTRA` for further roots) reads
    every compared pair under the five `fingerprint.Lens`es — skeleton (callee names dropped), shape
    (the production bag), ordered (the role-aware `WLRolesAssign` recurrence), vocab (names and
    literal values kept on the canonical tree), verbatim (the same on the body as written) — each
    scored against its own `LabelWeights`, and logs the exact-agreement classes
    (`LensProfile.Class`: verbatim, renamed, inverse, parameterized, template), the per-lens reading
    of the top 20, and per-label-class mean Jaccard where labels exist. Nothing in production reads
    a lens other than shape, and like the concept views none may be blended into a score without a
    measurement against the labels. **First measurement:** the classes land where they should —
    zarr's `ShuffleCodec.EncodeBytes ↔ DecodeBytes`, its #1 pair, is the one `inverse` (exact shape,
    ordered 0.94); gin's `decodeToml/YAML/XML` and cobra's `MarkFlags*` read `parameterized`; moby's
    `ipvlan/macvlan` forks split into verbatim and parameterized. On cobra's 18 labels the skeleton
    lens separates merge from false positive best (0.95 against 0.44, where shape reads 0.80 against
    0.48 — two of the six merges are templates over different doc writers), vocab ranks false
    positives *above* refactors, and verbatim pushes them lowest. Three false positives and one
    corpus: a direction, not a verdict — and the direction did not survive more labels.
  - `TestLensRank` (guard `DOPPEL_BENCH_LENSRANK=1`) is that verdict: it rewrites only the `wl`
    component of code-shape from a lens (skeleton, ordered, their mean and max, skeleton gated by
    the ordered gap), keeps retrieval and everything else the production run, and scores the labels.
    Private labels come from `DOPPEL_BENCH_LENSES_LABELS` (a directory of `<name>.labels.json`,
    matched to the `DOPPEL_BENCH_LENSES_EXTRA` roots by base name); `TestLenses` with
    `DOPPEL_BENCH_LENSES_DUMP=<dir>` writes the candidate lists to label from — each corpus's top 20
    *plus* the pairs the skeleton lens would promote, because labels drawn from the current top 20
    alone could only ever confirm the ranking under test. **Measured on cobra plus three private
    corpora (84 private labels): no lens beats production, and none is adopted.** Skeleton's cobra
    gain (merge 5.3 → 4.5, fp 50.5 → 54.5) does not generalise — all 15 pairs it promotes on one
    private corpus were judged false positives (one-line wrappers already delegating to a shared
    helper), it pulls false positives *up* on another (fp 272 → 220), and pooled violations go 39 →
    40. Ordered moves nothing anywhere: a mirror pair loses one assignment's labels, a 0.94, which
    no rank notices. What the private labels *did* show is that on two of the three corpora most of
    the labelled top 20 are false positives, overwhelmingly mirror and sibling methods on one
    receiver (Get/Set/Delete, Encode/Decode, Read/Write, Min/Max).
  - `TestOverlapRank` (guard `DOPPEL_BENCH_OVERLAPRANK=1`, same label sources) asks where those
    false positives get their rank: every labelled pair's rank-key factors and twelve overlap
    signals, class means, then the labels ranked with one overlap relation zeroed or the key
    reshaped. **The obvious hypothesis — that shared receiver, package and callers lift sibling
    methods through `OverlapScore` — is wrong.** False positives do not carry more overlap than
    merges (per-corpus means 0.60 against 0.64, 0.61 against 0.49, 0.71 against 0.77), and zeroing
    `bound_to`, `declared_in` or all three locality relations moves violations 39 → 37-39. `calls`
    and `exhibits` are load-bearing: zeroing either costs the merges (pooled merge 10.5 → 15). What
    separates the classes is **code-shape** (merge 0.77-1.00 against false-positive 0.50-0.60) and
    trophic, and the key was only linear in shape, so retrieval mass and overlap outvoted it.
    Raising shape's power in the key is the one lever that moves every labelled corpus the right way
    on merges and false positives: pooled violations 39 → 34 at shape², 31 at shape³, merge mean
    10.5 → 8.5 → 7.4, false-positive mean 212.8 → 215.1 → 220.9, at a refactor cost of 9.8 → 11.5
    → 13.9. **Shape² was adopted** as `analyzer.RankOptions.ShapePower` (see *Two scores*); the test
    keeps a shape¹ row so the measurement that set it stays re-runnable. The labels behind it are
    still largely agent-drafted, so re-run this when they have had a human review.
  - `TestViewsLadder` and `TestViewsBlend` (guard `DOPPEL_BENCH_VIEWS=1`) are the concept-views
    measurement: the first prints, for every fetched rung, how often the shape and feature views
    disagree, in which direction, and the shape×feature quartile grid that judges
    `ViewDisagreeSpread`; the second scores every candidate for the `exhibits` slot — the
    weighted simplex in 0.1 steps, the geometric mean, the max — against the labels through
    `Run.RescoreWith`, and logs which one the stated selection rule picks. Both assert nothing;
    see *Concept views* for the measured result. Like every bench variant they reweight and
    restore `lc.onto`, the run's own learned vocabulary, never `ontology.Default()`.
  - `TestKindLenses` (guard `DOPPEL_BENCH_KINDS="<corpus>=<labels>[=<family-min>];…"`) measures
    per-kind false-positive signals: the five fingerprint lenses beside the facts they cannot see —
    opposite words in otherwise equal names (Encode/Decode, Get/Delete, Min/Max), a shared receiver,
    callee and caller Jaccard, node counts, a shared resolved helper, entry-point names and
    `package main` in different directories. It prints each signal's median per label class, each
    candidate flag's firing rate per false-positive kind, and the labels ranked with a flagged pair's
    retrieval mass discounted. **Measured on the four self-review label sets (236 labels) and held
    out on cobra; detectors, not adopted as a ranking change.** Three flags fire on no merge or
    refactor at all: same receiver with opposite names (17 of 25 mirrors), callee Jaccard below 0.25
    (12 false positives, mostly vocabulary), and a body of at most 30 nodes sharing a resolved helper
    whose names differ under the vocab lens (33 of 44 accessor families, 8 of 20 wrappers; the
    vocab guard is what spares merges, which read vocab 1.00 against 0.49). OR'd and discounted to a
    quarter they take the pooled violations 141 → 105 and false positives in the top 20 43 → 39 at no
    merge cost, and help doppel and zarr clearly, strata slightly, gowl not at all. **Held out on
    cobra they fire on none of its 17 labelled pairs and pull its false positives 14 ranks up (52.5 →
    38.5)**, by demoting unlabelled pairs above them — which fails the false-positive side of the
    adoption rule, and the thresholds were read off the same labels they were scored on. The lens
    `inverse` class fires on 1 of 25 mirrors, matching `TestLensRank`. The largest class, `skeleton`
    (48 of 168 false positives), is separated by nothing: its signals are a refactor's, which is what
    a skeleton is. What would change the verdict is labels drawn independently of these thresholds.
    The three flags **shipped as pair kinds** instead (see *Pair kinds*); the test's `production:`
    rows score `analyzer.ClassifyPairIn` itself, so the kinds and the measurement cannot drift.
  - `TestEmbedProbe` (guard `DOPPEL_BENCH_EMBED="<corpus>=<labels>[;…]"`) asks whether an embedding
    doppel computes itself, with no model, would separate labelled merges from false positives. It
    scores two readings of a body with its names kept beside the rank key, code-shape and the
    lenses: `chain` (IDF-weighted cosine over token 1/2/3-grams of the body as written) and `dist`
    (a dense embedding trained on the corpus by random indexing, mean-centred). The numbers are
    AUC: the share of (true pair, false positive) combinations a signal orders correctly.
    **Measured on doppel's own labels and on cobra, and not adopted.** On doppel (47 of 60 labels
    still resolve: 8 merges, 30 false positives) every names-kept reading beats code-shape at
    merge against false positive: vocab 0.93, verbatim 0.93, chain 0.94, dist 0.96, against shape
    0.84 and the rank key 0.71. On its four mirror pairs the rank key reads 0.28 and shape 0.50,
    against 0.88 for vocab and 0.91 for chain and dist. On cobra (6 merges, 2 false positives) the
    lenses tie shape at 1.00 and the soft readings lose, chain 0.75 and dist 0.50, because
    `Gt ↔ Eq` reads dist 0.99, above every labelled merge. A dense embedding puts opposite words
    together: the median opposite pair (get/set, min/max, old/new) is closer than 93% of other
    frequent words on both corpora. No level transfers either: cobra's `MarkFlags*` merges differ
    in one constant and read vocab 0.65, where doppel's `oldMember ↔ newMember` mirror differs in
    one field and reads 0.74. A token reading cannot tell a parameter from a purpose. Labels drawn
    from the report's own top 60 flatter any signal the ranking did not use, and the samples are
    small, so this is a direction. No pretrained model was run. What followed from it: the vocab
    lens is now reported on every pair as named-shape and ranks nothing (see *Fingerprint
    scoring*), and the mirror kind names plain functions (see *Pair kinds*).
  - `TestCalleeDrift` (guard `DOPPEL_BENCH_CALLEEDRIFT=1`, `DOPPEL_BENCH_CALLEEDRIFT_EXTRA` for
    further roots; doppel's own tree is always measured) measures two candidate drift signals
    before either is a kind. **Substitution**: for each scored pair at code-shape ≥ 0.40, the
    resolved internal callees only one side calls are matched greedily across the pair by
    code-shape; a match at ≥ `ForkShapeFloor` means A routes through one helper and B through
    its near-duplicate. **Caller split**: near-duplicate pairs (≥ `ForkShapeFloor`) both of whose
    sides have resolved callers — one corpus using two versions of one thing — with the minority
    caller share and whether the two caller populations share packages. Locality is the Jaccard
    of the two callers' depth-2 balls (query's rule), reported beside both and never folded in.
    **First measurement, not adopted as a kind:** substitution explains 3–11% of pairs with a
    callee gap on the large rungs (cobra 17%, chi 0) and only 3–7% of the pairs `different
    calls` labels (cobra 15%) — that kind is right far more often than not. What substitution
    finds is mostly **layered forks** rather than migrations: ipvlan/macvlan, Histogram/
    FloatHistogram, toml/xml/yaml, Markdown/ReST — the duplication carried its helpers down the
    stack; true old→new substitutions are rare (prometheus's `scrapeLoopAppender`/`V2`).
    Substitution pairs are markedly more local than unexplained ones (moby ball p50 0.78 against
    0.33, prometheus 0.95 against 0.12), but **ball locality fails for interface-dispatched
    methods**, which have no resolved callers: gin's `Bind` family reads 0 in one package. The
    caller split is rarely lopsided (≤ 0.20 minority share on 6–13% of split pairs) and same-package
    splits are dominated by sibling accessors (Flags/PersistentFlags, Infoln/Errorln); the
    cross-package ones with disjoint caller packages are where per-subsystem copies show up
    (doppel's own `concepter.QualifiedName`/`reporter.qualifiedName` 14/2 and the `sortedKeys`
    family, prometheus's `yoloString` ×4, moby's `btrfs`/`quota` dir helpers). That shape shipped
    as the `subsystem copies` pair kind (see *Pair kinds*); the test's last block scores the
    production rule by reach — both sides local, one shared, both shared — and against the labels.
  - `TestGroupedDisplay` (guard `DOPPEL_BENCH_GROUP="<corpus>=<labels>[=<family-min>];…"`) measures
    showing a pair under the row of its family's best-ranked pair instead of on its own row — a
    display change that leaves every rank and score alone. **Measured on the doppel, strata, zarr
    and gowl self-review labels, at each repo's calibrated family-min, and not adopted.** Grouping
    by any family moves labelled true matches into the first 20 rows (doppel 12 → 17) but almost
    all of them arrive as *children* under another pair's row; false-positive heads in the first
    20 rows move by at most two per repo (and rise by one on doppel), because `--max-per-func`
    already keeps a family from filling the top, and 1–3 true matches per repo end up under a false-positive head — the
    failure mode a family row invites, since a quarter of families mix verdicts. Tight rules
    (min edge ≥ 0.90, or ≥ 0.9 × mean) group only pairs far below row 20 and change nothing a
    reader scans first. Grouping shortens a long list by 15–30%; it is not a false-positive lever.
  - `TestBaselines` (guard `DOPPEL_BENCH_BASELINES=1`, `task baselines`) asks whether the full
    ranking beats simple baselines — random, token-shingle Jaccard, code-shape alone, retrieval
    mass alone, overlap alone, a same-package name heuristic — re-ranking doppel's own pool
    (setting A, union and struct-min-filtered) and all pairs on the small rungs (setting B), on
    the cobra hand labels and the history labels. `examples/baselines.md` carries the
    pre-registered rule and the result: **by that rule doppel beats no baseline**. P@20 is 0 for
    every method on the sparse history labels, and the false-positive-mean clause fails even
    against random. Descriptively, the full key is clearly best on cobra's hand labels (P@20 0.70,
    against 0.60 for overlap alone, the hardest baseline there). On history labels **retrieval mass
    alone ranks refactor/coupled pairs better than the full key on 4 of 5 corpora**. That was
    first read as the cost side of the shape² trade. It is **largely label leakage**: every
    history refactor label is an extraction that happened before the pin, so the pair is
    scored after the fix, with both sides calling the new helper (a call-channel token, in
    ~78 of 96) and emptied bodies that trophic² (more than shape²) pushes down. See
    `TestRankingsAt` below for the time-correct measurement. `DOPPEL_BENCH_BASELINES_EXPORT`
    writes every method's ranked list keyed by `snapshot.Unit.Key`, for an outcome study to score.
    Method 8, an external clone detector, is a post-registration addendum: `scripts/clone-baseline.sh`
    runs `dupl` outside the module and `DOPPEL_BENCH_BASELINES_CLONES=<dir>` maps its clone groups onto
    function pairs. It changes no verdict: doppel beats neither dupl row, the false-positive clause
    passing dupl by abstention (it ranks almost nothing). Its one distinctive result is P@20 0.10 on
    prometheus's history labels, the only non-zero P@20 any method reaches on the large rungs.
  - `TestRankingsAt` (guard `DOPPEL_BENCH_RANKINGS_AT=<tree>`, driven by
    `scripts/ranker-outcomes.sh` / `task ranker-outcomes`) is the baselines comparison without
    the leak. It ranks a corpus at the cost study's revision T under doppel and every baseline
    (plus call mass alone and a size-only ranker), over the retrieval union. `historylabel
    compare` then judges each listed pair on T..pin with the cost study's unchanged walk and
    judge, and `compare-summary` applies the rule pre-registered in
    `examples/ranker-outcomes.md` (M1@100, bootstrap CI on doppel minus baseline, 3 of 5
    corpora). **Measured on cobra, gin, prometheus, hugo and moby:** doppel beats token clones,
    code-shape, the name heuristic and random. It is not distinguishable from retrieval mass,
    call mass, overlap or size, and no baseline beats it anywhere. Pure similarity rankers
    surface 3-line bodies nobody edits (M1 0.000). Mass and the key reach the same rate
    through largely different pairs. So the mass factor is load-bearing, and whether overlap,
    shape² and trophic² add value on outcomes is not resolved at this power.
  - `TestCloneRankingsAt` (guard `DOPPEL_BENCH_CLONERANK_AT=<tree>`, driven by
    `scripts/ranker-outcomes.sh -s clones` / `task clone-outcomes`) is the follow-up without the
    two handicaps that study's baselines had: every detector searches the whole T tree rather
    than re-ranking doppel's union, and has a size floor. It lists doppel (the ranker-outcome
    study's list, reproduced exactly) beside dupl at t=100 and t=50, run on the T tree, and
    exact all-pairs token-shingle Jaccard and code-shape with the floor in syntax nodes
    (`allPairsTop`, per-row top-K then a global cut, pinned against brute force by
    `TestAllPairsTopIsExact`). Nodes because dupl's "tokens" are serialized AST nodes. Judged
    unchanged by `historylabel compare`. `compare-summary -reference <dir> -overlap` adds the
    list-identity check and the overlap/size/event-count table, and without those flags renders
    exactly as before. **Measured on the same five corpora, by the rule pre-registered in
    `examples/clone-outcomes.md`:** doppel beats token Jaccard with no floor and with a
    100-node floor. It is not distinguishable from dupl at either threshold, token Jaccard at 50
    nodes, or code-shape at 50 nodes, and nothing beats it anywhere. So most of the earlier win
    over similarity rankers was the missing floor, and a claim that doppel beats traditional
    clone detection on outcomes is not supported. Each corpus's difference comes down to a few
    commits: gin's `Engine.Run*` family (10-16 lines, below any clone floor) for doppel, moby's
    `client.*Prune` methods (one commit) for dupl. On prometheus and moby, half or more of a
    floored detector's top 100 is in doppel's.
  - `TestFusionRankingsAt` (guard `DOPPEL_BENCH_FUSION_AT=<tree>`, driven by
    `scripts/ranker-outcomes.sh -s fusion` / `task fusion-outcomes`) lists doppel, dupl at
    t=100 and t=50 and token clones at 50 nodes (`cloneOutcomeLists`' lists, unchanged) beside
    their Reciprocal Rank Fusion with doppel (`rrfFuse`, k = 60, ties on best single rank then
    `(a, b)`, pinned by `TestRRFFuse`). `compare-summary -inputs <clone-outcomes dir> -fusion`
    adds the input-identity check and the fused-minus-input table. **Measured on the same five
    corpora, `examples/fusion-outcomes.md`: no verdict**, because a pre-registered check failed
    — the input lists reproduce, but hugo's and moby's input rate rows do not. The cause is in
    `historylabel compare`: a commit is a sweep when it modifies more than 10 functions *in the
    directories walked*, and those depend on every list in the file, so **a pair's outcome
    depends on what else is judged beside it**. Compare numbers across studies only when they
    were judged in one run. Descriptively, fusion beats doppel nowhere and reads lower on
    prometheus and hugo; it gains only moby's `client.*Prune` sweep, which dupl alone had.
  - **The outcome re-analysis** (`task outcome-reanalysis`, `historylabel compare-summary
    -bootstrap paired|paired-clustered`; default `independent` renders byte-identically) re-reads
    both outcome studies' committed files with two separately pre-registered bootstraps
    (`examples/outcome-reanalysis.md`): paired resamples the union of the two top-100 lists
    jointly, stratified by list membership; paired-clustered resamples connected components of
    pairs sharing an evidence commit. The original verdicts stand as recorded. **Measured:**
    paired adds three wins and doppel's first two per-corpus losses (moby, against dupl t=50 and
    floored code-shape); **paired-clustered turns every "doppel beats it" verdict in both studies
    into not distinguishable**, and nothing beats doppel. doppel's M1@100 on gin, hugo and moby is
    two or three independent commits, so a zero-scoring baseline's lower bound sits at exactly 0;
    only prometheus (26 clusters) has the events to decide. A new outcome study should cluster on
    commits from the start and add independent events (origins, corpora), not depth.
  - **The size-aware rank study** (`TestSizeRankingsAt`, guard `DOPPEL_BENCH_SIZERANK_AT=<tree>`,
    driven by `scripts/ranker-outcomes.sh -s size` and `scripts/rolling-origin.sh -s size`;
    `task size-aware-rank`, `task size-aware-rank-summary`, `task size-aware-rank-golden`;
    `examples/size-aware-rank.md`) tests whether multiplying doppel's key by a duplicated-size
    term closes the gap to clone detectors. Three variants live in `sizeVariants` beside the
    development candidates (`sizeCandidates`), ranked through `analyzer.SortForReportBy` — a seam
    production calls only with `RankKey` — and guarded against the cobra hand labels by
    `TestSizeVariantsGolden` through `ScoreBy`. Two pieces outlive the study. **`historylabel
    compare -sweep-scope commit`** makes a pair's judgment pair-local: the sweep, family, adopter
    and campaign counts read the commit's whole Go diff instead of the directories the run
    happens to walk (`TestCommitScopeIsPairLocal`; default `walked` reproduces every committed
    file byte for byte). Use it for any new outcome study, and never compare its numbers with a
    walked-scope file. **`historylabel size-summary`** pools M1@100 at matched depth (each list
    cut at `min(nX, nY, 100)`) with the paired-clustered bootstrap, corpora weighted equally, and
    a floor of three independent event clusters per unit. Development showed every size *reward*
    lifts one large cobra refactor pair above the `MarkFlags*` merges, so the golden merge-mean
    guardrail and a size reward conflict by construction. **Measured on nine held-out rolling-origin
    windows:** K-size (`key × containment × smaller node count`) beats production doppel (+0.010
    [+0.004, +0.018] pooled M1@100) and moves the gap toward four of five detectors while dropping
    one small co-changing pair; K-subtree beats doppel but not the dupl gap; K-floor, the one
    variant inside the guardrails, is not distinguishable. No variant meets every criterion, and
    no default moved. At matched depth on the pair-local judge, production doppel itself beats
    dupl t=50 — the rolling-origin "dupl beats doppel" verdict was a one-pair list.
  - **The K-size safety check** (`examples/size-aware-check.md`) asks where K-size makes doppel
    worse. `TestSizeCheckLabels` (guard `DOPPEL_BENCH_SIZECHECK=1`, the private label variables
    `TestOverlapRank` reads; `task size-aware-check-labels`) scores production and the three
    variants against every labelled corpus; its log names private pairs and stays out of the repo.
    `TestSizeCheckTop20` (guard `DOPPEL_BENCH_SIZECHECK_TOP20=<rungs>`; `task
    size-aware-check-top20`) ranks the report's pool under both keys and writes the entering and
    leaving pairs blind to direction, for hand classification. `scripts/rolling-origin.sh` now
    derives T_1 by the cost study's rule from the ladder pin when a rung has no cost study (chi,
    conc; `task size-aware-check-outcomes`). **Measured, and K-size is not safe to propose:** on
    the private labels pooled violations rise 45 → 47 and the merge mean worsens by 18 and 21 ranks
    on two of three corpora, because large mirror and multi-program pairs rise (to ranks 1 and 2)
    over mid-sized exact merges; the false positives in the top 20 hold at 20. On chi, conc,
    cobra and gin it does the opposite — 7 pairs enter the top 20, 1 of them a false-positive
    class, against 6 of 7 leaving. chi and conc cannot judge outcomes: conc has no origin, chi
    k = 1 has 92 commits, and chi k = 2 falls below the event-cluster floor.
  - **The new-codebases study** (`examples/new-codebases.md`, `scripts/new-codebases.sh`, `task
    new-codebases -- select|judge|summary`) is **registered, nothing judged yet**, so its text no
    longer changes (results and departures go in sections of their own) and it runs from a branch
    that starts at the registering commit, never from a newer `master`: do the two published wins (doppel over dupl t=50, K-size over doppel) hold on 30 repositories outside
    the ladder, drawn from a frozen GitHub search in a hash order
    (`examples/new-codebases/frame.tsv`)? `select` applies the admission rules without reading an
    outcome (`TestAdmissionAt` counts the functions and doppel's list at T), `judge` refuses while
    the document is a draft or the committed selection is incomplete, and `historylabel
    repo-summary` prints nothing until every accepted window is judged or recorded as not run.
    **Its interval is over repositories** (`repoInterval`: random subset means, the repository-level
    sign-flip test as an interval), which is what a claim about other codebases needs. The two-level
    bootstrap first drafted was simulated and dropped: it called equal methods different in up to
    4.8% of studies against a stated 2.5%, and missed real effects more often. `TestRepoRuleRates`
    is the simulation for the rule in use; a later study that changes the rule runs it first. A
    repository outside the ladder goes through `cost-study.sh` / `rolling-origin.sh` with `-r <url>
    -p <pin>` and is never added to `Corpora`: a rung also needs a committed example report, a CI
    fetch and a published page. Do not open an outcome file for a repository in that frame before
    the summary has run.
  - **Plant-and-recover** (`TestPlant`, guard `DOPPEL_BENCH_PLANT=1`, `task plant`;
    `plant_test.go`, `plant_ops_test.go`) copies seeded 20-60-node donors of cobra, chi, conc, gin
    and this tree under go/ast operators whose effect is known by construction, in about 35
    seconds. *Canon-covered* operators are hard-asserted: the WL bag must equal the donor's, and
    the code-shape must equal the donor's self-score too, except for `guard-else`, whose nesting is
    read from the body as written. *Equivalence* operators are reported only, and *drift* at 1, 2
    and 4 edits. Plants are probed as `doppel query` probes, sharing `concepter.Locality` and
    `retriever.ProbeLess` with it. They are also planted into the host, orphaned or with half the
    donor's callers rewired, and ranked at analyze's calibrated defaults, recording the stage that
    dropped each lost pair. Corpus growth is capped at 1% per run. **Seed 1:** all 232 canon plants
    pass. Query recall@5 is 1.00 for canon and equivalence plants and 0.94 for drift. Only 68% of
    exact copies reach the report's top 20, mostly lost to the calibrated struct-min. Measured
    gaps: `rename-in-type` 0.89 (the signature reads parameter names inside function types),
    `negated-if-paren` 0.85 (canon keeps the paren), `else-after-negated-guard` 0.75 (negated-if
    swaps before guard-return lifts), `var-decl` 0.76; literal edits read 1.00. Plants measure
    recall of known forks, not false-positive precision, which stays with the hand labels.
  - `TestSweep` (guard `DOPPEL_BENCH_SWEEP=1`) is the sensitivity sweep: each hand-set constant
    varied one at a time (±50% or the natural alternatives), only the stages it reaches re-run,
    and the labeled rankings reported with a verdict — `inert` (no label moved), `moves`,
    `load-bearing` (a violation, a presence change, or a merge-mean shift ≥ 1.0) — plus the labels
    that moved. It asserts nothing, and it is what first priced the `--min-nodes` default: the WL
    retrieval change tripped `AssertZeroFPInTop20`, the sweep priced the three constants that
    could clear it, and 12 → 18 was adopted on that evidence (`TestMinNodesLadder` later narrowed
    it to 16, the lowest value holding the same pin). **Measured on cobra (18 labels), with the
    `rel.*` rows reweighting the run's own learned vocabulary:** no variant loses a merge pair
    (6/6 retrieved and in the top 50 on every row) and the merge mean stays within 0.5 of its
    baseline 5.3; nearly every sensitivity is in the refactor/false-positive tail. Inert in both
    directions: `MaxConceptDF`. Inert in one: `ChannelK`→8, `Threshold`→0.30, `MaxCallDF`→100,
    `bound_to`×0.5; `TestCallDiscount` (no test pairs under `exclude`). Load-bearing:
    `MinNodes`→12 — the one violation in the table, the `Less` false positive re-entering the top
    20 (it changes which pairs retrieval sees at all — this is the knob, so it should be);
    `MinNodes`→24 merely moves. Largest movers: `MaxLabelDF` (→25 merge 5.7 / fp 46.0, →100 fp
    54.5), `TrophicPower` (→1 merge 5.8, →3 refactor 15.1), `fp.AST`, and among the relations
    `exhibits`, `has_role` and `called_by` (fp 48.5–53.5, merge 5.0–5.5 either way); every other
    `rel.*` row moves a label or two by a rank. Not swept: `ChainTopN` (explanation only),
    `struct-min`/`family-min` (no bench analogue / census only), `ForkShapeFloor` (annotation).
    One corpus is a direction, not a verdict; the gin/chi labels are what would make it one.
  - `TestGenerateExamples` (guard `DOPPEL_BENCH_EXAMPLES=1`) regenerates `examples/<name>.md` by
    running the **built binary** with `cmd.Dir` set to the corpus — not the library — so the
    committed reports are what the documented command actually prints, culture/habitat/arena
    annotations included, with corpus-relative paths. The one stderr line naming a local path is
    filtered out. It also rewrites the ladder table in `examples/README.md` between its two
    markers, from `parseDiagnostics` over the same stderr block each report quotes — so the
    table and the reports cannot describe different runs — and only when **every** rung is
    fetched, because a partial ladder reads as a claim rather than as a partial measurement.
    A file is written only when its content changed modulo the `| doppel |` provenance row,
    which makes the recorded revision mean "where this report's content last moved" and makes
    regeneration idempotent enough for CI to commit. `DOPPEL_BENCH_EXAMPLES_CHECK=1` compares
    instead of writing (`task examples-check`).
  - `TestGeneratePagesSite` (guard `DOPPEL_BENCH_PAGES=<site root>`, relative to the module)
    renders the published site's examples section from the same manifest: one dashboard per
    rung via the built binary, plus the index, whose per-corpus counts are read back out of
    the committed Markdown reports rather than measured again — one analysis per corpus, and a
    card that cannot disagree with the report it links to. `task pages` builds the whole site
    locally.
  - `TestExamplesManifest` and `TestLadderMatchesReports` are the offline half, unguarded and
    in every `go test ./...`: the first asserts each rung has a report quoting the manifest's
    pinned tag and commit and that the ladder markers exist, the second re-derives the whole
    ladder table from the committed reports' diagnostics blocks and requires it byte-identical
    to the committed table. Neither can see a ranking change — only running the tool over the
    ladder measures that — but between them a repinned rung, a hand-edited table and a broken
    diagnostics regex all fail without a clone.

## Rough edges

Known traps, documented so they aren't rediscovered. None are fixed:

- **Lexical fidelity is measured on Go and assumed elsewhere.** `TestLexicalFidelity` scores the
  lexical frontend against `go/ast` on Go corpora at 0.994–0.999 recall and 1.000 precision, but
  Go is a brace language with a keyword-led declaration syntax — the easy case for the block
  rule. Python is exercised by unit tests and by hand (1 761 of 1 813 `def`s on a 75-file
  standard-library corpus, the balance being nested closures, which are dropped by design); the
  other eleven languages in `lexfront.Specs` are the machinery pointed at conventions written
  down from knowledge, not from measurement. Labels for one non-Go corpus would turn a direction
  into a verdict, exactly as the gin/chi labels would for scoring.
- **The lexical frontend has no types, and one-line bodies are its blind spot.** A Python
  `def f(): return x` is not found: the block rule needs a colon that ends its line. The same
  goes for any construct whose body opens more than one line after the header. Both fail toward
  a *missing* unit rather than a wrong one, which is why precision stays at 1.000 while recall
  is what moves.
- **What the Rust lexer still gets wrong is rare, and one edge applies to every language.** The
  lifetime, string, generic, `fn new(` and wrapped-header defects are fixed (see *Frontends*).
  Still open: Rust's nested block comments `/* /* */ */` close at the first `*/`. A
  `fn $name(` inside `macro_rules!` becomes a unit named `$name`. A const-generic default in
  braces ends `angleEnd`, so that `fn` is lost. Swift and C# write `f<T>(` and have
  `AngleTypeParams` off until a tree of either is measured. Kotlin writes `fun <T> f(`, which no
  rule reaches. The edge in every language is in `dropNested`: a nested function whose
  declaration is the first token of its parent's body has `declTok == bodyStart`, the test is a
  strict `>`, and the nested function is emitted beside its parent. That is 64 units on horizon
  and 19 on veloren. Changing it moves every language's output, so it waits for its own
  measurement.
- **A non-Go label bag is real evidence, and it is coarser in two independent ways.** The bag,
  the code-shape score, containment, the compression ratio and the explanation layer all work on
  any frontend's tree. But no `lexfront` language has a canonicalizer, so two bodies differing
  only in a spelling Go would normalize away — early return versus else, `x += 1` versus `x++`,
  operands either way round a commutative operator, locals bound in a different order — stay
  apart. And the tree is a *block* tree, so most interior nodes are `KindOther` and the deeper
  refinement rounds fold in less: an h=3 label summarises a whole guard on a Go body and a
  nesting region on a lexically-segmented one. Both errors point the same way, "less similar
  than they are", which is the direction a reader can act on — but a cross-language recall
  comparison has never been measured, and the numbers in *Frontends* are recall of *units*, not
  of pairs. Nothing here is unfixable in principle: a per-language canonicalizer is a frontend
  concern, and the seam for one already exists (`syntax.Func.Canon`).
- **`tail-guard` reads position, so it can split two bodies it was meant to leave alone.** It
  lifts `if c { B }` into `if !c { return }; B` (or `continue`) only when the if is the last
  statement of a function with no results or of a loop body, so a body ending in that if and a
  sibling with one more statement after it now canonicalize further apart than they were
  written: hugo's `fatalErrorHandler.Stop` (lifted) against `FatalError` (the same if, then
  `f.err = err`) went code-shape 0.70 → 0.52, moby's `restoreHostsPath` against
  `restoreResolvConfPath` 0.77 → 0.61. Measured on the ladder when the rule landed (canon
  `Version` 2), that cost is about as common as the convergence it buys: roughly 1% of scored
  pairs moved by more than 0.005 on each large rung, rises and falls in near-equal number and
  mass (moby 87 up / 95 down, prometheus 100 / 81, hugo 137 / 110), no pair entered or left any
  rung's top ten, and the cobra scorecard moved about a rank per label (merge 4.8 → 5.3,
  refactor 14.9 → 14.0, fp 52.5 → 50.5, all assertions green). The gain sits where one body is a
  deliberate rewrite of the other — `influxdb.tagsFromMetric` (nested) against
  `opentsdb.tagsFromMetric` (`continue` guard) 0.52 → 0.65, a planted early-return copy of
  cobra's `processFlagForGroupAnnotation` 0.85 → 0.98 — which is what an agent rewriting code
  produces and what one team's corpus rarely holds. The planted copy stops at 0.98 because the
  flow and nesting histograms read the body as written (see *Key types*); its WL component reads
  1.00. The rule also declines, deliberately, on a loop's trailing `if c { …; return x }`, whose
  second spelling `if !c { continue }; …; return x` it does not reach — the rule's doc says why.
- **Resolver imprecision without go/types.** Call-graph edges are resolved from the AST alone:
  a local variable shadowing an import name is mistaken for the package; an external import whose
  path base equals an internal package name can produce a false edge on a name coincidence; import
  paths whose base differs from the package clause (`yaml.v2`), dot imports, and ambiguous method
  names all fail toward a *missed* edge. Documented at the resolver in
  `internal/concepter/callgraph.go`; the cure for all of them is go/types, deliberately out of
  proportion for this tool.
- **Wu–Palmer depth convention.** `ontology.Relatedness` puts the root at depth 0, so a pair whose
  least common ancestor is the root scores `0`. The textbook formulation puts the root at 1, and
  "correcting" the depths to match would hand every cross-branch pair a nonzero floor and inflate
  every structural score in the report. The redundant explicit guard in `Relatedness` exists to make
  that trap visible.
- **`remote_io` and `fault_tolerance` were unary until ontology 1.1.0.** A taxonomy node with one
  child adds no discriminative power and costs its leaf a level of depth, which *lowers* that leaf
  relatedness to everything. They were kept as the slot future siblings go in, and `grpc_call` and
  `circuit_breaker` are those siblings, arrived. `error_handling` remains unary over
  `error_wrapping` — same reasoning, same future slot.
- **Adjacent pairs and the neighborhood signal.** Two directly-connected functions inherently
  share each other's 1-neighborhood inside their depth-2 balls, mildly favoring adjacent pairs on
  `shares_neighborhood`. The compared counterpart itself is excluded per pair (without that,
  adjacency would be *penalized* instead); the residual bias is accepted at weight 0.030.
- **Retrieval recall is bounded by the channels.** A pair with no shared rare shingle, no shared
  concept, and no shared resolved call is never compared, no matter how alike it is — that is the
  design trade (the old exhaustive `FindSimilar` pass remains available as a library call). The
  worst case of the inverted-index accumulation is `O(cap · postings)`, comfortably sub-quadratic
  at 10k functions (~2.5s on an 8.7k-function corpus, vs ~20s for the old all-pairs pass).
- **Arena equilibria are corpus-relative thrice over.** Tag dfs, association cutoffs, and the
  interaction matrix all move with unrelated code, so a function's profile and state can change
  when the corpus does. Convergence is capped at 64 rounds, not proven (small fitness gaps end
  `capped`, which the debug line shows honestly). A concept can only invade a function through a
  *reported* association — the ecology's cutoffs bound the arena's imagination. On the large
  reference corpus the states degenerate gracefully: ~98% dominance, few coalitions,
  conflict/weak ≈ 0 (any invaded
  candidate carries ≥ ln 2 evidence by construction, so the weak floor rarely triggers).
  Function-vs-function niches, invasion/speciation/overcrowding, dominant-set clustering, and
  Potts-style domains are named future work.
- **Habitat = package is crude, and the subsystem rollup is one level deep.** One Go package can
  host several micro-habitats (handlers next to helpers), and the rollup excuses in only one
  direction — up to the parent directory. A package directly under the root has no parent and
  can never be excused (most of hugo's misfits live in `hugolib`, `resources`, …, which is why
  hugo drops least), and a repo whose packages all sit under one umbrella (`internal/`, `pkg/`)
  gets that umbrella as its only subsystem, which is generous. The delta quantities remain future
  work: Δentropy/fragmentation, phase transitions, chemical potential (marginal duplication
  pressure), git-derived heat, inter-package JS divergence, free energy.
- **Convention entropy is a dispersion proxy, not realization clustering.** It measures how
  predictable each practice is across members, not how many distinct whole realizations exist.
  Habitat fit and misfit notes are corpus-relative like roles and typicality — a function's fit
  can move when unrelated code shifts its package.
- **A distinctive call token can carry a false name.** The call channel inherits the resolver's
  imprecision: a variable-receiver method call resolves only when the method name is unique
  corpus-wide, so on moby every `mu.Unlock()` resolves to `sdjournal.noCopy.Unlock`, the one
  declaration of that name. The lift is real — concurrency functions do unlock far more than the
  corpus does — but the label names one arbitrary declaration rather than the practice. Fixing it
  needs `go/types`; the practice section is now the most visible place this shows.
- **The practice section is bounded by row count, not by importance.** Six concepts, six
  associations per direction, ten drifting functions — and on prometheus that is 6 of 371
  associations and 10 of 32 unusual realizations. Strongest-first is a good proxy and not the same
  thing as most-relevant: a weak association between two subsystems that should never touch may
  matter more than a strong one inside a package. The full lists remain reachable only through the
  library.
- **Typicality is corpus-relative, like roles.** A function's typicality — and whether a pair
  carries a culture note — can change when unrelated code shifts the concept's membership or the
  corpus norm. That is what "normal for this repo" means; same caveat as the role thresholds.
- **The trivial-body floor is two labeled pins wide, and a third constant would still have
  served.** A WL bag gives every body `wlRounds+1` labels per node, and the deep ones are df 1 or
  2 whenever the body is corpus-unique, so a trivial-but-unique one-liner earns maximal-IDF
  evidence that the pattern hierarchy never granted it (see *Fingerprint scoring*).
  `--min-nodes 16` is the shipped answer, and it is now pinned from *both* sides rather than one:
  cobra's `Less` false positive is 15 nodes and must stay out, conc's `Wait` clone family is 16
  and should come in. It is still not the only answer the sweep found — at the old `12`,
  `MaxLabelDF 50→100` also pushed the false positive to rank 21 — but that measurement was taken
  when the pair was retrieved at all; at 16 it never reaches the comparator, so the cap is no
  longer doing that job and loosening it would be tuning a cap to fix a retrieval symptom the
  floor already fixes. Measured on the shipped floors, `MaxLabelDF 100` reads merge 4.5 / refactor
  13.3 / fp 49.0 / no violations — mildly *better* on the one labeled corpus, and still **not
  adopted**: it doubles a cap whose job is idiom suppression on the large unlabeled rungs, which is
  precisely the `MinIDF` situation and gets the same answer. What is missing before it could be
  taken is the large-corpus union-growth and suppression numbers (there is no flag for the cap, so
  it cannot be measured from the CLI) and a second labeled corpus. **One corpus is still a
  direction, not a verdict** — cobra is the only rung
  with labels, and neither pin has been corroborated on gin, chi or the large rungs. The deeper
  option, not attempted: count each *node* agreement once at its deepest agreeing round instead of
  once per round, which would remove the implied-label multiplication (agreeing at h=3 implies
  agreeing at h=0..2) rather than raising a floor to compensate for it. That changes the mass
  definition and needs `WLBag` to retain the node→label chain.
- **The floor is an absolute node count against a corpus-relative problem, and a relative one was
  measured and not needed.** `--min-nodes 18` used to cost conc its shape channel entirely: 81
  functions of three-to-five-line generic pool wrappers, almost none clearing 18 nodes, shape
  admissions **23 → 3**, family census **3 families over 12 functions → none**, and
  `ResultContextPool.Wait ↔ ResultErrorPool.Wait` — genuinely identical, code-shape 1.00 — gone
  from the report. The obvious repair was a quantile of the corpus's own node distribution, the
  way `calibrate` derives thresholds. `TestMinNodesDistribution` measured it and the quantile is
  **not** needed: the two pins are one node apart (15 out, 16 in), so the absolute **16** already
  separates them, and it restores conc to 14 shape admissions and one family. A relative floor
  would also have had to satisfy both pins at once — only `q ∈ [0.38, 0.58]` does — and at
  `q=0.40` it would set chi's floor to 23 and prometheus's to 24 while dropping gin's to 10,
  changing five unlabeled corpora to fix a problem an absolute constant fixes exactly. That is the
  `MinIDF` failure mode, so the same verdict applies: measured, documented, not adopted. What
  would revive it is a corpus whose pins genuinely straddle — a small library needing a floor
  below 16 while a large one needs it above.
- **Trophic similarity of exact mid-frequency twins is 1.0.** Any normalized similarity gives
  identical inputs 1.0; trivia suppression relies on the df cap zeroing *both* sides of the Dice,
  which only engages once the idiom bucket exceeds `MaxLabelDF`. Between df=2 and the cap, exact
  twins read trophic 1.0 with *small* energy — the energy is what ranks, so this is display-level
  nuance, not a scoring bug.
- **Corroborated ranking has thin margins on vocabulary-heavy pairs.** A cross-package true
  clone and a vocabulary false positive can sit ~10-20% apart in key; the golden benchmark
  watches exactly this. Trophic² also discounts non-identical true clones somewhat (the
  production clone sits mid-top-50, not top-20, in the full-population view) — the price of
  demoting skeleton siblings.
- **Generated-code and demo-tree suppression is convention-deep only.** The two historical
  dominators are fixed by the ecosystem's own declarations — `--generated exclude` (default)
  filters files carrying Go's "Code generated ... DO NOT EDIT." marker, and the walker skips
  dot-/underscore-prefixed directories exactly as the go tool does, which is what removed moby's
  all-`.pb.go` top ten and chi's `_examples/` `main`s. But a generator that omits the marker, or
  a demo tree named `examples/` without the underscore, is invisible to both rules, and that is
  deliberate: the alternative is path/name heuristics, which the tagger and retriever refuse
  everywhere else. Narrowing to a subtree remains the answer for focus (`prometheus/tsdb`
  reports the float/int histogram duplication by itself).
- **A calibrated threshold moves between separate `analyze` runs.** The hook half of this is
  fixed — `pinThresholds` derives once per session and supplies the result back, so a baseline
  cannot go incomparable through no pair's fault. Two plain `analyze` runs over a changed tree
  still get different thresholds, which is correct (the corpus changed) but means a report's
  numbers are only comparable to another report at the same stated operating point. Rounding to
  0.01 bounds how often it moves, it does not stop it. Under `--tests include` the null is also a
  two-population mixture (cross pairs are rejected, but test and production bodies are drawn
  together), so the derived floor there describes neither population exactly.
- **Committed examples are regenerated by CI, but only after the fact.** `examples.yml`
  re-runs the ladder on every push to `master` and commits what moved, so the reports and the
  ladder table no longer go stale silently. What it cannot do is tell you *before* you push:
  a PR's reports are whatever its branch inherited, and the bot commit lands afterwards. Run
  `task examples` in the same change that moves ranking and re-read the diff — it is the
  fastest available review of what a scoring change actually did, and `task examples-check`
  is the read-only form. `task golden` is the assertion-backed half of the check; the reports
  are the eyeball half. The **performance table** in `examples/README.md` is still hand-copied
  from a `task bench` run on one machine and still goes stale silently — no run can measure
  another machine's stopwatch. The prose around both tables is hand-written too, so a corpus
  whose character changes leaves the paragraph describing it wrong while every number beside
  it is right.

- **Families overlap, and that is reported rather than resolved.** A function can belong to
  several maximal cliques, so the family list can show it twice; the counts report *distinct*
  functions. Picking one clique per function would be a judgement the tool cannot justify, and a
  partition would have to break a tie no evidence decides. Family membership is also corpus-relative
  in the same way roles and typicality are — the pair graph moves when unrelated code moves — and it
  is bounded by the same retrieval recall the pair list is, except inside a component, where edge
  completion repairs it.
- **The report overview is bounded by node count, not by importance.** The package diagrams show
  the twelve least uniform habitats and the twelve heaviest duplication links, and count the rest.
  On a wide corpus that is a sample, not a summary — the thirteenth link may matter more than the
  first if it crosses a subsystem boundary the tool cannot see. Family diagrams stop at 8 members
  for the same arithmetic reason, so the largest families — exactly the ones a census exists to
  surface — are the ones shown only as prose.
- **SUT-aware test discounting is only as good as call resolution.** A test pair with zero
  informative call tokens keys to zero even when genuinely duplicated (mock-heavy tests whose
  every call is variable-receiver read CallSim 0 — harsh but honest: no call evidence, no SUT
  corroboration). Both label sets pin the behavior; the historical semantic false positive
  (sibling table-driven tests of different calculations) is resolved by this factor, and both
  benchmarks' assertions are green.
- **A pair change is not always attributable to an edit.** Retrieval keeps a bounded top-K per
  function, so adding code anywhere can push a pair out of some other function's channel budget
  without either of its bodies changing. `Delta` marks these with `Attributable=false` and the
  digest counts rather than lists them, but the underlying imprecision is inherent to top-K
  retrieval — the only fix would be scoring all pairs, which is the O(n²) cost retrieval exists to
  avoid. `Digest`, by contrast, is exact: a changed digest always means that function changed.
- **The Stop hook runs a full analysis on every turn.** Cumulative comparison against a fixed
  baseline is what makes the report answer "what has this session done", but it means the whole
  pipeline runs each time the agent finishes responding. At a few hundred functions this is
  imperceptible; on a very large repo it is the first thing to feel. There is no incremental mode
  and adding one would mean caching, which the conventions rule out.
- **Two dev builds are indistinguishable to the comparability check.** `buildVersion` falls back to
  `(devel)` for a plain `go build`, so rebuilding doppel mid-session with changed scoring constants
  leaves a stale baseline looking comparable. Ldflags-stamped releases do not have this problem, and
  the fallback deliberately does not invent a value that would make every baseline stale instead.
  `task build-stamped` is the mitigation when you are mid-session and changing scoring code; plain
  `task build` deliberately stays unstamped, because `git describe --dirty` collapses every dirty
  tree to one string and would hide the failure rather than fix it.

  Two sharpenings, both measured. First, the `(devel)` in that sentence is the *last* fallback:
  on a modern toolchain `debug.ReadBuildInfo().Main.Version` usually resolves to a VCS
  pseudo-version first, so a plain build often does carry a commit. Second, **that commit can be
  the wrong one.** Built inside a `git worktree`, the stamp resolves against the shared git
  directory and reports the *main* worktree's HEAD, not the code being compiled — observed here
  as `v0.1.2-0.…-885cdfc` from a tree whose own HEAD was several commits elsewhere. So the
  fallback is not merely coarse, it can be confidently wrong in exactly the setup an agent uses.
  Hardcoding a base version into `cmd.version` would replace one wrong answer with a worse one
  (every dev build of every tree claiming one identity — the `{{ .Tag }}`-under-`--snapshot`
  failure the release config exists to avoid), so it stays as-is and `task build-stamped` remains
  the answer.

- **`v0.1.0` exists but carries no binaries.** `go install github.com/LukasSelin/doppel@latest`
  works again — `v0.1.0` on `a268368` has the correct module path and the `hook` subcommands, so it
  supersedes `v0.0.1-alpha` (a lightweight tag on the *initial* commit `9c221eb`, whose `go.mod`
  still reads `module github.com/lukse/doppel`; kept rather than moved, because the bench manifest
  already learned that moved tags fail loudly for a reason). But `v0.1.0` predates
  `.github/workflows/release.yml`, so **no archives were ever built for it** — and both READMEs now
  point users at the releases page first. The next tag cut after this change is the first one that
  actually publishes binaries; until it exists, the download instructions describe a release that
  has no assets. Two things to get right when cutting it: use an **annotated** tag, and keep
  `plugin/.claude-plugin/plugin.json`'s `version` in lockstep with it, since the plugin is coupled
  to the binary's `hook <name>` contract.

- **`http_call` on wrapper clients is receiver-convention-deep only.** The historical defects are
  fixed — dead `http.Do` dropped, `http.NewRequestWithContext`/`PostForm`/`Head` added, and
  `extractSignals` now records the tail pair of a nested selector (`c.httpClient.Do` →
  `httpClient.Do`), one level deep — but the wrapper evidence is still the `httpClient` receiver
  name. A wrapper field named `api` or `transport` stays invisible, the nested tail goes exactly
  one level (`a.b.c.Do` records `c.Do`, never `b.c`), and the tag remains deliberately not
  import-based (servers import `net/http` too).

- **The default list cut is only as right as the three kinds behind it.** `--non-merges exclude`
  leaves out every pair `mirror operations`, `thin wrappers` or `different calls` names, and each
  of those rules reads names and call lists. `different calls` is by far the widest (callee Jaccard
  under 0.25: from a seventh of the scored pairs on chi to three quarters on conc, and about half
  on hugo, prometheus and moby) and the one most able to hide a real copy whose two sides happen to
  call different helpers. Nearly all of those pairs rank below any list: across the eight top 20s
  it displaced four, one on chi and three on conc.
  Measured, the default removes 0 to 3 pairs from a top 20 and no labelled merge or refactor on the
  two label sets available here, which are small. The private label sets that measured the kinds
  as a ranking discount were not re-run against the cut. The sentence above the list, `--non-merges
  only` and the uncut JSON are what keep a wrong call visible.
- **The mirror kind cannot tell a direction from a type.** Its word table matches `read`/`write`
  and `get`/`delete` wherever they are the one differing word, so `NewReadClient ↔ NewWriteClient`
  and `NewGetRoute ↔ NewDeleteRoute` read as one operation run backwards. 13 of the 63 pairs the
  plain-function half newly names are of that sort. They are mostly not merges either, but the
  sentence the kind prints about them is wrong, and one (prometheus's two request decoders) is a
  plausible refactor the default list no longer shows.
- **Interface implementations are labeled, not filtered.** Methods satisfying a shared interface
  across sibling packages — a `Validate` per provider — are near-identical by construction and
  unactionable, and on a wide corpus they still crowd the list. The `interface implementations`
  kind names them by a naming rule (same method, same signature, different types), which is
  acceptable as an *annotation* precisely because it cannot be wrong about what it claims (both
  sides do implement that method) while it can be wrong about whether an interface exists — that
  needs `go/types`. Filtering or demoting on the same rule would be the name heuristic the tagger
  and retriever refuse everywhere else, and is deliberately not done.
- **Fork stems are lexical.** `diverged copy` reads version markers in names, nothing else: a fork
  that kept the same name in two packages, or renamed freely, is invisible; `NewClient`/`newClient`
  at high shape is labeled (the rule strips `New`, case falls out); numbered series (`sha256`/
  `sha512`) are excluded by design; lower-case markers inside a word (`Threshold`) are not markers.
  The 0.60 shape floor and the same/sibling-package locality bound the damage.

- **A learned vocabulary costs real time, and the cost is corpus-derived.** moby went from ~1.8s
  end to end to ~9.7s, prometheus from ~2.6s to ~5.5s. Almost none of that is the lexicon itself
  (~1s on moby); it is the stages downstream that now do proportionate work — `culture` models 394
  concepts where it modeled 12, and retrieval's concept channel admits several times more pairs.
  Three pathologies were found and fixed along the way and are worth not reintroducing: the arena
  rebuilt its interaction matrix by map lookup inside the replicator loop (90% of a prometheus run
  once candidate sets grew), `lexicon.assign` scored every unit against every concept's vocabulary
  instead of inverting the index, and `ontology.LCA` allocated a map per call. What remains is
  proportionate, not pathological — but the Stop hook runs a full analysis every turn, so on a very
  large repo this is the first thing that will be felt.
- **A learned concept can be enormous.** moby's largest reads
  `Config.OpenStdin+Config.StdinOnce` and has 922 members — 12% of the corpus. It is real (those
  functions do touch container config) but it is weak evidence, and nothing bounds a concept's size
  directly. IC handles it automatically, which is why nothing does bound it: a concept a tenth of
  the corpus carries contributes almost nothing to any pair that shares it. The df window bounds
  *features*, not concepts, deliberately.
- **Concept identity is corpus-relative, and cross-corpus names do not compare.** Two repositories'
  `sql.Open+QueryRow` concepts are different objects that happen to share a spelling, and within one
  repository a concept's name can change when unrelated code shifts which feature weighs most. This
  is the same caveat roles, typicality and habitat fit already carry, widened to the vocabulary
  itself. `snapshot.Digest` is unaffected — it hashes the fingerprint alone — so `BodiesChanged` and
  the `Attributable` contract still mean exactly what they meant.
- **Seed bias remains.** Fourteen Go-shaped seeds still give some concepts a head start, and a
  seeded concept claims its vocabulary before the emergent pass runs (`claimed` bounds what may
  *found* a cluster, though never what a vocabulary may contain). `TestNoSeeds` bounds how much this
  matters by proving the unseeded path works; it does not remove the bias.
- **Emergent concepts are found per feature-neighbourhood, so recall is per-feature.** A practice
  whose features all fall outside each other's top `EdgeK` associations is not found, the same
  bounded-recall trade retrieval already makes. `MaxEmergentFeatures` (2000) and `MaxUnitFeatures`
  (64) bound the co-occurrence pass and are reported in `Stats` rather than applied silently, but a
  corpus with more than 2000 informative seedable features is sampled, not covered.
- **The graded matcher is not proven optimal.** `SetRelatednessW` keeps the matching itself
  unweighted precisely so the oracle test still certifies the pair *choice*; with confidences in the
  objective, greedy matching genuinely is not optimal in general. The scores it produces are
  therefore a defensible lower bound on the weighted objective, not the objective's maximum. It
  feeds ranking, never a gate.
- **The taxonomy-only disagreement dominates the flag, and that is the finding, not a
  miscalibration.** On every rung with an interior, `taxonomy asserts kinship the vocabularies
  lack` outnumbers the other direction by an order of magnitude (moby 2 652 to 390): two seeded
  concepts under one parent read 0.67 on shape while their vocabularies overlap by almost nothing.
  The flag is doing what it says. The vocabulary-only direction — root-hung concepts made of the
  same things — is the rarer and more actionable one, and the pair line names it; a report that
  wanted to *rank* it would need a blend the labels cannot yet justify (see *Concept views*).
- **The golden benchmark moved slightly the wrong way and was accepted.** On cobra, the only
  labeled corpus: merge mean rank 5.2 → 5.5, refactor 16.1 → 16.8, false-positive 40.0 → 39.0. All
  three hard assertions stay green (6/6 merges retrieved and in the top 50, no false positive in
  the top 20). One corpus is a direction, not a verdict, and the concept channel's recall changed by
  an order of magnitude — gin/chi labels are what would say whether the extra recall is worth the
  drift.
