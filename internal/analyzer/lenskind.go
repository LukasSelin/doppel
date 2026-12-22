package analyzer

import (
	"regexp"
	"slices"
	"strings"

	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/parallel"
	"github.com/LukasSelin/doppel/internal/parser"
)

// Three more pair kinds, each the production form of a signal bench's
// TestKindLenses measured against labelled corpora. Every one fired on no
// labelled merge or refactor across four self-review label sets, and every one
// failed as a ranking discount when held out on cobra — so they are what the
// two kinds above are: annotations that say why a pair exists, never a filter
// and never a rank.
//
//   - mirror operations — Encode beside Decode, Get beside Delete, MinOver
//     beside MaxOver, on one receiver, or two plain functions named that way
//     in one package. The bodies are alike because the operations are one
//     idea run in opposite directions, which is a reason to keep them apart
//     rather than to merge them.
//   - thin wrappers — two small bodies that already delegate to a shared
//     helper and differ in the names they pass it. The consolidation a merge
//     would buy has already happened; what is left is the call site.
//   - different calls — two bodies with a shared shape that call almost
//     nothing in common. The shape is a scaffold; the work is elsewhere.
const (
	KindMirror         = "mirror operations"
	KindThinWrappers   = "thin wrappers"
	KindDifferentCalls = "different calls"
)

// NotAMerge reports whether kind is one of the three above: a kind that says
// the pair is something other than a merge. The dashboard's headline view
// hides the same three (core.js KINDS), the agent-facing hook digests leave
// them out, because a note naming a pair whose consolidation already
// happened sends the agent back to work that is done, and the text and
// markdown pair lists leave them out by default and say how many
// (`analyze --non-merges`). Those are all a reader's default and none is a
// rank: --format json and the dashboard payload carry every pair, kind
// attached.
func NotAMerge(kind string) bool {
	return slices.Contains(nonMergeKinds[:], kind)
}

// nonMergeKinds are the kinds NotAMerge answers true for, in the order
// ClassifyPairIn tries them.
var nonMergeKinds = [...]string{KindMirror, KindThinWrappers, KindDifferentCalls}

// NonMergeKinds lists the kinds that say a pair is something other than a
// merge, in a fixed order, for a surface that counts what it left out by
// kind. A fresh slice each call.
func NonMergeKinds() []string {
	return slices.Clone(nonMergeKinds[:])
}

// The thresholds the measurement set. ThinNodes bounds "small" on the
// larger side; ThinVocabCeiling is the vocab-lens Jaccard below which the two
// bodies name different things (merges read 1.00 there, wrappers about half);
// CallOverlapFloor is the callee Jaccard below which the calls differ.
const (
	ThinNodes        = 30
	ThinVocabCeiling = 0.8
	CallOverlapFloor = 0.25
)

// PairContext is what the lens kinds read beyond the two units: each side's
// resolved repo-internal callees (from the call graph, qualified names) and
// its vocab-lens bag (BuildThinVocab; nil for a body too large to be a thin
// wrapper, or one whose canonical tree is gone).
type PairContext struct {
	ResolvedA, ResolvedB []string
	VocabA, VocabB       []fingerprint.LabelCount

	// CallersA/B are each side's resolved callers (qualified names) and
	// CallerPkgsA/B the packages they live in, sorted — the call-graph facts
	// SubsystemCopies reads. Empty means uncalled, which that kind treats as
	// no evidence rather than as a disjoint caller set.
	CallersA, CallersB       []string
	CallerPkgsA, CallerPkgsB []string
}

// ClassifyPairIn is ClassifyPairWith with the lens kinds after the naming
// kinds. Precedence, most specific first: a fork, then an interface
// implementation, then subsystem copies, mirror operations, thin wrappers,
// different calls. Subsystem copies goes before the lens kinds because it is
// a claim about how the corpus uses the two functions, which a shape-level
// reading such as different calls cannot overrule.
func ClassifyPairIn(a, b parser.CodeUnit, score, forkFloor float64, ctx PairContext) *KindNote {
	if k := ClassifyPairWith(a, b, score, forkFloor); k != nil {
		return k
	}
	if k := SubsystemCopies(a, b, score, forkFloor, ctx); k != nil {
		return k
	}
	if k := Mirror(a, b); k != nil {
		return k
	}
	if k := ThinWrappers(a, b, ctx); k != nil {
		return k
	}
	return DifferentCalls(a, b)
}

// opposites are word pairs that, with every other word of two names equal,
// make the names one operation and its opposite.
var opposites = map[string]string{}

func init() {
	for _, p := range [][2]string{
		{"encode", "decode"}, {"marshal", "unmarshal"}, {"read", "write"}, {"get", "set"},
		{"get", "delete"}, {"set", "delete"}, {"get", "put"}, {"put", "delete"}, {"add", "remove"},
		{"min", "max"}, {"super", "sub"}, {"old", "new"}, {"source", "sink"}, {"open", "close"},
		{"lock", "unlock"}, {"push", "pop"}, {"load", "save"}, {"load", "store"}, {"to", "from"},
		{"split", "merge"}, {"splits", "merges"}, {"union", "intersection"}, {"begin", "end"},
		{"start", "stop"}, {"enable", "disable"}, {"acquire", "release"}, {"lock", "release"},
		{"assemble", "split"}, {"compress", "decompress"}, {"serialize", "deserialize"},
		{"inc", "dec"}, {"up", "down"}, {"left", "right"}, {"first", "last"}, {"prev", "next"},
		{"before", "after"}, {"in", "out"}, {"import", "export"}, {"send", "receive"}, {"send", "recv"},
		// Lifecycle verbs: a resource brought into being, into use or into a
		// place, and the operation that undoes it. History labels across the
		// ladder found these co-changing on one receiver (CreateEndpoint and
		// DeleteEndpoint, pullPlugin and pushPlugin, sbJoin and sbLeave)
		// with the table unable to name them. Only true inverses belong
		// here: Create/Update and Restart/Stop are one resource's verbs,
		// not one operation run backwards.
		{"create", "delete"}, {"create", "destroy"}, {"create", "remove"}, {"add", "delete"},
		{"insert", "delete"}, {"insert", "remove"}, {"attach", "detach"}, {"mount", "unmount"},
		{"activate", "deactivate"}, {"register", "unregister"}, {"register", "deregister"},
		{"subscribe", "unsubscribe"}, {"connect", "disconnect"}, {"install", "uninstall"},
		{"join", "leave"}, {"pull", "push"}, {"bind", "unbind"}, {"link", "unlink"},
		{"grant", "revoke"}, {"pause", "resume"}, {"pause", "unpause"}, {"suspend", "resume"},
		{"freeze", "unfreeze"}, {"freeze", "thaw"}, {"show", "hide"}, {"wrap", "unwrap"},
		{"pack", "unpack"}, {"upload", "download"}, {"enter", "exit"}, {"setup", "teardown"},
		{"commit", "rollback"}, {"increment", "decrement"}, {"expand", "collapse"},
		{"encrypt", "decrypt"}, {"upgrade", "downgrade"}, {"allocate", "free"},
		{"ancestor", "descendant"}, {"ancestors", "descendants"},
	} {
		opposites[p[0]+" "+p[1]] = p[1]
		opposites[p[1]+" "+p[0]] = p[0]
	}
}

var nameWordRE = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+(?:[a-z]+)?|\d+`)

func nameWords(name string) []string {
	var out []string
	for _, w := range nameWordRE.FindAllString(name, -1) {
		out = append(out, strings.ToLower(w))
	}
	return out
}

// oppositeNames reports whether two names differ in exactly one word and
// that word pair is an opposite.
func oppositeNames(a, b string) bool {
	wa, wb := nameWords(a), nameWords(b)
	if len(wa) != len(wb) {
		return false
	}
	diff := -1
	for i := range wa {
		if wa[i] != wb[i] {
			if diff >= 0 {
				return false
			}
			diff = i
		}
	}
	if diff < 0 {
		return false
	}
	_, ok := opposites[wa[diff]+" "+wb[diff]]
	return ok
}

// Mirror labels two units in one package whose names are one operation and
// its opposite: two methods on one receiver type, or two plain functions.
//
// A method beside a plain function is never a mirror, and neither are methods
// on two receivers: Encoder.Encode beside Decoder.Decode is two types' work,
// which the interface and fork rules are there to read. The note's Receivers
// is empty for two plain functions.
//
// The plain-function half came after the measurement in this file's header
// and was checked a different way, because none of the pairs it names is
// hand-labelled. Over the pinned ladder and this repository it newly names 63
// compared pairs. Read one by one, 50 are an operation beside its inverse or
// the two ends of one axis (ulimitsFromGRPC and ulimitsToGRPC, Enable and
// Disable, funcMinOverTime and funcMaxOverTime). The other 13 are one verb
// over two things with opposite names (NewGetRoute and NewDeleteRoute,
// NewReadClient and NewWriteClient), which the word table cannot tell apart
// from a direction. One of those, prometheus's DecodeReadRequest beside
// DecodeWriteRequest, reads as a refactor a reviewer might want.
func Mirror(a, b parser.CodeUnit) *KindNote {
	if (a.ReceiverType == "") != (b.ReceiverType == "") {
		return nil
	}
	if parser.ReceiverTypeName(a.ReceiverType) != parser.ReceiverTypeName(b.ReceiverType) {
		return nil
	}
	if relation(a, b) != RelationSamePackage {
		return nil
	}
	ma, mb := parser.MethodName(a), parser.MethodName(b)
	if !oppositeNames(ma, mb) {
		return nil
	}
	k := &KindNote{
		Kind:     KindMirror,
		Names:    []string{ma, mb},
		Packages: []string{a.Package},
		Relation: RelationSamePackage,
	}
	if a.ReceiverType != "" {
		k.Receivers = []string{a.ReceiverType}
	}
	return k
}

// ThinWrappers labels two small bodies that call a shared repo-internal
// helper and name different things under the vocab lens.
func ThinWrappers(a, b parser.CodeUnit, ctx PairContext) *KindNote {
	na, nb := a.Fingerprint.Nodes, b.Fingerprint.Nodes
	if na == 0 || nb == 0 || max(na, nb) > ThinNodes {
		return nil
	}
	if len(ctx.VocabA) == 0 || len(ctx.VocabB) == 0 {
		return nil
	}
	var shared []string
	for _, c := range ctx.ResolvedA {
		if slices.Contains(ctx.ResolvedB, c) && !slices.Contains(shared, c) {
			shared = append(shared, c)
		}
	}
	if len(shared) == 0 {
		return nil
	}
	// Uniform weights: the rule asks whether the two small bodies name the
	// same things, which is a question about these two bags alone.
	if j, _ := fingerprint.WLOverlap(ctx.VocabA, ctx.VocabB, nil); j >= ThinVocabCeiling {
		return nil
	}
	slices.Sort(shared)
	return &KindNote{
		Kind:     KindThinWrappers,
		Shared:   shared,
		Packages: distinct(a.Package, b.Package),
		Relation: relation(a, b),
	}
}

// DifferentCalls labels two bodies whose distinct callees overlap below
// CallOverlapFloor. Two bodies that call nothing are not labelled: an empty
// overlap of empty sets says nothing about what the bodies do.
func DifferentCalls(a, b parser.CodeUnit) *KindNote {
	sa, sb := distinctSorted(a.Callees), distinctSorted(b.Callees)
	union := len(sa)
	shared := 0
	for _, c := range sb {
		if _, ok := slices.BinarySearch(sa, c); ok {
			shared++
		} else {
			union++
		}
	}
	if union == 0 {
		return nil
	}
	j := float64(shared) / float64(union)
	if j >= CallOverlapFloor {
		return nil
	}
	return &KindNote{
		Kind:     KindDifferentCalls,
		Overlap:  j,
		Packages: distinct(a.Package, b.Package),
		Relation: relation(a, b),
	}
}

func distinctSorted(xs []string) []string {
	out := slices.Clone(xs)
	slices.Sort(out)
	return slices.Compact(out)
}

// vocabBag is one unit's vocab-lens bag: its canonical tree read with
// identifiers, selected names and literal values kept. nil for a unit whose
// tree is absent or already released.
func vocabBag(u parser.CodeUnit) []fingerprint.LabelCount {
	if u.Canonical == nil {
		return nil
	}
	return fingerprint.WLBagWith(u.Canonical, fingerprint.WLOptions{KeepNames: true})
}

// isThin reports whether a unit is small enough to be one side of a thin
// wrapper.
func isThin(u parser.CodeUnit) bool {
	return u.Fingerprint.Nodes > 0 && u.Fingerprint.Nodes <= ThinNodes
}

// BuildThinVocab is each unit's vocab-lens bag — the canonical tree with
// names and literal values kept — for units small enough to be a thin
// wrapper, and nil for every other unit. It reads CodeUnit.Canonical, so it
// must run before a caller releases the trees.
func BuildThinVocab(units []parser.CodeUnit) [][]fingerprint.LabelCount {
	out := make([][]fingerprint.LabelCount, len(units))
	for i, u := range units {
		if isThin(u) {
			out[i] = vocabBag(u)
		}
	}
	return out
}

// BuildVocab is every unit's vocab-lens bag, in unit order — what the
// named-shape number on a pair is scored from (fingerprint.NewLensIndex).
// Like BuildThinVocab it reads CodeUnit.Canonical and must run before the
// trees are released. A caller that wants both builds this once and takes
// the thin bags from it with ThinVocab, so no tree is read twice.
//
// Built across cores: each bag is a pure function of its own unit and lands
// at its own index, so the scheduler cannot be observed in the result.
func BuildVocab(units []parser.CodeUnit) [][]fingerprint.LabelCount {
	out := make([][]fingerprint.LabelCount, len(units))
	parallel.Blocks(len(units), vocabBlock, minUnitsPerVocabWorker, func(i int) {
		out[i] = vocabBag(units[i])
	})
	return out
}

// The fan-out's shape, as the other per-unit loops size theirs: a block small
// enough that an unusually large function strands nobody, and a floor that
// keeps a small corpus sequential.
const (
	vocabBlock             = 32
	minUnitsPerVocabWorker = 256
)

// ThinVocab is BuildThinVocab taken from bags BuildVocab already built: the
// bags of the units small enough to be a thin wrapper, nil for the rest.
func ThinVocab(units []parser.CodeUnit, bags [][]fingerprint.LabelCount) [][]fingerprint.LabelCount {
	out := make([][]fingerprint.LabelCount, len(units))
	for i, u := range units {
		if i < len(bags) && isThin(u) {
			out[i] = bags[i]
		}
	}
	return out
}
