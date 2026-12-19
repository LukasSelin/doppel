# doppel — Claude Code plugin

[doppel](https://github.com/LukasSelin/doppel) measures architectural erosion: the gap between the
structure a project intends and the one it has, opened one locally reasonable edit at a time. An
agent is where those edits now get made, and it has the same blind spot a human reviewer does — it
sees the change, not the corpus. These hooks close it by putting the corpus in front of the model at
each of the moments it can still act on: before writing, when the target is named, at the last
responsible moment, right after an edit lands, and after the fact.

Five hooks around a Go repo, ordered by when they fire:

- **At session start**, an inventory of the concepts the codebase contains — the session-stable
  framing: which tags exist here, which are absent, the role distribution.
- **At each prompt that names a path**, one line per package it names: how many merge-worthy
  pairs live there — the moment the target is first known and no edit exists yet.
- **Right before each Edit or Write**, an advisory naming the merge-worthy twins of the file
  about to change — the last responsible moment.
- **Right after each Edit, Write or MultiEdit** (opt-in), the near duplicates of any function the
  edit just wrote — the backstop for code nobody checked before writing it.
- **At the end of each turn**, what the session did to the duplication surface — which
  near-duplicate pairs it introduced, which it removed.

## Install

The plugin shells out to the `doppel` binary. It does not bundle one and never downloads one, so
install the binary first — either a prebuilt archive from the
[latest release](https://github.com/LukasSelin/doppel/releases/latest) (linux, darwin and windows,
amd64 and arm64), or:

```bash
go install github.com/LukasSelin/doppel@latest
```

Then add the marketplace and install the plugin:

```bash
claude plugin marketplace add LukasSelin/doppel
```

```bash
claude plugin install doppel@doppel
```

The plugin runs the binary as `doppel`, resolved through your `PATH` — so extracting an archive
is not by itself enough: put the extracted binary on your `PATH` (on Windows, the directory holding
`doppel.exe`). There is no option for an absolute path. There used to be one, `doppel_binary`, but
Claude Code fills `${user_config.*}` in a hook command only from settings you have saved and never
from the manifest's default, so on a fresh install every hook failed with `Plugin option
"doppel_binary" isn't set` until the option was saved by hand. A stale
`pluginConfigs."doppel@doppel".options.doppel_binary` in your settings is now ignored.

Check that the binary the plugin will run works:

```bash
doppel version
```

For the argument behind these placements — why SessionStart is deliberately vague, why the Stop
note costs a turn, why the pre-edit advisory reads session-start facts on purpose — see
[Hooks and the Causal Window](../.github/wiki/hooks.md).

## What each hook does

### SessionStart

Runs a full analysis and adds a short factual summary to the conversation:

```
doppel corpus snapshot of myrepo — 261 Go functions (test functions excluded).
Concept tags present: validation 5, caching 3, error_wrapping 3, mapping 3.
Concept tags with no occurrence in this corpus: concurrency, db_access, http_call, retry, transaction.
Structural roles: leaf 148, orchestrator 49, passthrough 11, utility 55.
Concepts by package: cmd — caching, error_wrapping, mapping, validation; retriever — caching.
Near-duplicate pairs reported at threshold 0.48: 552, of which 101 are merge-worthy.
  parser.TagSignals.AnyIdent <-> parser.TagSignals.AnyImport  shape 1.00  overlap 0.72
  ...
```

The absent-tags line is usually the most useful: "nothing here is tagged `retry`" is a direct answer
where the present-tags list only narrows the search.

The digest also names `doppel query`, which is the agent's follow-up tool: it can pipe a draft of a
function it intends to write into `doppel query --near <package> <root>` and get back the corpus
functions most related to it, nearest-by-call-graph first — answering "does something like this
already exist, and where" before the code is written rather than measuring the duplication after.

It names `doppel verdict` as well, the tool for the other end of a note: when the agent merges a
pair a hook named, or leaves it for a reason, `doppel verdict merged|left|deferred <a> <b> --reason
"..."` saves the decision to `.doppel/verdicts.json` in the labels format doppel's benchmark scores.
No hook reads that file; it is a record of decisions, not a filter. There is one file per
repository, in its main checkout: a session working in a linked worktree (as Claude Code sessions
often do, under `.claude/worktrees/`) writes to the main checkout's file, so its decisions outlive
the worktree. The file stays uncommitted there until somebody commits it. Outside a git repository
it is under `--root`, and `--file` names any other.

It also records a **baseline** — the measurement origin the Stop hook compares against. The baseline
is written once per session; SessionStart also fires on resume and after compaction, and re-recording
then would quietly move the origin so the impact report described the last few minutes instead of the
session.

### UserPromptSubmit

Reads the paths in your message — `internal/billing`, `@internal/billing/service.go`, a
backslash path — confirmed against the corpus, and emits one line per package:

```
doppel: internal/billing (41 functions): 2 merge-worthy pairs within the package and 3 connecting it to others.
```

A bare word is never a mention, because package names are ordinary words (`git`, `main`). Text
the harness delivers rather than you typing it — a background task finishing, another session's
message, a system reminder — is skipped too. A message with no path in it costs nothing: the hook
ends before any analysis. One with a path runs a full analysis, the same cost as the Stop hook, and
needs the session-start baseline.

### PreToolUse (Edit|Write)

Right before a file is edited, names the merge-worthy twins of the functions in it:

```
doppel (as of session start): functions in internal/billing/service.go have merge-worthy twins:
  Service.notifyClaimOpened <-> Service.notifyClaimClosed  shape 1.00  overlap 0.86
```

The facts come from the session-start baseline — the label says so — which is what makes this hook
millisecond-fast on every edit instead of costing a full analysis each time. Each file's advisory
fires **once per session**. It is advisory-only: it never blocks an edit, because a blocking dedupe
hook that misfires on a genuine near-duplicate would be worse than none.

### PostToolUse (Edit|Write|MultiEdit) — opt-in

Right after an edit lands, probes every function in the edited file that is new since session start
or whose body changed, against the repository as it now stands, and names the ones that read as near
duplicates of existing code:

```
doppel post-edit: 1 function just written read as near duplicates of existing code:
  report.unionKeys (new, report/union.go:5)
    ~ store.mergeCounts  store/merge.go:5  code-shape 1.00  containment 1.00  locality 0.00
      kind: subsystem copies — ...
Reusing or extending the existing function avoids a copy; if the new one is deliberately separate, one line saying why is enough.
```

It reports a match only at **code-shape 0.60 or above** — the floor doppel already uses for its
family and fork guarantees — and only when the pair did not already exist at session start (the
PreToolUse advisory covers those). It catches what the Stop hook's bar cannot: a copy of a shared
helper in another package shares no callers and no package with the original, so it is never
merge-worthy and Stop never mentions it. Each pair is said **once per session**, whichever side was
edited, and the Stop hook does not repeat it.

It is **off unless the repository opts in**, because it runs an index of the repository on every
edit (about half a second on a few hundred functions, about a second on several thousand):

```json
{ "hook-probe": "on" }
```

It needs the session-start baseline — it is what "new since session start" is measured against — so
a session that began before the plugin was installed gets silence. Advisory only, like PreToolUse:
it never blocks and never asks for a decision.

### Stop

Re-runs the analysis and reports the difference against the baseline:

```
doppel impact this session: functions 261 -> 262, candidate pairs 551 -> 560, merge-worthy 100 -> 101.
  NEW  parser.sortedSet <-> snapshot.probeSortedNames  shape 0.90  overlap 0.43  (merge-worthy)
  NEW  culture.sortedStrings <-> snapshot.probeSortedNames  shape 1.00  overlap 0.30
  (4 more pair changes from functions edited this session, not listed)
  1 further pair changes involve no function edited this session (retrieval re-ranking).
  Full delta: /tmp/doppel-baselines/1f23b7da….impact.json
```

It is **cumulative**, not per-turn: every turn compares against the same session-start baseline, so
the report answers "what has this session done so far". When nothing changed it prints nothing at
all — a "no changes" line after every turn would only train you to stop reading.

Two things come out of it, and they are not the same report.

**You** get the digest above: the counts, the pair changes, the re-ranking line, the path to the
full delta.

**The agent** gets a much shorter note, and only when the session produced something worth
interrupting for:

```
doppel measured this session's effect on the repository's duplication surface and found 1 new near-duplicate finding:
  billing.ValidateReceiverRef [new] <-> billing.ValidateSenderRef [unchanged]  shape 1.00  overlap 0.71
This is a measurement, not a request. No change is required.
```

Each side is labelled with what happened to it this session — `new`, `edited`, `renamed`,
`moved`, or `unchanged` — so a function just written beside one that already existed reads as
exactly that.

**This costs one extra turn.** A Stop hook cannot put text in the model's context without the
conversation continuing — that is how the harness works, not a choice doppel makes. So the bar for
saying anything to the agent is deliberately high: a *new* near-duplicate that is merge-worthy and
traceable to a function edited this session, or an existing pair whose code-shape your edit raised
past the near-duplicate line. Pairs getting *less* alike, count movements, look-alikes below the
line, and pairs that shifted because the corpus shifted never reach it. Each finding is reported
**once** per session, so a duplicate you leave in place does not interrupt you again on every later
turn.

Set `hook-notify` in `.doppel.json` to change this:

| Value | Behaviour |
| --- | --- |
| `agent` (default) | the note above, plus your digest; costs a turn when there is a finding |
| `user` | your digest only, never continues a turn |
| `off` | silence — the band and pane below included |

`hook-probe` (`on` | `off`, default `off`) turns the PostToolUse probe on for a repository.

### The band and the pane

The Stop hook's transcript digest is not the only place you see this. The plugin also ships a
**mod** (`hooks/register.tsx`), which draws in Claude Code's own interface:

- **A band above the prompt**, one line, after each turn the session has changed something:

  ```
  doppel: renamed 1, new 1; pairs created 3, dissolved 1 — since session start   details  hide
  ```

- **A pane**, opened from the band's `details` or with **`/doppel`** (which toggles it). It opens
  on an **overview**: the merge-worthy pairs the session created or dissolved, one line each with
  the change that explains it, then one line per changed function, and every other pair change as
  a count. Each list is capped and says how many it left out:

  ```
  renamed 1, new 1; functions 3 -> 4

  merge-worthy pairs created 1
    svc.Clip <-> svc.Trim  shape 1.00  (svc.Trim new)

  functions changed 2
    renamed  svc.Total -> svc.Sum
    new      svc.Trim  svc/svc.go:49

  other pairs from these changes: 2 created, 1 dissolved (below merge-worthy)
  ```

  `full report` at the top of the pane switches to the full delta report: what happened to each
  function, with its evidence, then every pair those changes created or dissolved, each with its
  stored `explain:` sentence. It is the same report `doppel diff` prints, and the same lines the
  Stop digests lead with, so the three never disagree. Every opening starts on the overview.

  `open review page`, under the toggle, opens the same delta as a page in your browser — the
  page `doppel diff -o review.html` writes: merge-worthy pairs introduced first, then the ones
  removed, then every function, each pair with its score bars, explanation and file locations and
  a button that copies it as a markdown review comment. The Stop hook writes it beside its report
  each turn; the button hands it to your system's opener (`rundll32` on Windows, `open` or
  `xdg-open` elsewhere), and its path is printed beneath the button in case none answers.

Why it exists: the agent note above has to clear a high bar because a Stop hook cannot reach the
model without continuing the turn. A mod draws in the UI and never touches the model's context, so
the band and pane cost no tokens and no turns, and can show everything the session did rather than
only what is worth interrupting for. `/doppel` answers without a model turn and puts nothing in
the transcript. What the agent receives does not change.

It runs no analysis of its own. After the Stop hook has measured the turn, the mod asks the binary
for the view (`doppel hook view`), which only reads the report that hook just wrote. When there is
nothing to say — a quiet session, one that undid itself, `hook-notify: off` — the band is empty.
`hide` dismisses the band until the session's picture changes.

Where nothing draws (the VS Code chat panel, `claude -p`, cloud sessions) the mod draws nothing and
the hooks behave exactly as before. Mods need Claude Code 2.1.287 or later; an older Claude Code
ignores the module and runs the hooks as it always did. A `doppel` binary older than this
plugin has no `hook view`, and the band then stays empty rather than showing an error.

## Reading the output honestly

The report separates what it can prove from what it cannot, and so should you:

- **Functions added, removed, and bodies changed** are solid. They come from names and from a hash
  of each function's own AST, so nothing outside that function can move them.
- **Pair changes** carry an attribution bit. doppel retrieves a bounded number of candidate
  neighbours per function, so a pair can enter or leave the set without either side being edited.
  Changes traced to a function you actually edited are listed; the rest are only counted, as
  "retrieval re-ranking".
- **Scores are corpus-relative.** Concept weighting is derived from the tag frequencies of the tree
  being analysed, and structural roles from its call-graph degree distribution. Adding unrelated code
  moves both. This is why the impact report leads with identity and not with score movement.

Hook runs deliberately ignore the presentation settings in `.doppel.json` — `top`, `max-per-func` and
`struct-min` — and diff the full candidate set. A pair that fell past rank 20 has not changed, and
reporting it as your session's impact would be wrong. Everything that defines the *corpus*
(`threshold`, `min-nodes`, `channel-k`, `tests`, `calibrate`) is honoured.

The similarity floors are calibrated from the repo itself, and **derived once per session**: the
SessionStart baseline records the operating point and every later hook reuses it. Recalibrating
each turn would let your own edits move the threshold by a hundredth mid-session, which makes the
baseline incomparable and silences the Stop hook for a turn that nothing was wrong with. Pinning
`threshold` in `.doppel.json` turns calibration off, for hooks as for everything else.

## Cost

SessionStart and Stop each run a full analysis of the repository, and UserPromptSubmit runs one
when your message names a path; PostToolUse, when enabled, runs the cheaper corpus-building half
of one per edit. Candidate retrieval is sub-quadratic — inverted
indexes with a bounded top-K per function, not an all-pairs scan — and nothing blocks. On a few
hundred functions this is well under a second; a few thousand still lands in a couple of seconds.
The Stop hook runs on every turn, so on a very large repository it is the first thing to feel.

Each of those analyses has 30 seconds. A tree that needs longer at session start — tens of thousands
of functions, or a folder that holds many repositories — gets no baseline, and every hook then
stays silent for that session. Opening the session inside one repository is the fix for the second.

If it becomes noticeable, **`channel-k` is the lever that works**. It is the per-function per-channel
top-K, so it bounds the candidate set directly; dropping it from 5 to 2 roughly halves the pairs.
`threshold` looks like the obvious knob and mostly is not — it gates admission to the *structural*
channel only, and the concept and call channels bypass it entirely, so raising it prunes far less
than the number suggests. Failing that, remove the Stop hook and keep only SessionStart.

## State

The baseline and the last delta live in `<temp>/doppel-baselines/`, named by a hash of the session
id. The delta file (`<hash>.impact.json`) also carries the band and pane text under `view`, and
`<hash>.review.html` is the review page the pane opens; the Stop hook removes both whenever it has
nothing to report, so neither the band nor the page can outlive the finding. They are never read by `doppel analyze` and never feed any score; losing one costs you a delta
and nothing else. Files older than seven days are swept at session start.

## Running the hooks by hand

Each subcommand reads a hook payload on stdin and writes a hook response on stdout:

```bash
echo '{"session_id":"test","cwd":"'"$PWD"'","source":"startup"}' | doppel hook session-start
```

```bash
echo '{"session_id":"test","cwd":"'"$PWD"'"}' | doppel hook stop
```

```bash
echo '{"session_id":"test"}' | doppel hook view
```

To try a working copy of the plugin, run `claude --plugin-dir plugin` (Claude Code 2.1.287 or
later) and `claude plugin test plugin` for the mod's tests. The hooks and the mod both run `doppel` from your
`PATH`, so a band that stays empty under `--plugin-dir` usually means the binary there is missing or
too old to know `hook view`, not that the mod is broken.

None ever exits non-zero or writes to stderr: a measurement must not be able to break a session.
Silence means "nothing to report" — which is also what you get when there is no baseline yet.
