package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LukasSelin/doppel/internal/snapshot"
)

// The analysis reads the tree at its start and takes seconds on a large
// corpus, and agents merge in the background while it runs. A snapshot of the
// tree before the merge, filed under the commit after it, is an origin that
// blames the session for everything the merge brought in, on every turn that
// follows — so a HEAD that moved while the analysis ran is no answer at all.
func TestSnapshotAtHeadRefusesAMoveDuringTheAnalysis(t *testing.T) {
	r := newGitRepo(t)
	r.commit("a")
	r.commit("b")
	start := gitHead(r.dir)
	steady := func() (snapshot.Snapshot, bool) { return nowSnapshot, true }

	snap, commit, ok := snapshotAtHead(r.dir, steady)
	if !ok || commit != start || snap.Doppel != "now" {
		t.Fatalf("unmoved tree: ok=%v commit=%q snapshot=%q, want the analysis at %q", ok, commit, snap.Doppel, start)
	}

	_, _, ok = snapshotAtHead(r.dir, func() (snapshot.Snapshot, bool) {
		r.run(nil, "checkout", "-q", "-b", "side", "HEAD~1")
		r.commit("side")
		r.run(nil, "checkout", "-q", "main")
		r.run(nil, "merge", "-q", "--no-ff", "--no-edit", "side")
		return nowSnapshot, true
	})
	if ok {
		t.Error("a merge landed during the analysis and its snapshot was still accepted")
	}

	if _, _, ok := snapshotAtHead(r.dir, func() (snapshot.Snapshot, bool) { return snapshot.Snapshot{}, false }); ok {
		t.Error("a failed analysis was accepted")
	}
	if _, commit, ok := snapshotAtHead(t.TempDir(), steady); !ok || commit != "" {
		t.Errorf("outside a repository: ok=%v commit=%q, want the analysis with no commit", ok, commit)
	}
}

func TestWithinGivesUp(t *testing.T) {
	if v, ok := within(time.Minute, func() (int, bool) { return 7, true }); !ok || v != 7 {
		t.Errorf("in time: %d, %v, want 7, true", v, ok)
	}
	if _, ok := within(time.Minute, func() (int, bool) { return 7, false }); ok {
		t.Error("a refusal inside the deadline was reported as an answer")
	}
	if _, ok := within(time.Minute, func() (int, bool) { panic("boom") }); ok {
		t.Error("a panic was reported as an answer")
	}

	never := make(chan struct{})
	defer close(never)
	if _, ok := within(time.Millisecond, func() (int, bool) { <-never; return 7, true }); ok {
		t.Error("an analysis that never finished was reported as an answer")
	}
}

// A session whose session-start gave up has no baseline, and its tree is too
// large to analyse in the time a hook has. Without this a prompt naming a path
// ran the same hopeless analysis again, on every such prompt.
func TestUserPromptNeedsABaseline(t *testing.T) {
	dir := t.TempDir()
	writeCorpus(t, dir, "notify/pager.go", thinPagerBefore)
	writeCorpus(t, dir, "other/other.go", thinOtherAfter)

	sessionID := "doppel-user-prompt-" + filepath.Base(dir)
	baseline := baselinePath(sessionID)
	t.Cleanup(func() { os.Remove(baseline) })
	payload := strings.TrimSuffix(hookPayload(t, sessionID, dir), "}") + `,"prompt":"tidy up other/other.go"}`

	if _, out, _ := runHook(t, "user-prompt", payload); out != "" {
		t.Errorf("no baseline, and user-prompt still analysed the tree:\n%s", out)
	}

	runHook(t, "session-start", payload)
	resp, _, _ := runHook(t, "user-prompt", payload)
	if note := resp.HookSpecificOutput.AdditionalContext; !strings.Contains(note, "other/other.go") {
		t.Errorf("with a baseline the prompt should be scoped to the package it names:\n%s", note)
	}
}
