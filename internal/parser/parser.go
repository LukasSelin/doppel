package parser

import (
	"os"
	"strings"

	"github.com/LukasSelin/doppel/internal/fingerprint"
	"github.com/LukasSelin/doppel/internal/syntax"
)

// CodeUnit represents a single extracted function or method.
// Concept is one learned concept membership: which concept, and how strongly
// this unit belongs to it.
//
// Membership used to be a bare tag string, asserted by a hand-written rule the
// moment any one of its channels matched. It is a confidence now because that
// is what the evidence actually is — internal/lexicon derives both the concept
// and the number from the corpus, so a unit carrying a concept's whole learned
// vocabulary and one carrying the least of it that still counts are no longer
// indistinguishable.
//
// Confidence is in (0,1] and saturating: 0.5 is a unit the concept explains as
// much of as it explains of its typical member in this corpus, not a
// probability. It grades *coverage* — the fraction of the unit's own
// information the concept accounts for — so it says nothing about how large the
// function is, which is the whole reason it is not a bare sum of evidence.
type Concept struct {
	ID         string
	Confidence float64

	// BelowFloor marks a membership the unit did not earn: the concept
	// explains more of this function than any other does, but not enough to
	// clear the concept's own bar. It exists so the two views of a membership
	// can disagree — see ConceptIDs — and it is set only by lexicon's
	// backfill, which is off by default.
	BelowFloor bool
}

// ConceptIDs projects memberships back to bare IDs, ascending. It is the
// boolean view of a graded fact, and every caller of it is a place that must
// not see corpus-relative weights — the merge-signal gate above all.
//
// It drops BelowFloor memberships, and that is the whole mechanism behind the
// backfill: a membership admitted only because the unit had nothing else is
// real evidence to a consumer that weights it and misleading to one that does
// not. Five consumers read a membership as a bare boolean — the retrieval
// channel's postings (and so the df its idiom cap is stated in), the
// merge-signal gate, culture's PMI ecology and prototypes, the concept arena's
// candidate set, and the report's practice section — and every one of them
// reaches the fact through here. Filtering once, at the projection, is what
// keeps the option out of all five.
func ConceptIDs(cs []Concept) []string {
	if len(cs) == 0 {
		return nil
	}
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		if c.BelowFloor {
			continue
		}
		out = append(out, c.ID)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ConfidenceOf returns the unit's confidence in one concept, or 0.
func ConfidenceOf(cs []Concept, id string) float64 {
	for _, c := range cs {
		if c.ID == id {
			return c.Confidence
		}
	}
	return 0
}

type CodeUnit struct {
	Name         string
	File         string
	StartLine    int
	Body         string
	Signature    string                  // parameter + return types, e.g. "(ctx context.Context) (User, error)"
	Package      string                  // Go package name
	Concepts     []Concept               // learned concept memberships with confidence, ascending by ID
	DocComment   string                  // godoc comment above the declaration
	Exported     bool                    // true if the function name is exported
	ReceiverType string                  // e.g. "*Server"; empty for plain functions
	Lang         string                  // the frontend that produced this unit; see gofront.Lang
	Callees      []string                // frontend-derived outgoing call names
	Fingerprint  fingerprint.Fingerprint // deterministic static summary of the body
	Signals      TagSignals              // AST-level evidence channels the tagger reads
	Generated    bool                    // the file carries Go's "Code generated ... DO NOT EDIT." marker
	Targets      uint64                  // build targets the file compiles for; 0 = unconstrained (see syntax.File.Targets)
	Variant      *syntax.Variant         // shared by the file's units; nil when every build includes the file (see syntax.File.Variant)

	// Canonical is the unit's body in the canonical shape its frontend
	// normalizes to — syntax.Func.Canon, projected. nil when the
	// declaration has no body, and equal to the plain body for a frontend
	// with no canonicalizer of its own (see syntax.Func.Shape).
	//
	// It is the tree the Weisfeiler-Lehman bag and the hash-cons are
	// computed over, never the tree the token stream and the signals were
	// read from: a shape key should not carry the incidental choices
	// canonicalization exists to remove, and the code as written is what
	// every other component measures.
	Canonical *syntax.Node

	// CanonRules names the canonicalization rules that fired on this
	// function, in the frontend canonicalizer's declaration order. It is
	// the evidence half of Canonical: whatever the canonical tree is later
	// used to claim, this says which normalizations were needed to get
	// there. Empty for a language with no canonicalizer.
	CanonRules []string
}

// MethodName returns the bare method name of a method unit ("Start" for
// "*Server.Start") and the plain name of a function. The one place to split a
// unit name at its receiver: the receiver can carry dots of its own in a
// generic instantiation, so "last dot" is not a safe rule anywhere else.
func MethodName(u CodeUnit) string {
	if u.ReceiverType == "" {
		return u.Name
	}
	return strings.TrimPrefix(u.Name, u.ReceiverType+".")
}

// ReceiverTypeName is the name of the type a receiver is written on, without
// the pointer star or any generic instantiation, so *Pool[T] and Pool[U] both
// read Pool.
func ReceiverTypeName(receiver string) string {
	r := strings.TrimPrefix(receiver, "*")
	if i := strings.IndexByte(r, '['); i >= 0 {
		r = r[:i]
	}
	return r
}

// File is what one source file contributes to a corpus: its functions, and
// its declarations that are sets of named members.
//
// The two are separate slices of separate types because they are separate
// populations. Every number the function pipeline prints is relative to the
// functions it read, so a type that slipped into that list would move the
// scores of functions nobody touched; with two Go types, it cannot.
type File struct {
	Lang  string
	Units []CodeUnit
	Types []TypeUnit
	// TypesUnread says the frontend does not read type declarations, so an
	// empty Types means "unknown" (see syntax.File.TypesUnread).
	TypesUnread bool
}

// ParseFile reads the file at the given path, dispatching on its extension to
// the frontend that claims it. A file no frontend claims returns the zero
// File — that is how the extension allowlist keeps prose, config and data out
// of the corpus by construction rather than by a heuristic that tries to
// recognise code.
func ParseFile(path string) (File, error) {
	f, ok := frontendFor(path)
	if !ok {
		return File{}, nil
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return File{}, err
	}
	return parseWith(f, path, src)
}

// ParseSourceFile is ParseFile for in-memory source, the path supplying only
// the extension and the recorded file name. `doppel query` reads a proposed
// declaration from stdin through it.
func ParseSourceFile(path string, src []byte) (File, error) {
	f, ok := frontendFor(path)
	if !ok {
		return File{}, nil
	}
	return parseWith(f, path, src)
}

// Parse is ParseFile's functions alone.
func Parse(path string) ([]CodeUnit, error) {
	f, err := ParseFile(path)
	return f.Units, err
}

// ParseSource is ParseSourceFile's functions alone. It exists so tests — here,
// in the tagger and in the lexicon — can parse inline snippets without
// touching disk.
func ParseSource(path string, src []byte) ([]CodeUnit, error) {
	f, err := ParseSourceFile(path, src)
	return f.Units, err
}

func parseWith(fe Frontend, path string, src []byte) (File, error) {
	f, err := fe.Parse(path, src)
	if err != nil || f == nil {
		return File{}, err
	}
	return File{Lang: f.Lang, Units: unitsFrom(*f), Types: typesFrom(*f), TypesUnread: f.TypesUnread}, nil
}

// Certain builds memberships asserted without reservation — confidence 1.0.
//
// It exists for the callers that legitimately have bare IDs and no grading:
// test fixtures pinning behavior that has nothing to do with confidence, and
// any consumer handed a plain list. Production tagging never uses it; the
// lexicon derives its confidences from the corpus.
func Certain(ids ...string) []Concept {
	if len(ids) == 0 {
		return nil
	}
	out := make([]Concept, len(ids))
	for i, id := range ids {
		out[i] = Concept{ID: id, Confidence: 1}
	}
	return out
}

// unitsFrom projects a parsed file onto CodeUnits.
//
// This is the neutral half of the frontend contract and the whole reason the
// IR exists: everything above it is language-specific, everything below it —
// the fingerprint, the signals, the call graph, the lexicon, and every
// corpus statistic — reads only what this produces. A frontend that fills a
// syntax.File gets all of it without writing any of it.
func unitsFrom(f syntax.File) []CodeUnit {
	var units []CodeUnit
	for _, fn := range f.Funcs {
		units = append(units, CodeUnit{
			Name:         qualifyName(fn),
			File:         f.Path,
			Lang:         f.Lang,
			StartLine:    fn.StartLine,
			Body:         fn.Source,
			Signature:    signatureOf(fn),
			Package:      f.Package,
			DocComment:   fn.Doc,
			Exported:     fn.Exported,
			ReceiverType: fn.Receiver,
			Callees:      fn.Callees,
			Fingerprint:  fingerprint.Build(&fn),
			Signals:      extractSignals(fn, f),
			Generated:    f.Generated,
			Targets:      f.Targets,
			Variant:      f.Variant,
			Canonical:    fn.Shape(),
			CanonRules:   fn.CanonRules,
		})
	}
	return units
}

// qualifyName is the "*Server.Start" naming scheme: a method keeps its
// receiver, a plain function is its own name. MethodName is the only safe
// inverse.
func qualifyName(fn syntax.Func) string {
	if fn.Receiver == "" {
		return fn.Name
	}
	return fn.Receiver + "." + fn.Name
}

// extractSignature returns "(params) (results)" for a function declaration:
// parameter and result types in declaration order, names dropped, one entry
// per declared name ("a, b int" is "int, int"), results parenthesized whenever
// any exist — "([]int) (int)", "(context.Context) (error)", "()".
//
// It prints each field's Type expression individually. The earlier version
// handed the whole *ast.FieldList to go/printer, which accepts only Expr,
// Stmt, Decl, Spec and File nodes and silently wrote nothing — so every unit
// carried an empty signature and every report's Signature column was blank.
// This string is rendered text only; fingerprint.Types is what scores.
func signatureOf(fn syntax.Func) string {
	sig := "(" + paramTypes(fn.Params) + ")"
	if len(fn.Results) > 0 {
		sig += " (" + paramTypes(fn.Results) + ")"
	}
	return sig
}

// paramTypes renders parameter types, comma-separated. Params already carry
// one entry per declared name, so arity survives without counting names here.
// An unrenderable type prints "?" rather than being dropped silently, which is
// the one way this differs from the type set the fingerprint scores.
func paramTypes(params []syntax.Param) string {
	if len(params) == 0 {
		return ""
	}
	parts := make([]string, 0, len(params))
	for _, p := range params {
		if p.Type == "" {
			parts = append(parts, "?")
			continue
		}
		parts = append(parts, p.Type)
	}
	return strings.Join(parts, ", ")
}
