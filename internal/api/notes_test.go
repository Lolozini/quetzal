package api

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// noteCodes are the ways the code gives a note its code: at the call, or in the
// tables of internal/backup that word a Job's failure.
var noteCodes = []*regexp.Regexp{
	regexp.MustCompile(`note\.Newf?\(\s*"([^"]+)"`),
	regexp.MustCompile(`holdOperation\(b, "([^"]+)"`),
	regexp.MustCompile(`(?m)^\t\{"([^"]+)", \[\]string\{`),
	regexp.MustCompile(`(?m)^\t\{\[\]string\{.*\}, "([^"]+)",$`),
}

// A note's code is published, and the panel has words for it: a code missing
// from openapi.yaml is one nobody can rely on, and one the panel does not know
// shows the whole message in English.
func TestNoteCodes(t *testing.T) {
	source := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, re := range noteCodes {
				for _, m := range re.FindAllSubmatch(src, -1) {
					source[string(m[1])] = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{"server_running", "job_missing", "store_unreachable", "import_file_outside"} {
		if !source[c] {
			t.Errorf("%q is not found in the source any more: this test no longer reads it", c)
		}
	}
	wellFormed := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	for c := range source {
		if !wellFormed.MatchString(c) {
			t.Errorf("%q is not a snake_case code", c)
		}
	}

	raw, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	published := spec.Components.Schemas["NoteCode"].Enum
	compareCodes(t, "the server says", source, "openapi.yaml lists", toSet(published))
	if !slices.IsSorted(published) {
		t.Error("openapi.yaml: keep NoteCode sorted")
	}

	ts, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "notes.ts"))
	if err != nil {
		t.Fatal(err)
	}
	worded := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z0-9_]+): \((?:t|_)\b`).FindAllStringSubmatch(string(ts), -1) {
		worded[m[1]] = true
	}
	compareCodes(t, "the server says", source, "web/src/notes.ts has words for", worded)
}
