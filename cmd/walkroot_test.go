package cmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var walkRootParams = Params{TestsMode: "exclude", Generated: "exclude"}

// A path that does not exist is a mistake in the command, not an empty
// codebase. It used to read as one: "No functions found." and exit 0, which a
// script takes for a clean result.
func TestIndexRejectsMissingRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	_, err := index(missing, walkRootParams, nil, nil)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("index(%s) error = %v, want fs.ErrNotExist", missing, err)
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("error %q does not name the path", err)
	}
}

// An existing directory with no code in it stays what it was: an empty corpus,
// and not an error.
func TestIndexAcceptsEmptyRoot(t *testing.T) {
	res, err := index(t.TempDir(), walkRootParams, nil, nil)
	if err != nil {
		t.Fatalf("empty directory: %v", err)
	}
	if len(res.Units) != 0 {
		t.Errorf("empty directory produced %d units", len(res.Units))
	}
}

// One broken file is warned about and costs only its own functions.
func TestIndexWarnsAboutUnparseableFile(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"ok.go":     "package p\n\nfunc Kept(a int) int {\n\tif a > 1 {\n\t\treturn a\n\t}\n\treturn 0\n}\n",
		"broken.go": "package p\n\nfunc AlsoFine() {}\n\nfunc Lost( {\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var progress bytes.Buffer
	res, err := index(dir, walkRootParams, &progress, nil)
	if err != nil {
		t.Fatalf("a syntax error in one file must not fail the run: %v", err)
	}
	if len(res.Units) != 1 || res.Units[0].Name != "Kept" {
		t.Errorf("units = %v, want only Kept", res.Units)
	}
	if got := progress.String(); !strings.Contains(got, "warn: "+filepath.Join(dir, "broken.go")) {
		t.Errorf("no warning names broken.go:\n%s", got)
	}
}
