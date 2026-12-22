# Design brief: structs and other declarations

**Status:** phase 0 is done and **its gate was not met**. On kubernetes 5 of the first 20 pairs were
worth acting on, and 8 were needed. [examples/types.md](../../examples/types.md) has the
pre-registration, the readings and the result. The owner then chose phase 2 alone: `doppel query`
answers for a struct, which passed [its own test](../../examples/type-lookups.md). The report, the hook,
const groups and interfaces are not built. The gap under *Fix first* is closed, by the wider rule of
[#118](https://github.com/LukasSelin/doppel/pull/118) and not the one proposed there. The rest of this
brief is as proposed, measured on doppel at `0e1b1b8`, 2026-12-22.

## Recommendation

Add structs as a **second population with its own score**, reported beside the function pairs and
never mixed into them. Compare two structs by the field names they share, weighted by how rare each
name is in the corpus. Start with Go structs. Interfaces and const groups follow on the same code.

Do not feed types through the function pipeline as extra units. I built that version and ran it:
83–88% of the struct pairs it called merge-worthy share at most one field name, and 23–31% of the
function pairs disappeared from the report. (Both ranges are for the four larger codebases: moby,
prometheus, hugo and doppel itself.)

The signal finds real duplicates, but only on larger codebases, and it needs a human-checked label
set before anything ships. That label set is phase 0, and it is the part that needs you.

## What doppel misses today

A function that copies another is found. A struct that copies another is invisible, although it is
the same erosion: declaring a six-field struct costs less than finding the one that exists.

| Corpus | Pair | What it is |
| --- | --- | --- |
| moby | `containerimage.statusInfo` ↔ `plugin.contentStatus` | the same six fields, in two unrelated packages |
| moby | `dockerfile.identity` ↔ `idtools.Identity` | a private copy of an exported type |
| prometheus | six `aws.*SDConfig` structs | the same ten connection and credential fields, written out six times |
| prometheus | `scaleway.baremetalDiscovery` ↔ `instanceDiscovery` | nine identical fields |
| doppel | `retriever.survLabel` ↔ `fingerprint.LabelCount` | the same four fields, copied one by one |

`doppel query` cannot help at the moment it matters either. Given a struct on stdin it exits with
"no function declarations found".

## Why types cannot go through as they are

**The function score cannot see a field.** Code-shape collapses every identifier to `ID`, which is
what lets a renamed copy match. In a function body the structure left over is informative. In a
struct the names carry most of the meaning, so without them two structs with the same number of
simply typed fields look alike:

| Corpus | Struct pairs at shape ≥ 0.90 | of those, sharing no field name |
| --- | --- | --- |
| moby | 608 | 557 |
| prometheus | 180 | 130 |
| hugo | 255 | 223 |

**Mixing the populations damages the function report.** Every number doppel prints is relative to
the corpus, so adding types moves the scores of functions nobody touched. With structs and
interfaces added as units, at default settings and with no report caps:

| Corpus | Calibrated code-shape floor | Function pairs lost | of those, merge-worthy | Struct pairs called merge-worthy | sharing at most one field name |
| --- | --- | --- | --- | --- | --- |
| moby | 0.35 → 0.43 | 5 823 of 18 806 (31%) | 726 | 545 | 482 |
| prometheus | 0.33 → 0.45 | 3 092 of 13 051 (24%) | 455 | 581 | 480 |
| hugo | 0.34 → 0.45 | 4 231 of 13 492 (31%) | 453 | 327 | 286 |
| doppel | 0.34 → 0.48 | 552 of 2 411 (23%) | 105 | 92 | 79 |

**The names-kept score (named-shape) is not the fix.** It reads types and tags along with names, so
a JSON tag hides a copy. `reporter.CorpusMetrics` and `snapshot.CorpusMetrics` have the same eight
fields and types, and read 0.27.

## Design

### What counts

doppel's pipeline compares *bodies*. A struct, an interface and a const group are instead *sets of
named members*, so one comparison serves all three.

| Declaration | Plan | Why |
| --- | --- | --- |
| Struct, 3 or more fields | phase 1 | 38–123 pairs over the floor on each of the four larger corpora |
| Const group, 3 or more names | phase 4 | few but precise: `tsdb/compression` ↔ `util/compression` is an exact copy |
| Interface, 2 or more methods | phase 4 | weaker finding: Go encourages small interfaces declared by each consumer |
| Function literal in a package `var` | separate change | has a body, so today's pipeline fits it, but it would move function scores. 78 on hugo, under 10 elsewhere |
| Alias, named scalar, func type, plain `var`, type inside a function | out | nothing to compare, or too few |

### How each stage carries over

| Stage | Functions today | Structs |
| --- | --- | --- |
| Population filters | `--tests`, `--generated`, `--exclude`, `--languages` | the same |
| Main score | code-shape | **member overlap**: the same rarity-weighted Jaccard, over field names |
| Second reading | named-shape | **same types**: the share of common fields whose types agree |
| Direction | containment | the same, over fields |
| Context | 12-signal overlap score | twin methods, field-by-field copying, package relation; reported, not summed |
| Candidate retrieval | three top-K channels | none: every pair is scored |
| Floor | calibrated from random pairs | fixed at 0.50 |
| Families | maximal cliques | the same code |
| Concepts, roles, culture, habitats | yes | no: they describe behaviour, and a struct has none |

Three of these need their reasons:

- **Member overlap needs no new arithmetic.** A field set is a label bag with every count at 1, so
  `fingerprint.LabelWeights` and `fingerprint.WLOverlap` score it as they stand. For every pair over
  the floor I compared them with a direct computation, and the largest difference was 4e-16. The
  cross-architecture guarantees come with them. Names are compared lower-cased with underscores
  removed, so `EndpointID` meets `endpoint_id`; an embedded field is named by its type.
- **Every pair is affordable.** All 154 846 pairs of prometheus's 557 structs score in 55 ms on one
  core. There is no top-K budget, so none of the missed-pair caveats the function report carries.
- **Calibration does not carry over.** Two unrelated structs usually share no field name, so the
  usual "1% of random pairs" cut lands at 0.09–0.15, which admits noise. 0.50 is a stated guarantee,
  like `--family-min`.

Field types must be qualified by package before they are compared. moby's `container.DiskUsage` and
`image.DiskUsage` both hold `[]*Summary`, and those are two different types.

### Telling a copy from a boundary

Many identical structs are deliberate: an API type beside the internal one, or a payload type kept
apart so a package imports nothing. This is the main source of noise. I read the top 20 pairs on
each of the four larger corpora and sorted them (full list in the appendix):

| Corpus | Worth acting on | Boundary copy | Leave alone |
| --- | --- | --- | --- |
| moby | 8 | 5 | 7 |
| prometheus | 9 | 5 | 6 |
| hugo | 3 | 4 | 13 |
| doppel | 3 | 17 | 0 |
| **All 80** | **23** | **31** | **26** |

Two pieces of evidence separate the groups usefully:

| Evidence | Worth acting on | Boundary | Leave alone |
| --- | --- | --- | --- |
| Twin methods: the two types have a method pair at code-shape ≥ 0.60 | 14 of 23 | 0 of 31 | 9 of 26 |
| Copied: one function copies at least half the shared fields across, `B{X: a.X}` or `b.X = a.X` | 7 of 23 | 25 of 31 | 8 of 26 |

From these I propose a pair kind, **`boundary copy`**: different directories, copied, no twin
methods. It catches 22 of the 31. It also catches 3 of the 23 worth acting on, and those include the
two clearest finds, `statusInfo` and `identity`. So it should label a pair and not hide it, unlike
the kinds the function list leaves out by default.

The existing `diverged copy` name rule applies unchanged. I tested two other signals and would drop
both: whether some function mentions both types, and whether the field types disagree. Neither
separates the groups.

### Code layout

- `syntax.File` gains `Types []TypeDecl`, each with a name, position and `[]Member` (name, qualified
  type, tag, embedded). `gofront` fills it. `lexfront` leaves it empty, and the report says a
  language's types were not read rather than reporting zero.
- `parser` projects it to a `TypeUnit`, separate from `CodeUnit`. 50 non-test files read `CodeUnit`
  or `syntax.Func`. A kind field on it would need a check in each, and the tables above are what a
  missed check costs.
- A new `internal/members` package scores pairs and builds families. It imports `parser`,
  `fingerprint` and `clique`. `cmd` bridges it to the report, as it does for `culture` and `moves`.
- `snapshot` gains type units and type pairs, which makes it schema 17.

### Where it shows up

1. **`doppel analyze`**: a *Types* section after the families in text and markdown, plus JSON.
   `--types N` bounds it and 0 removes it.
2. **`doppel query`**: a struct on stdin returns the structs closest to it.
3. **Post-edit hook**: "this struct repeats 6 of 6 fields of `plugin.contentStatus`", at the moment
   it is written. This is the surface closest to doppel's goal, and the most annoying if it is wrong,
   so it comes after the labels.

The dashboard, `doppel diff`, `doppel timeline` and `doppel moves` stay as they are in this brief.

## Plan

| Phase | Work | Done when |
| --- | --- | --- |
| 0. Labels | Rebuild the prototype as a guarded test in `internal/bench`. You review the 80 pairs. Fix the ranking key and the gate in writing, then read kubernetes as a held-out corpus. | Of kubernetes's first 20 pairs that are not labelled `boundary copy`, at least 8 are worth acting on |
| 1. Report | IR, `internal/members`, the *Types* section, JSON | On all seven corpora `--format json` differs only by the schema number and the new keys, and the cross-platform and FMA checks pass |
| 2. Query | Structs on stdin | Function output is unchanged |
| 3. Hook | Struct findings in `post-edit`, under the existing `hook-probe` switch | A replay with `scripts/postedit-replay.sh` gives a firing rate you accept |
| 4. Const groups, interfaces | The same scorer, each with its own weights and labels | Its own version of the phase 0 gate |

The gate of 8 in 20 is my proposal, and you may want it stricter. Applied to the pairs I read, that
40% rate is met on prometheus (9 of 16) and moby (6 of 13) and missed on hugo (3 of 20). I chose it
knowing those numbers, which is why it has to be judged on a corpus nobody has read. hugo fails mostly on
one family: eleven parse-tree node structs that share `NodeType`, `Pos` and `tr` and account for 9 of
its 13 leave-alone pairs. Showing a family once instead of as pairs would fix that, and phase 0
should test it.

## Limits

- **Small codebases get nothing.** gin, cobra, chi and conc have no struct pair at the 0.50 floor.
  cobra is the only corpus with committed labels, so the golden benchmark cannot judge this work.
- **The 80 readings are one agent's.** I had the evidence columns in view while sorting, so the
  separation rates above are optimistic.
- **The ranking key is a guess.** The prototype ranks by shared rarity × member overlap², by analogy
  with the function key, with at most two pairs per struct. Nothing has tested it.
- **Copied fields are matched by name only**, without resolving which value they are read from.
- **Exported structs can have users doppel cannot see**, so merging one may break another module.

## Fix first: a gap in today's function report

Two functions with the same name in the same directory and package can never be in one build, because
the compiler would reject the redeclaration. doppel already refuses pairs split by OS or
architecture, but not by a custom tag such as `dedupelabels`. Of the 13 051 pairs it scores on
prometheus, 99 are of this kind, and 74 of those are marked merge-worthy. moby has 3, hugo 2 and
gin 1.

Types hit the same gap: all four of gin's near-identical interface pairs are its `nomsgpack` twins.
The fix is one more rule in `parser.SameBuildUnit` (same directory, package and name, except `init`
and `_`). It should land on its own before phase 1, because it changes function reports.

## Decisions for you

1. **Will you review the 80 pairs?** Everything after phase 0 rests on it. The appendix is laid out
   for that.
2. **Should boundary copies be shown with a label, or hidden by default?** I recommend showing them
   until the labels say the rule is safe. On doppel's own code that means most of the section is
   deliberate copies.
3. **Go only to begin with?** I recommend yes. The other languages would need field extraction in
   `lexfront`, measured the way function extraction was.
4. **Should the build-tag fix go ahead now?** I recommend yes, whatever you decide about types.

## How the numbers were taken

A throwaway prototype, not committed, ran on doppel's own tree and the seven pinned corpora,
downloaded as Go module archives. Function counts match `examples/README.md` exactly on five of the
seven. prometheus and hugo are under 1% short because archives leave out nested modules. Tests and
generated files were excluded, as they are by default. "Struct pairs" means pairs where both sides
have at least three fields, except in the mixed-population table, where the pipeline's own size
floor applied.

## Appendix: the 80 pairs

The top 20 per corpus by the prototype's ranking. *Overlap* is member overlap, *Same types* is the
share of common fields whose qualified types agree, *Copied* is the largest share of common fields
one function copies across, and *Twin methods* counts method pairs at code-shape ≥ 0.60.

<details>
<summary>All 80, with my reading</summary>

| Corpus | # | A | B | Overlap | Same types | Copied | Twin methods | Read as |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| moby | 1 | `nftables.vMap` | `nftables.set` | 1.00 | 0.75 | 0.12 | 0 | act |
| moby | 2 | `ipvlan.endpoint` | `macvlan.endpoint` | 1.00 | 1.00 | 0.50 | 13 | act |
| moby | 3 | `container.NetworkStats` | `types.InterfaceStatistics` | 0.81 | 1.00 | 1.00 | 0 | boundary |
| moby | 4 | `containerimage.statusInfo` | `plugin.contentStatus` | 1.00 | 1.00 | 0.83 | 0 | act |
| moby | 5 | `container.NetworkSettingsBase` | `network.Settings` | 0.76 | 0.78 | 0.89 | 0 | boundary |
| moby | 6 | `network.CreateOptions` | `network.Inspect` | 0.69 | 0.67 | 0.67 | 0 | leave |
| moby | 7 | `network.ServiceInfo` | `libnetwork.ServiceInfo` | 1.00 | 0.75 | 0.75 | 0 | boundary |
| moby | 8 | `api.AllocateNetworkRequest` | `api.CreateNetworkRequest` | 1.00 | 0.75 | 0.25 | 0 | leave |
| moby | 9 | `image.PullOptions` | `image.PushOptions` | 1.00 | 0.75 | 0.25 | 0 | leave |
| moby | 10 | `ipvlan.configuration` | `macvlan.configuration` | 0.68 | 0.78 | 0.44 | 13 | act |
| moby | 11 | `image.InspectResponse` | `image.V1Image` | 0.54 | 0.77 | 0.54 | 0 | boundary |
| moby | 12 | `network.Task` | `libnetwork.Task` | 1.00 | 1.00 | 1.00 | 0 | boundary |
| moby | 13 | `swarm.ConfigReferenceFileTarget` | `swarm.SecretReferenceFileTarget` | 1.00 | 1.00 | 1.00 | 0 | act |
| moby | 14 | `ipvlan.driver` | `macvlan.driver` | 1.00 | 0.75 | 0.00 | 31 | act |
| moby | 15 | `dockerfile.identity` | `idtools.Identity` | 1.00 | 1.00 | 0.67 | 0 | act |
| moby | 16 | `ipvlan.network` | `macvlan.network` | 1.00 | 0.40 | 0.20 | 7 | act |
| moby | 17 | `main.SCTPProxy` | `main.TCPProxy` | 1.00 | 0.00 | 0.00 | 2 | leave |
| moby | 18 | `container.DiskUsage` | `image.DiskUsage` | 1.00 | 0.67 | 0.00 | 0 | leave |
| moby | 19 | `container.DiskUsage` | `volume.DiskUsage` | 1.00 | 0.67 | 0.00 | 0 | leave |
| moby | 20 | `image.DiskUsage` | `volume.DiskUsage` | 1.00 | 0.67 | 0.00 | 0 | leave |
| prometheus | 1 | `testhelpers.RuntimeInfo` | `v1.RuntimeInfo` | 1.00 | 1.00 | 0.00 | 0 | boundary |
| prometheus | 2 | `histogram.FloatHistogram` | `histogram.Histogram` | 1.00 | 0.64 | 0.64 | 9 | leave |
| prometheus | 3 | `main.tsdbOptions` | `tsdb.Options` | 0.59 | 0.71 | 0.89 | 0 | boundary |
| prometheus | 4 | `aws.ECSSDConfig` | `aws.ElasticacheSDConfig` | 1.00 | 1.00 | 0.00 | 1 | act |
| prometheus | 5 | `aws.ECSSDConfig` | `aws.MSKSDConfig` | 1.00 | 1.00 | 0.00 | 1 | act |
| prometheus | 6 | `aws.ElasticacheSDConfig` | `aws.MSKSDConfig` | 1.00 | 1.00 | 0.00 | 1 | act |
| prometheus | 7 | `kubernetes.Endpoints` | `kubernetes.EndpointSlice` | 0.75 | 1.00 | 0.00 | 8 | act |
| prometheus | 8 | `main.agentOptions` | `agent.Options` | 0.83 | 0.64 | 0.91 | 0 | boundary |
| prometheus | 9 | `scaleway.baremetalDiscovery` | `scaleway.instanceDiscovery` | 1.00 | 1.00 | 0.78 | 0 | act |
| prometheus | 10 | `chunkenc.HistogramAppender` | `chunkenc.histogramIterator` | 0.63 | 1.00 | 1.00 | 0 | leave |
| prometheus | 11 | `rulefmt.Rule` | `rulefmt.RuleNode` | 1.00 | 0.57 | 0.43 | 0 | boundary |
| prometheus | 12 | `testhelpers.PrometheusVersion` | `v1.PrometheusVersion` | 1.00 | 1.00 | 1.00 | 0 | boundary |
| prometheus | 13 | `aws.EC2SDConfig` | `aws.LightsailSDConfig` | 0.89 | 1.00 | 0.00 | 1 | act |
| prometheus | 14 | `aws.EC2SDConfig` | `aws.RDSSDConfig` | 0.81 | 1.00 | 0.00 | 0 | act |
| prometheus | 15 | `kubernetes.Ingress` | `kubernetes.Service` | 1.00 | 1.00 | 0.00 | 4 | act |
| prometheus | 16 | `tsdb.HeadAndOOOQuerier` | `tsdb.HeadAndOOOChunkQuerier` | 1.00 | 0.83 | 0.00 | 3 | leave |
| prometheus | 17 | `record.BuffersPool` | `testwal.Records` | 1.00 | 0.00 | 0.50 | 0 | leave |
| prometheus | 18 | `chunkenc.FloatHistogramAppender` | `chunkenc.HistogramAppender` | 0.65 | 0.62 | 1.00 | 11 | leave |
| prometheus | 19 | `chunkenc.floatHistogramIterator` | `chunkenc.histogramIterator` | 0.52 | 0.72 | 0.17 | 10 | leave |
| prometheus | 20 | `kubernetes.Endpoints` | `kubernetes.Pod` | 0.63 | 0.92 | 0.00 | 10 | act |
| hugo | 1 | `pagemeta.DatesStrings` | `pagemeta.Dates` | 1.00 | 0.00 | 1.00 | 0 | boundary |
| hugo | 2 | `pagemeta.DatesStrings` | `pagemeta.FrontmatterConfig` | 1.00 | 0.00 | 1.00 | 0 | leave |
| hugo | 3 | `pagemeta.Dates` | `pagemeta.FrontmatterConfig` | 1.00 | 0.00 | 1.00 | 0 | leave |
| hugo | 4 | `warpc.AvifInput` | `warpc.WebpInput` | 1.00 | 1.00 | 0.25 | 3 | act |
| hugo | 5 | `modules.goModuleOrigin` | `modules.ModuleOrigin` | 0.81 | 1.00 | 1.00 | 0 | boundary |
| hugo | 6 | `privacy.Vimeo` | `privacy.X` | 1.00 | 1.00 | 0.00 | 0 | leave |
| hugo | 7 | `hugolib.pageForShortcode` | `hugolib.pageForRenderHooks` | 0.80 | 1.00 | 0.00 | 1 | act |
| hugo | 8 | `parse.IdentifierNode` | `parse.VariableNode` | 1.00 | 0.75 | 0.25 | 0 | leave |
| hugo | 9 | `parse.IdentifierNode` | `parse.FieldNode` | 1.00 | 0.75 | 0.25 | 0 | leave |
| hugo | 10 | `parse.VariableNode` | `parse.FieldNode` | 1.00 | 1.00 | 0.25 | 1 | leave |
| hugo | 11 | `parse.ActionNode` | `parse.TemplateNode` | 0.88 | 1.00 | 0.00 | 1 | leave |
| hugo | 12 | `warpc.CommonImageProcessingParams` | `warpc.AnimatedImage` | 0.56 | 1.00 | 0.88 | 0 | boundary |
| hugo | 13 | `parse.TextNode` | `parse.CommentNode` | 1.00 | 0.75 | 0.50 | 1 | leave |
| hugo | 14 | `parse.elseNode` | `parse.BreakNode` | 1.00 | 1.00 | 0.00 | 0 | leave |
| hugo | 15 | `parse.elseNode` | `parse.ContinueNode` | 1.00 | 1.00 | 0.00 | 0 | leave |
| hugo | 16 | `parse.BreakNode` | `parse.ContinueNode` | 1.00 | 1.00 | 0.00 | 1 | leave |
| hugo | 17 | `pagesfromdata.BuildInfo` | `pagesfromdata.BuildState` | 0.61 | 1.00 | 1.00 | 0 | act |
| hugo | 18 | `hugofs.componentFsDir` | `hugofs.rootMappingDir` | 0.77 | 0.75 | 0.25 | 0 | leave |
| hugo | 19 | `sitesmatrix.IntSets` | `sitesmatrix.StringSlices` | 0.81 | 0.00 | 0.00 | 0 | boundary |
| hugo | 20 | `parse.DotNode` | `parse.NilNode` | 1.00 | 1.00 | 0.00 | 0 | leave |
| doppel | 1 | `reporter.CorpusMetrics` | `snapshot.CorpusMetrics` | 1.00 | 1.00 | 0.25 | 0 | boundary |
| doppel | 2 | `dashboard.ChangeRow` | `identity.Change` | 0.86 | 0.62 | 0.75 | 0 | boundary |
| doppel | 3 | `dashboard.PairRow` | `identity.PairChange` | 0.86 | 0.75 | 1.00 | 0 | boundary |
| doppel | 4 | `moves.Move` | `reporter.MoveRow` | 0.71 | 0.33 | 0.56 | 0 | boundary |
| doppel | 5 | `dashboard.Move` | `reporter.MoveRow` | 0.68 | 0.90 | 0.80 | 0 | boundary |
| doppel | 6 | `analyzer.SharedChain` | `retriever.SharedLabel` | 1.00 | 1.00 | 1.00 | 0 | boundary |
| doppel | 7 | `analyzer.Retrieval` | `retriever.Candidate` | 0.70 | 0.88 | 1.00 | 0 | boundary |
| doppel | 8 | `fingerprint.LabelCount` | `retriever.survLabel` | 1.00 | 0.75 | 1.00 | 0 | act |
| doppel | 9 | `dashboard.TrackStop` | `identity.TrackPoint` | 1.00 | 0.67 | 1.00 | 0 | boundary |
| doppel | 10 | `cmd.Params` | `snapshot.Params` | 0.52 | 1.00 | 0.80 | 0 | boundary |
| doppel | 11 | `retriever.callIndex` | `retriever.shapeIndex` | 0.71 | 0.40 | 0.00 | 1 | act |
| doppel | 12 | `family.Family` | `reporter.FamilyJSON` | 0.66 | 0.67 | 0.67 | 0 | boundary |
| doppel | 13 | `dashboard.Move` | `moves.Move` | 0.56 | 0.14 | 0.71 | 0 | boundary |
| doppel | 14 | `dashboard.AuditUnit` | `reporter.MemberJSON` | 1.00 | 1.00 | 0.67 | 0 | boundary |
| doppel | 15 | `main.handLabel` | `main.outLabel` | 0.62 | 1.00 | 0.00 | 0 | boundary |
| doppel | 16 | `identity.Function` | `snapshot.Unit` | 0.63 | 1.00 | 1.00 | 0 | boundary |
| doppel | 17 | `family.Stats` | `reporter.FamiliesJSON` | 0.65 | 0.75 | 0.75 | 0 | boundary |
| doppel | 18 | `labels.File` | `main.outFile` | 0.62 | 0.75 | 0.00 | 0 | boundary |
| doppel | 19 | `dashboard.Family` | `family.Family` | 0.57 | 0.80 | 0.80 | 0 | boundary |
| doppel | 20 | `dashboard.AuditBounds` | `dashboard.TimelineBounds` | 0.53 | 1.00 | 0.00 | 0 | act |

</details>
