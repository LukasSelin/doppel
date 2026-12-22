# Do doppel's two best outcome results hold on codebases nobody has looked at?

> **Status: REGISTERED on 2026-12-22.** No outcome has been read for any
> repository this study would use. Nothing below this notice changes from here:
> results go in a section of their own, and any departure from the text is
> recorded there, not edited in. The study runs on the code at `d3067306b`, the
> merge of #117, which this commit leaves unchanged. Select and judge from a
> branch that starts at this commit, not from a newer `master`.

A measurement, not a scoring change: no production default moves, whatever the
result.

## Why

Every outcome study so far reads the same five repositories (cobra, gin,
prometheus, hugo, moby). Two of its results favour doppel or a doppel variant
(`examples/size-aware-rank.md`, nine held-out windows):

- doppel beats dupl at t=50, by +0.035 [+0.007, +0.062] M1@100;
- the K-size key beats doppel's own key, by +0.010 [+0.004, +0.018].

Both rest on few independent events. In doppel's top 100 at the newest
window, linking pairs that share a commit leaves 1, 2, 26, 3 and 2 events on
those five, in that order
(`examples/outcome-reanalysis.md`), and prometheus decides most comparisons.
Their intervals also resample pairs *inside* fixed repositories. They say what
would happen on these five again, not on a sixth.

More depth or more windows of the same five cannot fix that. New repositories
can.

## Decisions

Settled on 2026-12-22, each as proposed.

1. **The two primary questions** are the two above. Both are published claims
   with a direction to confirm.
2. **30 repositories.** See *Sample size*.
3. **The sampling frame** is public Go repositories with at least 10,000 stars,
   created before December 2019. That favours popular applications and says
   nothing about small or private code.
4. **Where it runs**: anywhere that may clone the public repositories it
   selects. The session that wrote this may read only `LukasSelin/doppel`, so
   it cannot run there.

## The code that decides

```
scripts/new-codebases.sh select     # the walk under Repositories -> selection.tsv
scripts/new-codebases.sh judge      # every accepted window -> <corpus>.o<k>.size-outcomes.json
scripts/new-codebases.sh summary    # the rule under Interval and rule -> summary.md
```

`select` and `judge` add no rule of their own to `scripts/rolling-origin.sh`;
they enforce the ones below. All three were rehearsed end to end on copies of
this repository's own history, re-dated to look several years old.

**The interval changed after the first draft.** The draft specified a two-level
bootstrap, resampling repositories and then pairs inside them, and required a
simulation that two equal methods are called different no more often than
stated. It failed that. Drawing 30 repositories from the ladder's own observed
differences, equal methods were called different in 2.9% of studies on H2, and
in 4.8% with 60% of the repositories quiet, against a stated 2.5%. It also
counted the noise inside a repository twice, so on H1 it found an effect 70% of
the published size in 54% of studies. The rule below replaces it. That
simulation was not kept; the one for the rule in use is a test.

## Pre-registration

### What was seen before this was written

- Every published study under `examples/`, in full. Its 14 committed
  `size-aware-rank/*.size-outcomes.json` files were read for *Sample size*.
- **caddy, etcd and traefik** were run through the cost study and the
  size-aware comparison on their newest window, on 2026-12-22, to find out
  whether the scripts work outside the ladder. Read: commit counts per window,
  function counts, union and report sizes, calibrated floors and list lengths.
  **The judged outcomes were not opened.** All three are excluded anyway, so
  nobody has to take that on trust.
- **The frame's metadata**: name, creation date, stars, last push, size. No
  other repository in it was cloned or analysed, so how many of them qualify
  is not known.
- **The rule was chosen** by simulating from those same 14 committed files. No
  new repository informed it.

### Repositories

**Frame.** GitHub's repository search for `language:Go stars:>=10000
archived:false fork:false created:<2019-12-01`, taken on 2026-12-22: 307
repositories, frozen in [new-codebases/frame.tsv](new-codebases/frame.tsv).
December 2019 leaves a year of code before the oldest T.

**Excluded, 10**: the six ladder rungs in the frame (moby, prometheus, hugo,
gin, cobra, chi), caddy, etcd and traefik, and kubernetes, whose history labels
have been read. That leaves 297.

**Order.** Ascending SHA-256 of `new-codebases-1:<owner>/<name>`. Nobody chose
it, and anyone can recompute it. The first 40:

v2rayA/v2rayA, chubin/wttr.in, redis/go-redis, lionsoul2014/ip2region,
sqshq/sampler, ory/kratos, julienschmidt/httprouter, hashicorp/packer,
sundowndev/phoneinfoga, quii/learn-go-with-tests, vitessio/vitess,
charmbracelet/glow, kedacore/keda, GopeedLab/gopeed,
distribution/distribution, hashicorp/consul, 99designs/gqlgen,
GoesToEleven/GolangTraining, flipped-aurora/gin-vue-admin, rs/zerolog,
goreleaser/goreleaser, tinode/chat, kubernetes/kompose, robfig/cron,
txthinking/brook, dstotijn/hetty, dgraph-io/dgraph, go-vgo/robotgo,
centrifugal/centrifugo, micro-editor/micro, sirupsen/logrus,
fullstorydev/grpcurl, google/go-github, gizak/termui, go-resty/resty,
istio/istio, dokku/dokku, miniflux/v2, kopia/kopia, jesseduffield/lazygit

Some are plainly tutorials or quiet libraries. They are not removed by hand;
the rules below drop them or do not.

**Pin.** The latest first-parent commit of the default branch at or before
2026-12-01T00:00:00Z.

**Windows.** Three of two years each, back from the pin, chosen by
`scripts/rolling-origin.sh`: T_1, T_2 and T_3 fall near December 2024, 2022 and
2020. A window is a **unit** when it holds at least 100 non-merge commits
touching `*.go` and doppel lists at least 100 pairs at its T. Both are
rolling-origin's rules, unchanged.

**Accepted.** Walk the order and take a repository when all of these hold:

1. it shares no root commit with an excluded repository, a ladder rung or a
   repository already taken, so a fork's history is not counted twice;
2. windows 1 and 2 are both units, window 1 at the two-year step;
3. it has at most 20,000 functions at T_1, because the all-pairs detectors are
   quadratic. moby has about 8,000.

Stop at **30 accepted**, or at the end of the frame. Window 3 is used where it
is a unit. None of the rules reads an outcome.

A repository that can no longer be cloned, or that cannot be run at all, is
**withdrawn** by hand with a recorded reason, and the next in order takes its
place. A failed clone stops the walk instead of skipping ahead, so a network
error cannot change the sample.

Every candidate walked, its decision and the reason, and every accepted
repository's pin and origins are committed as `new-codebases/selection.tsv`
**before anything is judged**. The excluded repositories' root commits go into
`new-codebases/excluded-roots.tsv` beside it.

### Methods and judge

`scripts/rolling-origin.sh -s size -k "1 2 3"`, unchanged: doppel, dupl v1.1.0
at t=100 and t=50, token clones with floors of 100 and 50 nodes and with none,
code-shape at 50 nodes, and the three size-aware variants, frozen as in
`examples/size-aware-rank.md`. Every list of a unit is judged in one
`historylabel compare -sweep-scope commit` run. doppel runs at its shipped
defaults, built from the registering commit.

### Primary questions

- **H1.** Does doppel beat dupl at t=50?
- **H2.** Does K-size beat doppel?

### Metric

M1@100 at matched depth, as in `examples/size-aware-rank.md`: both lists are cut
at `min(nX, nY, 100)`, and `d = M1(X) − M1(Y)`, where a pair's M1 is
`cochanges / min(editsA, editsB)`.

**One addition, a depth floor of 20.** A unit whose shorter list has under 20
pairs is not scored in that comparison, and is reported. Below 20, one pair can
move `d` by more than 0.05, which is larger than either published effect. List
length is known before the window is read, so this cannot select on outcomes.

### Interval and rule

- **Estimate.** `D` = the mean over repositories of the mean of `d` over that
  repository's scored units. Each repository counts once.
- **Interval.** 97.5%, from random subsets of the repositories (Hartigan's
  typical values): keep each repository with probability one half, average the
  ones kept, repeat 1,999 times with a fixed seed, and take the 25th smallest
  and 25th largest mean.
- **What that guarantees.** It is the sign-flip test over repositories written
  as an interval. If the two methods are interchangeable, repository by
  repository, it excludes 0 at most 2.5% of the time, whatever the differences
  look like and however many repositories are quiet. Pairs inside a repository
  are not resampled: the noise they carry is already in the spread between
  repositories.
- **About seven repositories must differ**, all in one direction, before it can
  exclude 0. With four or five scored it is infinite.
- **No floor on events.** `size-aware-rank.md` pooled only units with three or
  more independent events, because its bootstrap could not resolve the others.
  Repositories can, and dropping quiet ones would select on the outcome. A
  repository with no events counts as `d = 0`.
- **Two questions, one error rate.** Each reads a **97.5%** interval, so
  the chance of any false "beats" across both is at most 5%.
- **Verdict.** X **beats** Y when the interval is above 0, Y beats X when it is
  below 0, and otherwise the two are **not distinguishable**, reported without
  reinterpretation.

### What each result would mean

| | above 0 | not distinguishable | below 0 |
| --- | --- | --- | --- |
| **H1** | doppel's list carries more maintenance cost than dupl's, on Go repositories sampled this way | the published win is not confirmed, and no document may claim doppel beats clone detection on outcomes | dupl's list carries more, stated as plainly |
| **H2** | the size term is worth the work of fixing what it breaks | K-size is dropped unless new evidence appears | K-size is dropped |

**H2 cannot change a default by itself.** `examples/size-aware-check.md` found
K-size unsafe on the hand labels, where it lifts large mirror pairs over real
merges, and outcomes cannot see that cost.

### Sample size

From the 14 committed size-aware files, at the depth floor above, taking each
repository's mean `d`:

| | repositories | mean | SD between repositories |
| --- | ---: | ---: | ---: |
| H1 | 4 | +0.046 | 0.059 |
| H2 | 5 | +0.011 | 0.014 |

cobra drops out of H1 because dupl never lists 20 pairs there. These rows
include the windows K-size was developed on, so its mean is flattering.

How often the rule finds the effect, in 2,000 simulated studies a row, each
drawing its repositories from the ones above (`TestRepoRuleRates`):

| true effect, against the published one | how the simulation makes it | repositories | H1 found | H2 found |
| --- | --- | ---: | ---: | ---: |
| none | the methods swapped in half | 30 | 2.6% | 2.6% |
| none | and 60% of repositories quiet | 30 | 1.7% | 1.4% |
| none | and 80% quiet | 30 | 0.9% | 0.6% |
| 70% | swapped in 15% | 30 | 70% | 70% |
| 50% | swapped in 25% | 30 | 36% | 37% |
| 40% | 60% quiet, none swapped | 30 | 67% | 90% |
| 28% | 60% quiet, swapped in 15% | 30 | 29% | 34% |
| 70% | swapped in 15% | 40 | 82% | 84% |
| 70% | swapped in 15% | 60 | 95% | 96% |
| 50% | swapped in 25% | 60 | 67% | 68% |

The first three rows are the error rate, which must stay near or below 2.5%;
2,000 studies measure it to about ±0.7 points.

**30 finds effects 70% of the published size in about 70% of studies**, not the
80% the first draft implied. The published effects are more likely too large
than too small, since they were noticed for being large. If the true ones are
half as big, 30 will probably not find them, and "not distinguishable" will mean
"smaller than published or absent", not "absent". The spread is estimated from
four or five repositories, so all of this is rough.

### Reported, deciding nothing

- doppel and K-size against the other detectors, and K-subtree and K-floor
  against doppel;
- both primary comparisons under `size-aware-rank.md`'s own rule, unchanged
  (`task size-summary`);
- each window on its own, and `D` with each repository left out in turn;
- independent events per repository, which is what a later study needs to
  choose its size.

### Conduct

- Judging starts only after `selection.tsv` is committed. The summary runs once,
  after every unit is judged. No outcome file is opened before that. `judge`
  refuses to start early, and `summary` prints nothing while a window is missing.
- Nothing is added after the summary has run, whatever it says.
- A unit that takes over two hours or runs out of memory is reported as **not
  run**, in `new-codebases/not-run.tsv`. A repository is withdrawn and replaced
  by the next in order only if that happens before any of its windows is judged.

### Validity checks

- **The old result reproduces.** cobra k = 2, re-run at the registering commit,
  is byte-identical to the committed
  `size-aware-rank/cobra.o2.size-outcomes.json`. If not, the study stops until
  the reason is known.
- **Determinism.** The first accepted repository's window 1 is ranked and judged
  twice, byte-identical.
- **Unresolved functions** are counted per unit, as before.

### Expectations

1. Many repositories will have no event in doppel's top 100, so both estimates
   will be smaller than the published ones.
2. H2 is the likelier of the two to hold. It compares two rankings of one
   candidate pool, so its spread is small.
3. H1 could go either way. dupl's M1 is above doppel's on moby at two of three
   windows.
4. A few repositories will hold most of the events, as prometheus does now.
