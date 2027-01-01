package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/LukasSelin/doppel/internal/dashboard"
	"github.com/LukasSelin/doppel/internal/identity"
	"github.com/LukasSelin/doppel/internal/reporter"
	"github.com/LukasSelin/doppel/internal/snapshot"
	"github.com/spf13/cobra"
)

// baselineTTL bounds how long an abandoned baseline survives. Sessions end
// without notice — a crash, a closed terminal — so nothing can be relied on to
// delete its own file; session-start sweeps instead.
const baselineTTL = 7 * 24 * time.Hour

// hookDeadline bounds the one full analysis a hook runs. The plugin gives these
// hooks 120 seconds, and a tree that cannot be analysed at all — a folder
// holding every repository somebody has — spent all of them before the first
// reply of every session started there, for nothing: a killed hook records no
// baseline and says nothing. Giving up is the same silence sooner. Of 1065 real
// session starts that did finish, all but nine took less than this.
const hookDeadline = 30 * time.Second

// hookInput is the subset of the Claude Code hook payload doppel reads.
// Unknown fields are ignored, so the harness can add its own without breaking
// this.
type hookInput struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Source    string `json:"source"`
	// StopHookActive is set by the harness when this Stop hook fires on a turn
	// that a Stop hook already continued. It is the loop guard: a hook that
	// keeps producing output every time it is re-entered never lets the turn
	// end, and Claude Code eventually overrides it with a warning.
	StopHookActive bool `json:"stop_hook_active"`
	// Prompt is the user's message text, present on UserPromptSubmit.
	Prompt string `json:"prompt"`
	// ToolName and ToolInput are present on PreToolUse and PostToolUse.
	// ToolInput is the tool's own argument object; only file_path is read
	// here, which Edit, Write and MultiEdit all carry.
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		FilePath string `json:"file_path"`
	} `json:"tool_input"`
}

// baselineFile wraps a Snapshot with the things that must not live inside one.
//
// A Snapshot has to stay byte-identical for an unchanged tree, which rules out
// a timestamp or an absolute path. Both are still needed — the timestamp to
// sweep abandoned files, the root so that `hook stop` measures the same tree
// `hook session-start` did even if the working directory moved — so they live
// out here, where nothing compares them.
type baselineFile struct {
	Root      string            `json:"root"`
	CreatedAt string            `json:"createdAt"`
	Snapshot  snapshot.Snapshot `json:"snapshot"`
	// Reported is the ledger of findings already surfaced this session, sorted.
	//
	// A delta is cumulative against the session-start origin, so without this a
	// single new duplicate would be reported again on every subsequent turn —
	// and in agent mode would continue every subsequent turn. The ledger rides
	// in the baseline file rather than a second one on purpose: the conventions
	// allow exactly one persisted artifact, and this is a property of the
	// session the baseline already represents. It is never compared, and it
	// never touches Snapshot, which must stay the untouched origin.
	Reported []string `json:"reported,omitempty"`
	// Advised is the pre-tool ledger: relative slash paths of files whose
	// twin advisory has already been given this session. Same mechanism and
	// rationale as Reported — the facts are session-cumulative, so an
	// unremembered advisory repeats on every edit of the same file.
	Advised []string `json:"advised,omitempty"`
	// Head is the commit the tree sat on when Snapshot was recorded, or empty
	// outside a git repository. The Stop hook compares it with the current
	// HEAD to notice the branch moving under the session; see hookgit.go.
	// Like CreatedAt it is never compared as part of a measurement.
	Head string `json:"head,omitempty"`
}

var hookCmd = &cobra.Command{
	Use:   "hook",
	Short: "Claude Code hook entry points",
	Long: "Subcommands intended to be run by Claude Code hooks. Each reads the hook\n" +
		"payload as JSON on stdin and writes a hook response as JSON on stdout.",
	// A subcommand this build does not know — a plugin newer than the binary
	// on PATH — must answer like every other hook failure: nothing on stdout,
	// nothing on stderr, exit 0. Without a Run, cobra answers an unknown
	// subcommand with the help text on stdout, which the harness hands the
	// model as hook context; that happened 414 times in 40 sessions before
	// this was closed. --help still prints the usage.
	Args:               cobra.ArbitraryArgs,
	FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
	RunE:               func(*cobra.Command, []string) error { return emitNothing() },
}

var hookSessionStartCmd = &cobra.Command{
	Use:   "session-start",
	Short: "Record a baseline and describe the corpus's existing concepts",
	Args:  cobra.NoArgs,
	RunE:  runHookSessionStart,
}

var hookUserPromptCmd = &cobra.Command{
	Use:   "user-prompt",
	Short: "Scope the corpus's duplication facts to the packages a prompt mentions",
	Args:  cobra.NoArgs,
	RunE:  runHookUserPrompt,
}

var hookPreToolCmd = &cobra.Command{
	Use:   "pre-tool",
	Short: "Advise on merge-worthy twins in a file about to be edited",
	Args:  cobra.NoArgs,
	RunE:  runHookPreTool,
}

var hookStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Report how much this session changed the duplication picture",
	Args:  cobra.NoArgs,
	RunE:  runHookStop,
}

var hookViewCmd = &cobra.Command{
	Use:   "view",
	Short: "Print the session's band and delta report, as the last Stop hook wrote them",
	Long: "Reads the session id from a hook-shaped payload on stdin and prints the\n" +
		"user-side view the last `hook stop` recorded for it: the one-line band and the\n" +
		"full delta report. It runs no analysis. Prints nothing when there is no view.",
	Args: cobra.NoArgs,
	RunE: runHookView,
}

var hookRoot string

func init() {
	for _, c := range []*cobra.Command{hookSessionStartCmd, hookStopCmd, hookUserPromptCmd, hookPreToolCmd, hookPostEditCmd} {
		c.Flags().StringVar(&hookRoot, "root", "", "Directory to analyze (default: the cwd from the hook payload)")
		hookCmd.AddCommand(c)
	}
	// view analyzes nothing, so it takes no --root.
	hookCmd.AddCommand(hookViewCmd)
	rootCmd.AddCommand(hookCmd)
}

// impactFile is the Stop hook's report at deltaPathFor: the snapshot delta,
// flattened so every key the file has always carried is still at its top
// level, plus the user-side view the plugin's mod draws.
//
// View rides in this file rather than a file of its own because it is the same
// report — what the session has done, as of the last Stop — and the conventions
// allow one persisted artifact per session beside the baseline's reports, not a
// second state file. Nothing reads it to skip work: `hook view` only prints it.
type impactFile struct {
	snapshot.Delta
	View *reporter.SessionView `json:"view,omitempty"`
}

// runHookView prints the band and the delta report the last Stop hook recorded
// for this session — the mod's data source.
//
// It runs no pipeline, deliberately. The Stop hook has already measured this
// turn; a second analysis per turn to redraw a band would double the cost of
// every turn for a picture that cannot differ. Reading the report is the
// no-caches rule's own exemption for reports: nothing analytical is reused to
// skip a stage, a finished report is displayed.
//
// The session id arrives in the hook payload shape, so the path rule is the one
// baselinePath already enforces and the mod never computes a path. Same
// contract as every hook: no stderr, never a non-zero exit.
func runHookView(cmd *cobra.Command, args []string) error {
	in, err := readHookInput(cmd.InOrStdin())
	if err != nil {
		return emitNothing()
	}
	data, err := os.ReadFile(deltaPathFor(baselinePath(in.SessionID)))
	if err != nil {
		return emitNothing()
	}
	var f impactFile
	if err := json.Unmarshal(data, &f); err != nil || f.View == nil || f.View.Band == "" {
		return emitNothing()
	}
	return emitJSON(cmd, f.View)
}

// runHookSessionStart records the session's measurement origin and hands back a
// description of what concepts the corpus already contains.
//
// The baseline is written only when there is not already one for this session.
// SessionStart fires on resume and after compaction too, and re-recording then
// would silently move the origin mid-session, so that the impact report would
// describe the last few minutes rather than the session. Checking for the file
// covers every source, including ones added later.
func runHookSessionStart(cmd *cobra.Command, args []string) error {
	in, err := readHookInput(cmd.InOrStdin())
	if err != nil {
		return emitNothing()
	}
	root := resolveRoot(in.Cwd)
	sweepBaselines()

	// HEAD is read before the analysis, never after. If the branch moves while
	// the analysis runs, the baseline then names the older commit, the next
	// Stop sees HEAD elsewhere and judges the move; naming the newer one would
	// hide it, and file a tree under a commit it never sat on.
	commit := gitHead(root)

	// A baseline already here means SessionStart fired again on a resume or
	// after compaction. Inherit its operating point rather than deriving a
	// second one, so the digest describes the corpus the same way the origin
	// does.
	snap, ok := snapshotAt(root, baselineParams(in.SessionID))
	if !ok {
		return emitNothing()
	}

	path := baselinePath(in.SessionID)
	if _, statErr := os.Stat(path); statErr != nil {
		_ = writeJSONAtomic(path, baselineFile{
			Root:      filepath.ToSlash(root),
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
			Snapshot:  snap,
			Head:      commit,
		})
	}

	return emitJSON(cmd, map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "SessionStart",
			"additionalContext": reporter.ConceptDigest(snap, displayRoot(root)),
		},
	})
}

// runHookStop reports the session's cumulative effect on the duplication
// picture.
//
// Two channels, and the difference between them is a hard constraint of the
// harness rather than a matter of taste. systemMessage reaches the user and
// lets the turn end. additionalContext reaches the model — and continues the
// turn: Claude Code appends the hook's message to the same list it treats as
// blocking output and re-enters the query loop. There is no third option; a
// Stop hook cannot put text in the model's context without the agent working
// again.
//
// So agent mode is opt-outable (hook-notify) and gated hard (reporter.Notable
// plus the Reported ledger), because every finding it emits costs a model
// turn. A measurement that interrupts on every count that moved would be worse
// than no measurement at all.
func runHookStop(cmd *cobra.Command, args []string) error {
	in, err := readHookInput(cmd.InOrStdin())
	if err != nil {
		return emitNothing()
	}

	// The turn we are being asked about is one this hook already continued.
	// Speaking again would continue it again, and the loop only ends when the
	// harness overrides us with a warning. Return before any analysis: this is
	// the guard, and it also spares the repo a second full pipeline run for a
	// turn already reported on.
	if in.StopHookActive {
		return emitNothing()
	}

	path := baselinePath(in.SessionID)
	base, err := readBaseline(path)
	if err != nil {
		// No baseline is the normal state for a session that began before the
		// plugin was installed, and a corrupt one is not worth a word to the
		// user. Either way there is nothing to compare against.
		return emitNothing()
	}

	// The root comes from the baseline so that a `cd` mid-session cannot
	// silently re-point the measurement at a different tree.
	root := base.Root
	if root == "" {
		root = resolveRoot(in.Cwd)
	}

	// The impact file is a report of where the session stands now, and the
	// plugin's band reads it after every turn. Every silent exit below removes
	// it, so a band can never keep describing a delta this turn no longer has.
	deltaPath := deltaPathFor(path)

	// No answer covers a branch that moved while the analysis ran. The baseline
	// is left alone then: the next turn finds HEAD moved and judges it against
	// a tree that is standing still.
	head, commit, ok := snapshotAtHead(root, func() (snapshot.Snapshot, bool) {
		return snapshotAt(root, &base.Snapshot.Params)
	})
	if !ok {
		removeReports(deltaPath)
		return emitNothing()
	}

	delta := snapshot.Diff(base.Snapshot, head)
	if !delta.Comparable {
		// The binary, the vocabulary or the params moved under us, so the old
		// origin measures a different question. Replace it and stay quiet
		// rather than reporting a difference nobody caused.
		_ = writeJSONAtomic(path, baselineFile{
			Root:      base.Root,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
			Snapshot:  head,
			Head:      commit,
		})
		removeReports(deltaPath)
		return emitNothing()
	}

	// The branch moved under the session — a rebase, a merge of main, a
	// fast-forward, a switch — so the origin no longer describes the tree the
	// session started from, and every function that arrived with the move
	// would read as this session's work. Re-baseline and stay quiet this turn.
	if b, rebased := followHead(root, base, head, commit); rebased {
		_ = writeJSONAtomic(path, b)
		removeReports(deltaPath)
		return emitNothing()
	} else if b.Head != base.Head {
		// HEAD advanced by the session's own commits: keep the origin, and
		// remember the new HEAD so the next move is judged from here.
		base = b
		_ = writeJSONAtomic(path, base)
	}

	mode, err := hookNotify(root)
	if err != nil || mode == NotifyOff {
		// A malformed hook-notify is the user's config error, but a hook is the
		// wrong place to learn about it: stderr here reads as a broken tool.
		// Off silences the band too: it is a user-side surface of this same
		// measurement, and "off" was not a statement about the transcript only.
		removeReports(deltaPath)
		return emitNothing()
	}

	// The identity classification of the same two snapshots. It leads both
	// digests: snapshot.Diff can say a pair appeared and that one side is new,
	// and only this can say the side is new because a function was renamed
	// into it.
	ident := identityDelta(base.Snapshot, head)

	digest := reporter.SessionDigest(ident, delta, "")
	if digest == "" {
		removeReports(deltaPath)
		return emitNothing()
	}

	report := impactFile{Delta: delta}
	if view, ok := reporter.SessionViewOf(ident, delta); ok {
		view.Review = writeSessionReview(deltaPath, root, base.Snapshot, head, ident)
		report.View = &view
	} else {
		_ = os.Remove(reviewPathFor(deltaPath))
	}
	if err := writeJSONAtomic(deltaPath, report); err == nil {
		digest = reporter.SessionDigest(ident, delta, deltaPath)
	} else {
		removeReports(deltaPath)
	}

	out := map[string]any{"systemMessage": digest}

	if mode == NotifyAgent {
		// Notable alone decides whether the turn is continued, and the
		// identity classification deliberately does not lower that bar: a
		// rename with no pair consequence is a fact about code the model just
		// wrote, and paying a model turn to restate it would make the feature
		// hostile. What the classification does buy, once a notable finding
		// has already justified the note, is a label on each pair side saying
		// what happened to it this session.
		if fresh := unreported(reporter.Notable(delta), base.Reported); len(fresh) > 0 {
			if note, shown := reporter.AgentDeltaDigest(ident, fresh); note != "" {
				// Record before emitting. If the write fails we would rather
				// stay silent than repeat this finding on every future turn,
				// each time continuing the turn to do it.
				if err := writeJSONAtomic(path, withReported(base, shown)); err == nil {
					out["hookSpecificOutput"] = map[string]any{
						"hookEventName":     "Stop",
						"additionalContext": note,
					}
				}
			}
		}
	}

	return emitJSON(cmd, out)
}

// followHead checks the baseline's recorded HEAD against the tree's current one.
//
// rebased is true when the branch moved by something other than this session's
// own commits; the returned baseline then has head as its origin, the current
// HEAD, and a fresh CreatedAt. The two ledgers are carried over on purpose: a
// finding already said this session is still said, and repeating it because
// the origin moved would be the noise this exists to remove. The price of
// re-baselining is the other direction — session work not yet reported before
// the move is forgotten, which is the cheaper of the two errors.
//
// cur is the commit head was analysed at (snapshotAtHead), passed in rather
// than read here: a HEAD read after the analysis may not be the one it saw.
//
// When rebased is false the returned baseline is base, with Head updated if
// HEAD moved by the session's own commits (or was never recorded). Whenever git
// cannot answer, base comes back unchanged.
func followHead(root string, base baselineFile, head snapshot.Snapshot, cur string) (baselineFile, bool) {
	if cur == "" || cur == base.Head {
		return base, false
	}
	if base.Head == "" {
		// A baseline from before Head was recorded: adopt the current HEAD as
		// the reference. Nothing can be said about a move nobody saw.
		base.Head = cur
		return base, false
	}
	since, err := time.Parse(time.RFC3339, base.CreatedAt)
	if err != nil {
		return base, false
	}
	moved, ok := baseMoved(root, base.Head, cur, since)
	if !ok {
		return base, false
	}
	if !moved {
		base.Head = cur
		return base, false
	}
	base.Snapshot = head
	base.Head = cur
	base.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	return base, true
}

// identityDelta matches the two snapshots' bodies, degrading to nothing rather
// than to a broken session.
//
// Two guards, both because this runs inside a hook. An error is a corrupt WL
// codec, which is a real failure but not one worth a word to the user: the
// impact half of the digest is unaffected and still has something to say. The
// recover is the harder rule — the whole hook contract is that no failure path
// ever exits non-zero or writes to stderr, and a panic would do both. It costs
// the identity section and nothing else.
//
// Note what is *not* here: no fallback that guesses. A delta this cannot
// compute is a delta that is not printed.
func identityDelta(base, head snapshot.Snapshot) (d identity.Delta) {
	defer func() {
		if r := recover(); r != nil {
			d = identity.Delta{}
		}
	}()
	res, err := identity.Since(base, head, identity.Options{})
	if err != nil {
		return identity.Delta{}
	}
	return res
}

// unreported drops findings already surfaced this session.
func unreported(findings []reporter.Finding, reported []string) []reporter.Finding {
	if len(findings) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(reported))
	for _, k := range reported {
		seen[k] = true
	}
	var out []reporter.Finding
	for _, f := range findings {
		if !seen[f.Key] {
			out = append(out, f)
		}
	}
	return out
}

// withReported returns the baseline with these findings added to its ledger.
//
// Snapshot and CreatedAt are carried over untouched: this records what has been
// said about the session, and must not move the origin the session is measured
// against. The ledger is sorted and deduped so the file stays byte-stable for
// an unchanged set.
func withReported(base baselineFile, fresh []reporter.Finding) baselineFile {
	seen := make(map[string]bool, len(base.Reported)+len(fresh))
	var keys []string
	for _, k := range base.Reported {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, f := range fresh {
		if !seen[f.Key] {
			seen[f.Key] = true
			keys = append(keys, f.Key)
		}
	}
	sort.Strings(keys)
	base.Reported = keys
	return base
}

// snapshotAt analyzes root the way a hook must and returns the comparable
// record of it, or false when there is nothing worth reporting.
//
// The pair set is deliberately the full retrieved candidate list rather than
// the ranked one: top-N and the per-function diversity cap drop pairs for
// presentation reasons, and a pair that fell past rank 20 has not changed.
//
// pinned carries a baseline's already-derived thresholds, or nil to derive
// them here. See pinThresholds.

// baselineParams returns the operating point recorded for this session, or nil
// when there is no usable baseline to inherit one from.
func baselineParams(sessionID string) *snapshot.Params {
	base, err := readBaseline(baselinePath(sessionID))
	if err != nil {
		return nil
	}
	return &base.Snapshot.Params
}

// pinThresholds supplies a baseline's operating point to a hook run.
//
// Every hook subcommand has to measure at the same thresholds the baseline was
// written at, and calibration derives them from the corpus — which the session
// is busy editing. Recalibrating each turn lets an edit move the null
// distribution far enough to change the derived threshold by a hundredth, at
// which point Params equality fails and the Stop hook goes silent for a turn
// that nothing was wrong with. So session start derives once and every later
// turn supplies the result back.
//
// This is the one place a hook run reads the baseline for something other than
// diffing, and it stays on the right side of the no-caches rule by being a
// parameter rather than a result: the thresholds arrive exactly as --threshold
// would supply them, and every pipeline stage still runs from source. Nothing
// analytical is reused, and no stage is skipped except the derivation itself.
//
// A nil baseline means this run derives its own, which happens in one place:
// session start has no baseline yet and is the run whose thresholds every later
// turn inherits. The Stop and user-prompt hooks cannot reach it at all — a
// missing baseline returns before this point.
func pinThresholds(p Params, pinned *snapshot.Params) Params {
	if pinned == nil {
		return p
	}
	p.Threshold = pinned.Threshold
	p.Calibrate = pinned.Calibrate
	p.Pinned = true
	// StructMin stays zero. A hook diffs the full candidate set, so the
	// overlap filter is deliberately off here; the calibrated value lives in
	// the baseline's Params for comparability, not as a filter to reapply.
	return p
}

// snapshotAt analyses root as a hook does, giving up after hookDeadline.
func snapshotAt(root string, pinned *snapshot.Params) (snapshot.Snapshot, bool) {
	return within(hookDeadline, func() (snapshot.Snapshot, bool) {
		p, err := hookParams(root)
		if err != nil {
			return snapshot.Snapshot{}, false
		}
		p = pinThresholds(p, pinned)
		res, err := analyze(root, p, io.Discard)
		if err != nil || len(res.Units) == 0 {
			return snapshot.Snapshot{}, false
		}
		return snapshotOf(res, res.Pairs), true
	})
}

// within runs fn and reports false when it took longer than d or panicked. On
// expiry the goroutine is abandoned rather than cancelled: the pipeline has no
// cancellation, and the process exits as soon as the hook returns, which is the
// cancellation.
func within[T any](d time.Duration, fn func() (T, bool)) (T, bool) {
	type result struct {
		v  T
		ok bool
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- result{}
			}
		}()
		v, ok := fn()
		done <- result{v, ok}
	}()
	select {
	case r := <-done:
		return r.v, r.ok
	case <-time.After(d):
		var zero T
		return zero, false
	}
}

func readHookInput(r io.Reader) (hookInput, error) {
	var in hookInput
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return in, err
	}
	if len(data) == 0 {
		return in, fmt.Errorf("empty hook payload")
	}
	return in, json.Unmarshal(data, &in)
}

// runHookUserPrompt scopes the corpus's duplication facts to the packages the
// prompt names by path — the point in the session where the target is first
// known and no edit exists yet.
//
// A prompt with no path in the text the user typed — the overwhelmingly
// common case — ends before any analysis: a bare word is never a mention (see
// pathMentions), so there is nothing the corpus could confirm. Otherwise the
// full pipeline runs once, with the same uncapped params the other hooks use,
// and a path that names nothing analyzed still says nothing.
func runHookUserPrompt(cmd *cobra.Command, args []string) error {
	in, err := readHookInput(cmd.InOrStdin())
	if err != nil || len(pathMentions(in.Prompt)) == 0 {
		return emitNothing()
	}

	// No baseline means session-start did not finish, and on a tree it could not
	// analyse in time neither can this: every prompt naming a path would wait
	// out the same deadline for nothing.
	pinned := baselineParams(in.SessionID)
	if pinned == nil {
		return emitNothing()
	}
	snap, ok := snapshotAt(resolveRoot(in.Cwd), pinned)
	if !ok {
		return emitNothing()
	}

	pkgs := scopedPackages(in.Prompt, snap)
	if len(pkgs) == 0 {
		return emitNothing()
	}
	digest := reporter.ScopeDigest(snap, pkgs)
	if digest == "" {
		return emitNothing()
	}

	return emitJSON(cmd, map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "UserPromptSubmit",
			"additionalContext": digest,
		},
	})
}

// runHookPreTool advises on the merge-worthy twins of the file about to be
// edited — the last responsible moment before the edit exists.
//
// Facts come from the session-start baseline, and the digest labels them so.
// This is a deliberate widening of the baseline's role — a fact sheet as well
// as a measurement origin — with the original boundary intact: analyze never
// reads it, and no pipeline stage is ever skipped because it exists. The
// advisory is not a pipeline; recomputing instead would cost a full analysis
// per Edit/Write, which on a large repo means seconds added to every edit.
//
// Advisory-only, permanently: additionalContext is emitted and
// permissionDecision never is. A blocking dedupe hook that misfires on a
// genuine near-duplicate — and near-duplicates are exactly what it would
// fire on — would be worse than no hook.
func runHookPreTool(cmd *cobra.Command, args []string) error {
	in, path, base, ok := fileHookBaseline(cmd)
	if !ok {
		return emitNothing()
	}

	rel, ok := relativeToRoot(base.Root, in.ToolInput.FilePath)
	if !ok {
		return emitNothing()
	}
	for _, a := range base.Advised {
		if a == rel {
			return emitNothing()
		}
	}

	digest := reporter.AdviceDigest(base.Snapshot, rel)
	if digest == "" {
		return emitNothing()
	}

	// Record before emitting, like the Stop hook's Reported ledger: if the
	// write fails, staying silent beats repeating this advisory on every
	// future edit of the file.
	base.Advised = append(base.Advised, rel)
	sort.Strings(base.Advised)
	if err := writeJSONAtomic(path, base); err != nil {
		return emitNothing()
	}

	return emitJSON(cmd, map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "PreToolUse",
			"additionalContext": digest,
		},
	})
}

// fileHookBaseline is the prologue of the two per-file hooks, pre-tool and
// post-edit: a payload naming a file, and this session's baseline at the
// current schema, with the path it was read from so the caller can write its
// ledger back. ok is false whenever either is missing — both hooks read the
// baseline as their only source of "before", so without one they stay silent.
func fileHookBaseline(cmd *cobra.Command) (in hookInput, path string, base baselineFile, ok bool) {
	in, err := readHookInput(cmd.InOrStdin())
	if err != nil || in.ToolInput.FilePath == "" {
		return in, "", base, false
	}
	path = baselinePath(in.SessionID)
	base, err = readBaseline(path)
	if err != nil || base.Snapshot.Schema != snapshot.Schema {
		return in, path, base, false
	}
	return in, path, base, true
}

// relativeToRoot rewrites an absolute tool path as the snapshot's own
// relative slash form, or reports that the file lives outside the analyzed
// tree. The snapshot's normalization is what makes this lookup possible.
func relativeToRoot(root, file string) (string, bool) {
	rel, err := filepath.Rel(root, file)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// emitNothing exits successfully and silently.
//
// Every failure path in this file ends here. A hook that cannot analyze the
// repo has nothing useful to say, and saying it loudly would be worse than
// saying nothing: a non-zero exit or stderr output from a SessionStart hook
// surfaces to the user as a broken-tool notice, and blocking a session over a
// measurement would be indefensible.
func emitNothing() error { return nil }

func emitJSON(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// resolveRoot picks the tree to analyze: an explicit --root wins, then the cwd
// the harness reported. In a worktree that cwd is the worktree, which is what
// should be measured — CLAUDE_PROJECT_DIR would still point at the original
// checkout.
func resolveRoot(cwd string) string {
	if hookRoot != "" {
		return hookRoot
	}
	if cwd != "" {
		return cwd
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// displayRoot renders the root for a human. The base name is enough context and
// keeps an absolute home-directory path out of the model's context window.
func displayRoot(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		return root
	}
	return filepath.Base(abs)
}

func baselineDir() string { return filepath.Join(os.TempDir(), "doppel-baselines") }

// baselinePath maps a session id to its baseline file.
//
// The id is hashed rather than validated. It arrives from outside and is used
// to build a path, so the interesting question is not "is this id well-formed"
// but "can any id escape this directory" — and against a fixed-length hex
// digest, path traversal, absolute paths, drive letters, reserved device names
// and length limits are all impossible by construction rather than by a
// blocklist somebody has to keep correct.
func baselinePath(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(baselineDir(), hex.EncodeToString(sum[:16])+".json")
}

func deltaPathFor(baseline string) string {
	return swapSuffix(baseline, ".json", ".impact.json")
}

// reviewPathFor is the session's review page, beside its impact report.
func reviewPathFor(delta string) string {
	return swapSuffix(delta, ".impact.json", ".review.html")
}

// swapSuffix names one of a session's files after another. Every name here is
// built by baselinePath, so the old suffix is always there to replace.
func swapSuffix(path, old, repl string) string {
	return path[:len(path)-len(old)] + repl
}

// removeReports removes the Stop hook's two reports together. They have one
// lifetime — the band's — so a page can never describe a delta the impact
// report no longer has.
func removeReports(deltaPath string) {
	_ = os.Remove(deltaPath)
	_ = os.Remove(reviewPathFor(deltaPath))
}

// writeSessionReview renders the session's review page — what `doppel diff -o
// review.html` writes for the baseline and the tree now — and returns its path,
// or "" when there is nothing to render or the write failed.
//
// It is a report, like the impact file it sits beside: nothing reads it back,
// and the plugin's pane only links to it. The identity delta is the one this
// turn already computed, so the page costs a render and no second match. An
// incomparable or empty identity delta writes nothing, and a stale page from an
// earlier turn is removed rather than left describing a delta this turn no
// longer has. Like everything in a hook, every failure is silent.
func writeSessionReview(deltaPath, root string, base, head snapshot.Snapshot, d identity.Delta) string {
	path := reviewPathFor(deltaPath)
	if !d.Comparable || d.Empty() {
		_ = os.Remove(path)
		return ""
	}
	var buf bytes.Buffer
	p := buildAudit("session start", "now", displayRoot(root), base, head, d)
	if err := dashboard.PrintAudit(&buf, p); err != nil {
		_ = os.Remove(path)
		return ""
	}
	if err := writeFileAtomic(path, buf.Bytes()); err != nil {
		_ = os.Remove(path)
		return ""
	}
	return path
}

// writeJSONAtomic writes via a temp file and a rename, so a reader never sees a
// half-written baseline. A torn file would be read as "no baseline" anyway, but
// only after the session it belonged to had already lost its origin.
func writeJSONAtomic(path string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes())
}

// writeFileAtomic is the temp-file-and-rename half of writeJSONAtomic, shared
// with the review page so a pane never links to a half-written one either.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".doppel-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

func readBaseline(path string) (baselineFile, error) {
	var b baselineFile
	data, err := os.ReadFile(path)
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal(data, &b); err != nil {
		// A corrupt baseline is worse than none: it would be diffed against
		// and produce nonsense. Drop it so the next session starts clean.
		_ = os.Remove(path)
		return b, err
	}
	return b, nil
}

// sweepBaselines removes files no live session can still be using. Errors are
// ignored throughout: this is housekeeping, and failing it must never cost a
// session its own baseline.
func sweepBaselines() {
	entries, err := os.ReadDir(baselineDir())
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-baselineTTL)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(baselineDir(), e.Name()))
	}
}
