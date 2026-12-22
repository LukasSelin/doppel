package bench

import (
	"os"
	"strconv"
	"testing"
)

// admission is what decides whether a tree at T can be a unit of an outcome
// study, before anything about its window is read: how many functions the study
// would rank, and how many pairs doppel would list.
type admission struct {
	Functions int `json:"functions"`
	Doppel    int `json:"doppel"` // -1 when the tree was over the function limit and not ranked
}

// TestAdmissionAt writes one tree's admission counts for
// scripts/new-codebases.sh select. The list is the one TestSizeRankingsAt
// writes and `historylabel compare -min-doppel` counts: the same population,
// the same calibrated run, the same cut.
//
//	DOPPEL_BENCH_ADMISSION_AT=<tree at T> DOPPEL_BENCH_ADMISSION_OUT=<file> \
//	[DOPPEL_BENCH_ADMISSION_MAX=<functions>] go test ./internal/bench/ -run TestAdmissionAt
func TestAdmissionAt(t *testing.T) {
	root := os.Getenv("DOPPEL_BENCH_ADMISSION_AT")
	if root == "" {
		t.Skip("set DOPPEL_BENCH_ADMISSION_AT to a tree to count")
	}
	out := os.Getenv("DOPPEL_BENCH_ADMISSION_OUT")
	if out == "" {
		t.Fatal("DOPPEL_BENCH_ADMISSION_OUT is required")
	}
	limit := 0
	if v := os.Getenv("DOPPEL_BENCH_ADMISSION_MAX"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatal(err)
		}
		limit = n
	}
	units := rankingsUnits(t, root)
	a := admission{Functions: len(units), Doppel: -1}
	switch {
	case len(units) == 0:
		a.Doppel = 0
	case limit == 0 || len(units) <= limit:
		br, err := prepareBaselineRunOf(root, units)
		if err != nil {
			t.Fatal(err)
		}
		a.Doppel = min(len(doppelOrder(br.run, br.run.Pairs)), rankingsTop)
	}
	writeRankingsFile(t, out, a)
}
