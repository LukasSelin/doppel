package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(path, []byte("an older and longer summary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeText(path, func(w io.Writer) {
		if old, _ := os.ReadFile(path); len(old) == 0 {
			t.Error("the old file was emptied before the new text was ready")
		}
		fmt.Fprintln(w, "new")
	})
	if got, _ := os.ReadFile(path); err != nil || string(got) != "new\n" {
		t.Errorf("got %q, %v", got, err)
	}
	if err := writeText(t.TempDir(), func(io.Writer) {}); err == nil {
		t.Error("writing to a folder gave no error")
	}
}
