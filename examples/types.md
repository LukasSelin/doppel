# Do struct pairs pass their gate?

Phase 0 of [the design brief](../docs/design/types.md). doppel is to compare
Go structs by the field names they share and list the closest pairs. The brief
measured that on four codebases and set a gate: before any of it reaches a
report, it has to hold up on a codebase nobody tuned it on. That codebase is
kubernetes.

## Pre-registration

Written and committed **before** the kubernetes archive was unpacked. Nothing
in this section may change after that. Results and the verdict go below it.

### What was seen before this was written

- The brief, with its 80 readings of moby, prometheus, hugo and doppel. They
  are one agent's, and **no person has reviewed them**. They are committed as
  `examples/labels/types/*.labels.json`.
- The output of `TestTypes` on those four codebases, and the source of every
  row it lists there.
- Nothing of kubernetes except what is generally known about it. The archive
  was downloaded and not opened: the module `k8s.io/kubernetes` at `v1.31.0`
  from the Go module proxy, sha256
  `aa0d52efd9dc33a0394f5f7d53d992800f4a57785208dd604acd003a1e0e20fd`.
  It leaves out the staging modules, `k8s.io/api` among them.

### What is under test

`internal/members` at `DefaultOptions()`, with `analyzer.ForkNames`, over the
population `LoadAll` returns: Go structs of three or more fields, tests and
generated files left out.

- **Score.** Member overlap: the Jaccard of the two field-name sets, each name
  weighted by ln(N/df) over the compared structs. A pair needs 0.50.
- **Ranking key.** The shared names' summed weight × overlap².
- **Cap.** At most two rows per struct.
- **`boundary copy`.** Different directories; one function fills one struct
  from the other, field by field, for at least half the shared fields; no
  method pair at code-shape 0.60 or more between bodies of 16 nodes or more.
  Only a keyed literal counts as filling, `B{X: a.X}`. The brief also counted
  assignments, `b.X = a.X`. Nothing in that statement says what type `b` is,
  and on the 80 pairs leaving them out changes no label.

On the 80 pairs the rule labels 22 of the 31 read as boundaries, 2 of the 23
read as worth acting on, and none of the 26 read as leave alone.

### Showing a family once

The brief asked for this to be tested. `Model.Rows` walks the same ranking and
puts the largest family a pair belongs to in its place. A family is three or
more structs, every two of them at 0.50 or more. The first 20 rows that are not
labelled `boundary copy`, both ways:

| Codebase | Pairs: act / boundary / leave / unread | Families once: act / boundary / leave / unread |
| --- | --- | --- |
| moby | 7 / 0 / 7 / 6 | 7 / 0 / 5 / 8 |
| prometheus | 9 / 2 / 6 / 3 | 4 / 2 / 6 / 8 |
| hugo | 3 / 4 / 13 / 0 | 3 / 4 / 7 / 5 (19 rows) |

doppel's own tree has only 13 such pairs and 9 such rows, so it is left out.

It does what the brief hoped on hugo: 13 leave-alone rows become 7. The drop on
prometheus is not a loss. Its nine pairs worth acting on are four findings, one
of which is six AWS configuration structs that took five rows. Every pair the
80 readings call worth acting on is still in the list. **So the report will show
families once.**

I also read the unread family rows, from source and without a second opinion:
1 of moby's 8 is worth acting on, 3 of prometheus's 8 and 1 of hugo's 5. That
puts the family list at 8, 7 and 4 of 20.

### The gate

The brief's, unchanged: of kubernetes's first 20 pairs not labelled `boundary
copy`, at least **8** are worth acting on.

One addition. What ships is the family list, so the same number is asked of its
first 20 rows not labelled `boundary copy`. A family counts once, and is worth
acting on when any two of its members are. **Both lists must reach 8.**

### How the rows are read

`TestTypes` writes a reading sheet: every row of both lists, in name order,
with its source. It holds no score, rank or kind, and does not say which list a
row comes from. Two readers use it, neither seeing the other's answers:

1. a fresh agent, given the sheet, the source tree and the definitions below,
   and not told what the answers decide;
2. me, before looking at any ranked output for kubernetes.

The definitions both use:

- **act**: a maintainer has reason to change this. One declaration could
  replace the others, or the shared fields could become one type each holds.
- **boundary**: the same data on purpose. An API, wire or storage type beside
  the internal one, two versions of one API, or a type repeated so that a
  package need not import another.
- **leave**: the names coincide, or the fields run in parallel by nature, and
  merging would tie together things that change for different reasons.

**The gate passes when both lists reach 8 under both readings.** If the readers
disagree about that, it has not passed, and the disagreement is the result.

If it passes, phases 1 to 3 of the brief go ahead. If it fails, no report,
query or hook surface ships, and the choice goes back to the project's owner.
Either way the readings are two agents', and a person has still to review them.

### What I expect to go wrong

kubernetes keeps several versions of one API type side by side. The boundary
rule needs a function that copies the fields, and kubernetes generates its
conversion functions, which the population leaves out. I expect such pairs to
arrive unlabelled and count against the gate. A rule about versioned packages
would deal with them. Adding it now would be tuning the tool to the codebase it
is about to be tested on, so the rule stays as the brief wrote it.
