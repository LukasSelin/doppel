# Is a struct lookup worth an answer?

[types.md](types.md) tested a *list* of duplicate structs and the list failed
its gate. The project's owner then chose the smaller surface from
[the design brief](../docs/design/types.md): `doppel query` answers for a struct
on stdin, and nothing else shows structs. This page tests that one surface.

A lookup asks less than a list. A list has to interest somebody who asked for
nothing. A lookup answers a person who has just said which fields they need, and
says nothing when it has nothing.

## Pre-registration

Written and committed **before** any of the five codebases below was unpacked.
Nothing in this section may change after that. The result goes below it.

### The test

Take two releases of a codebase about two years apart. Every struct the newer
one has and the older one lacks was, at some point, about to be written. Look
each one up in the older release, and read whether the answer would have been
worth having. `TestLookups` in `internal/bench` does the replay.

| Codebase | Older | Newer |
| --- | --- | --- |
| `github.com/influxdata/telegraf` | v1.27.0 | v1.33.0 |
| `github.com/hashicorp/nomad` | v1.6.0 | v1.10.0 |
| `github.com/hashicorp/consul` | v1.16.0 | v1.21.0 |
| `github.com/argoproj/argo-cd/v2` | v2.8.0 | v2.14.0 |
| `github.com/cilium/cilium` | v1.14.0 | v1.17.0 |

They are archives from the Go module proxy, downloaded and not opened, picked
from the module names alone. sha256 of each, older then newer:

```
telegraf  fa834cf556ce0a66dae74eeee78d2e6342435776b7884e863cdd32855a37f993
          abd529093dc2c6e718b2cc9187461bac9152ec277b9fdf2c7e8dcd6425bd97c3
nomad     10188680186185b1842358fe2881ddc467c3e87b40c6df0c546dd09f6a08bfa1
          edfe5c8015a8049dcc4ed7cd749e3bc98a5a31010fc26223a485b5dcd8b0273d
consul    06d366e290b055421a6a91633743a9f355b7683a3dbe10ae67b27478ee97e399
          4b085bf0b0c4bb9bdf6953d91f5307dbd6ad9e8a25b0cf16c0acbe37753e5e17
argo-cd   62dfc748a8e3becb4be91002bb703f88bf75d846a0016eff6c8d72a9fd0bce00
          cf86f0a6998e78cb7dc63326ae3d182a9c14aacd6ea74d3dd2d46518b839d203
cilium    3ce304548bfa47c2c5a6283616b4311964ed25ac1b26a0aa48d3ee65f99c89b5
          1606f79a7fdd2d0405861118e3271cb0d3ca6dc5e2601372b1978ceb4278b9ac
```

### What is under test

`members.NewLookup` at `DefaultOptions()`: structs of three or more distinct
field names, tests and generated files left out, the new struct counted into
the name weights, every struct at 0.50 field overlap or more, closest first by
shared weight × overlap².

One rule is new. A struct with **more than 10** matches is answered with "this
is how this codebase writes one" instead of a struct to reuse. It was set on
kubernetes, where every list type is `TypeMeta`, `ListMeta` and `Items` and the
next one matches 59 structs.

### What was seen before this was written

The replay on three codebases that were already read, moby v27.0.3 → v28.5.2,
kubernetes v1.29.0 → v1.31.0, and doppel's own tree since 2026-10-10:

| Codebase | New structs | Silent | Moved | Convention | Answered |
| --- | --- | --- | --- | --- | --- |
| moby | 59 | 32 | 24 | 0 | 3 |
| kubernetes | 115 | 85 | 13 | 9 | 8 |
| doppel | 50 | 46 | 1 | 0 | 3 |

A quick reading of my own put 11 of those 14 answers on the useful side. The
rule about conventions was set on this output, so that number proves nothing.

### What is read

- A new struct whose first match is gone from the newer release is set aside.
  The declaration was moved or renamed, and nobody was writing a second one.
- Of the answered lookups, 10 per codebase, or all of them if there are fewer.
  They are drawn by a hash of their names.
- Of the convention answers, 3 per codebase, drawn the same way. These are
  reported and are not part of the gate.

Two readers get the same sheet: the new struct, the first answer and any others
shown, as source, with no score. One is a fresh agent that is not told what the
answers decide. The other is me. Neither sees the other's answers first.

The first answer is read as one of:

- **reuse**: the author had reason to use what is there. As it is, embedded,
  moved somewhere both can import, or with the shared fields pulled into one
  type.
- **related**: not one to merge, but the same data on the other side of an API,
  wire, storage or version boundary. The two will be converted or kept in step,
  and the author should know both exist.
- **noise**: the names coincide, or the fields run in parallel by nature.

### The gate

The lookup ships if, under **both** readings:

- at least **half** of the first answers read are reuse or related, and
- at least **one in five** is reuse.

With fewer than 20 answers to read in total, the test decides nothing and I say
so. If the gate fails, `doppel query` does not learn about structs in this pull
request, and the choice goes back to the owner with the numbers.

The bar is mine. It is lower than a report's would be because the person asked,
and the price of a wrong answer is a few lines read once.
