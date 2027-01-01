package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOrigins(t *testing.T) {
	const head = "corpus\tk\tsince\tsince_date\tend\tend_date\tgo_commits\n"
	dir := t.TempDir()
	put := func(corpus, rows string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, corpus+".origins.tsv"), []byte(head+rows), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("a", "a\t3\ts\t2013-11-05\te\t2017-12-04\t348\n")
	put("bad", "bad\tthree\ts\t2013-11-05\te\t2017-12-04\t348\n")
	put("long", strings.Repeat("x", 1<<17)+"\n")

	rows, err := readOrigins(dir, []string{"none", "a"})
	if err != nil || len(rows) != 1 || rows[0].k != 3 || rows[0].corpus != "a" || rows[0].commits != "348" {
		t.Errorf("got %+v, %v", rows, err)
	}
	if rows, err := readOrigins(dir, []string{"none"}); err != nil || rows == nil || len(rows) != 0 {
		t.Errorf("no file: got %#v, %v, want an empty list", rows, err)
	}
	for _, corpus := range []string{"bad", "long"} {
		if _, err := readOrigins(dir, []string{"a", corpus}); err == nil || !strings.Contains(err.Error(), corpus+".origins.tsv") {
			t.Errorf("%s: got error %v, want one that names the file", corpus, err)
		}
	}
}
