package cmd

import (
	"fmt"
	"io"

	"github.com/LukasSelin/doppel/internal/parallel"
	"github.com/LukasSelin/doppel/internal/parser"
)

// parseAll parses every admitted path and returns the units, and the type
// declarations beside them, in path order.
//
// # Order is the contract
//
// Everything downstream is positional — docs[i] describes units[i], a pair
// carries AIdx/BIdx into that slice, and the snapshot's pair sides are ordered
// by name precisely because indices are walk positions. So the parallelism here
// is allowed exactly one freedom, which file gets parsed when, and none at all
// over where its units land: results go into a slot per path and are
// concatenated in path order afterwards. filepath.WalkDir is lexical, so that
// is the same order the sequential loop produced.
//
// Warnings are collected and printed in the same path order rather than as
// they happen, for two reasons: the progress writer is not safe for concurrent
// use, and a run's stderr is read by the examples wrapper, so reordering it
// would be a visible change with no cause behind it.
//
// # Safety
//
// parser.ParseFile builds a token.FileSet per call and the frontend registry is
// written only by package init, so nothing here is shared but the results
// slice, which each index is written by exactly one goroutine. Verified under
// -race over the ladder.
func parseAll(paths []string, progress io.Writer) ([]parser.CodeUnit, []parser.TypeUnit) {
	if len(paths) == 0 {
		return nil, nil
	}
	type result struct {
		file parser.File
		err  error
	}
	results := make([]result, len(paths))

	parallel.Blocks(len(paths), parseBlock, minFilesPerWorker, func(i int) {
		results[i].file, results[i].err = parser.ParseFile(paths[i])
	})

	n := 0
	for i := range results {
		n += len(results[i].file.Units)
	}
	units := make([]parser.CodeUnit, 0, n)
	var types []parser.TypeUnit
	for i := range results {
		if results[i].err != nil {
			// Unreadable file or a frontend that refused it: warned and
			// skipped, never fatal, exactly as the sequential walk did.
			fmt.Fprintf(progress, "  warn: %s: %v\n", paths[i], results[i].err)
			continue
		}
		units = append(units, results[i].file.Units...)
		types = append(types, results[i].file.Types...)
	}
	return units, types
}

// parseBlock is how many consecutive files a worker claims per atomic bump.
// One file is a few hundred microseconds against an atomic of a few
// nanoseconds, so the counter is free at any block size and the only thing
// that matters is not stranding a worker on a tail of large files; 4 keeps the
// bookkeeping negligible without coarsening the balance.
const parseBlock = 4

// minFilesPerWorker keeps a small tree sequential, where the goroutines would
// cost more than the walk does.
const minFilesPerWorker = 16
