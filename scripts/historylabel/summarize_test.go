package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadStudiesRejectsUnusableParams(t *testing.T) {
	const good = `{"corpus":"a","params":{"threshold":0.81,"structMin":0.4}}`
	for name, c := range map[string]struct{ study, want string }{
		"good":       {good, ""},
		"wrong type": {`{"corpus":"b","params":{"threshold":"0.81"}}`, "params: json:"},
		"null":       {`{"corpus":"b","params":null}`, "no params"},
		"missing":    {`{"corpus":"b"}`, "no params"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			paths := []string{filepath.Join(dir, "a.cost.json"), filepath.Join(dir, "b.cost.json")}
			for i, text := range []string{good, c.study} {
				if err := os.WriteFile(paths[i], []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			studies, params, err := readStudies(paths)
			if c.want == "" {
				if err != nil || len(studies) != 2 || len(params) != 2 || params[1].Threshold != 0.81 || params[1].StructMin != 0.4 {
					t.Fatalf("got %d studies, params %+v, error %v", len(studies), params, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), paths[1]) {
				t.Errorf("got error %v, want one naming %s and %q", err, paths[1], c.want)
			}
		})
	}
}
