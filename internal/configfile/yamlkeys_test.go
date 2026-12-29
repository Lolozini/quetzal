package configfile

import (
	"strings"
	"testing"
)

// A value set in a map that has a number for a key leaves the others there.
func TestYAMLKeepsAMapWithANumberKey(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "c.yml", "worlds:\n  1: overworld\n  2: nether\n  port: 1\n  owner: alice\n")
	if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"worlds.port": "2", "worlds.1": "overworld_new"}}}, env(nil)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "c.yml"); strings.Count(got, "1:") != 1 || !strings.Contains(got, "1: overworld_new") || !strings.Contains(got, "2: nether") || !strings.Contains(got, "alice") {
		t.Errorf("entries lost, the file is now:\n%s", got)
	}
}
