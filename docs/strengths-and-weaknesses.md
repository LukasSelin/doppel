# Strengths and weaknesses of doppel

An assessment of commit `0e1b1b8`, made on 2026-12-22 by reading the code, running the tests and
running doppel on itself, on the seven pinned example projects and on the Python standard library.
It describes that commit and will go out of date. Notes marked **Update** record what has changed since;
the rest is as first written.

Numbers under **Measured** were produced for this document on a 4-core Linux machine with Go 1.27.5.
Numbers under **Reported** come from the project's own studies in [`examples/`](../examples/) and
were not re-run.

## Summary

doppel is well built and unusually honest about its own limits. Its results are repeatable, it shows
the evidence behind every finding, and `doppel query` finds an existing copy of a function almost
every time.

The ranked report is weaker than the query. Of the top findings on doppel's own code that the
project has reviewed, about a third are false positives. About a third of planted copies never reach
the top 20. The project's studies also do not establish that its ranking beats an ordinary clone
detector.

The cheapest serious problem to fix is that a Go file with a syntax error is dropped without a
warning. **Update, 2026-12-22:** fixed in [#119](https://github.com/LukasSelin/doppel/pull/119).

## Strengths

### 1. The same code always gives the same report

**Measured.** Three runs on this repository gave the same JSON, byte for byte: one from `.`, one from
another directory using an absolute path, and one limited to a single core. All seven committed
example reports also reproduced on this machine from their pinned sources, apart from the line naming
the doppel version (`task examples-check`).

CI compares Linux, Windows and macOS output byte for byte, and checks that the ARM build does not
round differently. This is what makes comparing two runs meaningful.

### 2. `doppel query` reliably finds an existing copy

**Measured** with `task plant SEED=2`, which copies real functions, changes them in known ways and
asks doppel to find the original:

| Change made to the copy | Copies | Original ranked first | Original in the top 5 |
| --- | ---: | ---: | ---: |
| Renames and rewrites doppel normalises away | 242 | 98% | 100% |
| Same behaviour, written differently | 152 | 96% | 100% |
| Real edits: statements added or dropped, calls or literals changed | 517 | 88% | 95% |

It weakens as copies drift. With four calls swapped, the original is in the top 5 for 11 of 15
copies.

### 3. Every finding can be checked

Each pair carries its two scores, the calls and callers the functions share, and a sentence saying
how the bodies differ. `doppel fingerprint` breaks a score down to the parts that produced it, and
`analyze --decisions` explains why a pair was left out. Nothing depends on a model.

### 4. It measures itself and publishes bad news

The outcome studies fixed their decision rules before looking at results. Several did not support
doppel and were published anyway, and ranking changes that failed their own test were not adopted. Most of
the weaknesses below could be found because the project had already written down the evidence.

### 5. Solid engineering

**Measured.**

- All tests pass, and `go vet` and `gofmt` are clean.
- There are 39,700 lines of Go test code beside 43,800 lines of other Go code.
- Packages with their own tests have 63–100% statement coverage.
- The race detector found nothing in five packages that run work in parallel (`parallel`,
  `retriever`, `culture`, `lexicon`, `calibrate`).
- Cobra is the only direct dependency.

### 6. The Claude Code hooks do not get in the way

**Measured.** Every hook call tried here exited 0 and wrote nothing to stderr. That includes a hook
name that does not exist, and the current plugin's hooks run against the older v0.2.3 release. The
hooks advise and never block an edit.

### 7. It finds functions well without a parser

**Measured** on the Python 3.12 standard library, against Python's own parser: doppel found 99.2% of
13,415 functions, and 99.8% of what it reported was a real function. It misses functions whose body
is on the `def` line (all 36 of them) and skips nested functions by design.

This is about finding functions. Whether the *pairs* it reports outside Go are any good is a separate
question (weakness 6).

## Weaknesses

Ordered by how much they matter to someone relying on the results.

### 1. It is not shown to beat an ordinary clone detector

**Reported.** The studies ask which tool's top 100 pairs later needed the same edit twice.

- [Clone detectors](../examples/clone-outcomes.md): doppel could not be told apart from `dupl`, a
  free clone detector, at either setting tried.
- [Re-analysis](../examples/outcome-reanalysis.md): once edits from the same commit are counted
  together, every win for doppel in the first two studies becomes a tie. Nothing beats doppel
  either.
- [Earlier time windows](../examples/rolling-origin.md): the rule gives `dupl` a win at its more
  sensitive setting, but the result rests on a single pair.
- [Equal-length lists](../examples/size-aware-rank.md): doppel beats `dupl` at that setting and ties
  with it at the default.
- The rolling-origin study also found that the simplest part of the ranking, the amount of shared
  evidence, does as well alone as the full formula.

What is supported: doppel's top pairs do need repeated edits more often than comparable random pairs
([cost study](../examples/cost-study.md)). That is evidence the findings matter, not that doppel
finds them better than something simpler.

**What would help:** more projects with independent maintenance events. The re-analysis says the
next study needs more independent events, not more pairs.

### 2. False positives sit high in the report

**Measured.** 14 of the 20 pairs in the default report on this repository were covered by the
project's own [review](../.doppel/labels.json). Of those, 9 are worth acting on and 5 are false
positives, including numbers 2 and 3. Both of those are a text and a Markdown version of the same
printer.

The review as a whole calls 33 of 60 top pairs false positives, and the project's quality benchmark
fails when run on doppel itself. It passes on cobra, with no false positive in the top 20.

The largest group is functions that share a skeleton but do different work. The project's
experiments found no signal that separates those from real refactoring candidates.

**In practice:** treat the report as a list to review, not a list of things to fix.

### 3. Copies can be missing from the report

**Measured** in the same planted-copy run. Of 95 copies that differ only in ways doppel normalises
away:

| Outcome | Copies |
| --- | ---: |
| In the top 20 | 62 |
| Removed by the shared-context filter (`--struct-min`) | 22 |
| Ranked below 20 | 11 |

The filter asks how much surrounding context two functions share, and it is on by default. A fresh
copy that nothing calls yet has little context, so the filter removes it more often: 16 of 60 such
copies, against 6 of 35 that already had callers.

**What would help:** let near-identical bodies past the filter, or list them separately. Until then,
use `doppel query` or `--struct-min 0` when looking for copies. Setting `--struct-min` also turns off
automatic thresholds for that run.

### 4. Some input problems are silent

**Update, 2026-12-22:** [#119](https://github.com/LukasSelin/doppel/pull/119) fixed the first two
problems below. A Go file with a syntax error is now named in a warning, and the run continues without
it. A path that does not exist is now an error with exit code 1. Skipped files are still not counted,
and a subdirectory that cannot be read is still skipped without a warning.

**Measured.**

- **A Go file with a syntax error disappears.** The run prints no warning, does not mention the file
  and exits 0. A copy inside that file is not reported. The comment on `Parse` in
  `internal/gofront/gofront.go` says the file is "warned about", but the function returns no error,
  so nothing is printed. `CLAUDE.md` lists this as a known issue, and also says in its pipeline
  section that parse errors are warned about.
- **A path that does not exist** prints "No functions found." and exits 0. A typo in a script looks
  like a clean result.
- **A misspelled key in `.doppel.json`** is ignored without comment. This one is deliberate, so that
  old config files keep working.

**What would help:** warn and count skipped files, and return an error for a missing path. Both are
small changes.

### 5. Quality rests on little evidence, and CI does not check it

- Only two labelled projects are public: cobra (18 pairs, 3 of them false positives) and doppel
  itself (60 pairs). Several default settings were chosen or confirmed against cobra alone.
- The other labelled projects are private, so nobody else can reproduce those results.
- The quality benchmark is skipped in `go test ./...` unless the example projects have been
  downloaded, and no CI workflow runs it. A change that made the ranking worse would pass CI.

**What would help:** run `task golden` in the `examples` workflow, which already downloads the
projects, and label one or two more public ones. The project's notes already name gin and chi.

### 6. Languages other than Go get less

The other thirteen languages are read without a grammar. They have no type information, and doppel
does not normalise different spellings of the same logic, so it will miss more copies than it does in
Go. `doppel moves` is Go only.

There are no public labels for any of them. **Reported:** in the one comparison `CLAUDE.md` records,
of pairs agents accepted against pairs they rejected, code-shape ranked non-Go pairs no better than
chance (AUC 0.42, where 0.5 is chance).

### 7. Shared context is partly guesswork, even in Go

doppel matches calls to functions by name, without Go's type checker, and drops a call when the name
is ambiguous. Calls through interfaces and common method names are often lost. That affects the
shared-context score, and so the filter in weakness 3. `doppel moves` does use the type checker, so
the two parts of the tool can disagree about who calls what.

### 8. The output is hard to read

**Measured.** The first pair in the text report takes 32 lines. The full default report on this
repository, 20 pairs and 5 families, is 726 lines.

Many of those lines are extra readings in the project's own vocabulary: `trophic`, `named-shape`,
five concept views, arena profiles. Some, such as `named-shape` and the arena profiles, never affect
the ranking. A newcomer has no quick way to tell which numbers matter.

**What would help:** a short default with names, locations, the two scores and the one-sentence
explanation, and the rest behind a flag.

### 9. The hooks are slow on large repositories

**Measured** on 4 cores:

| Repository | Functions | Session start | End of every turn |
| --- | ---: | ---: | ---: |
| doppel | 1,543 | 2.8 s | 2.8 s |
| moby | 7,658 | 11.6 s | 12.4 s |

There is no incremental mode, on purpose: the project rules out caches. Analysis stops after 30
seconds, so sessions on very large repositories run without doppel.

### 10. The project notes are too big to keep correct

`CLAUDE.md` is 416 KB and about 62,700 words. It is loaded into every Claude Code session here,
costing very roughly 100,000 tokens before any work starts. It mixes rules a contributor must follow
with the history of past experiments, and parts are out of date:

- It says no release has binaries yet. Five do, v0.1.1 to v0.2.3.
- It contradicts itself on whether parse errors are warned about (weakness 4). **Update,
  2026-12-22:** corrected in #119.
- It lists the untested packages as "`clique`, `clique`".

`README.md` has the same problem in places. It still describes the dashboard as a map with
duplication painted on region borders, which was replaced by a treemap. It also says everything runs
offline, but `doppel moves` can download missing Go modules (**measured**, with an empty module
cache). `doppel analyze` does not.

**What would help:** keep rules and commands in `CLAUDE.md`, and move measurements and rejected ideas
to separate files read only when needed.

### 11. One maintainer, and releases lag

One account made 428 of the 450 commits, and the last seven merged pull requests have no recorded
review. The latest release, v0.2.3 from 2026-10-12, is 86 commits behind `master`, so people who
install doppel do not have the recent Rust fixes or the quieter hook messages.

### 12. It cannot be used as a CI gate

`doppel analyze` exits 0 whatever it finds, and there is no option to fail on new duplicates. Given
weakness 2 that is a sensible default, but a team wanting to stop new copies has to script it around
`doppel diff --format json`.

## Limits by design

These are deliberate choices rather than defects:

- It compares code with the rest of the same repository, not with an intended architecture, so it
  cannot report a layering violation.
- It does not use git history as evidence.
- Scores depend on the whole repository, so a pair's score can change when unrelated code changes.
  Scores from two repositories cannot be compared.

## Where it fits

| Use | Fit |
| --- | --- |
| Checking whether a function already exists before writing it | Strong |
| Occasional review of duplication in a Go repository, by someone who knows the code | Good |
| Comparing a codebase before and after a refactor | Good for what happened to each function |
| Languages other than Go | With caution: little evidence, and what exists is poor |
| An automatic to-do list, or a CI gate | Not yet |

## Suggested order of work

1. Warn about skipped files and fail on a missing path (weakness 4). **Update, 2026-12-22:** done in
   #119.
2. Run the quality benchmark in CI (weakness 5).
3. Stop the shared-context filter from hiding near-identical copies (weakness 3).
4. Split `CLAUDE.md` and correct the outdated statements (weakness 10).
5. Shorten the default text report (weakness 8).
6. Label more public projects, then return to whether the ranking beats simpler tools (weaknesses 1
   and 2).

The first two are small. The third changes what gets reported, so it should be measured against the
labels like any other ranking change.
