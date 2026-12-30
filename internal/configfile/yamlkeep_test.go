package configfile

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// What a YAML file says and no value sets stays as it is written.
func TestYAMLKeepsWhatItDoesNotSet(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "c.yml", `# by hand
server:
  port: 1 # the game's
  enabled: yes
  opened: 2026-12-30
  code: 0123
  big: 123456789012345678901
  motd: 'on: air'
list: [a, off]
`)
	if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"server.port": "2", "server.new.deep": "true"}}}, env(nil)); err != nil {
		t.Fatal(err)
	}
	got := read(t, dir, "c.yml")
	for _, want := range []string{"# by hand\n", "port: 2 # the game's\n", "enabled: yes\n", "opened: 2026-12-30\n", "code: 0123\n", "big: 123456789012345678901\n", "motd: 'on: air'\n", "deep: true\n", "list: [a, off]\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in the file:\n%s", want, got)
		}
	}
	// Setting the same again changes nothing.
	if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"server.port": "2", "server.new.deep": "true"}}}, env(nil)); err != nil {
		t.Fatal(err)
	}
	if again := read(t, dir, "c.yml"); again != got {
		t.Errorf("a second pass changes the file:\n%s\nthen\n%s", got, again)
	}
}

// A value set where an anchor or a merge brings one changes in that place
// alone, and the maps around keep what they had.
func TestYAMLSetsOnePlaceOfASharedMap(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "c.yml", "base: &b {port: 1, name: x}\none: *b\ntwo:\n  <<: *b\n  name: y\n")
	if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"one.port": "2", "two.port": "3"}}}, env(nil)); err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string]any
	if err := yaml.Unmarshal([]byte(read(t, dir, "c.yml")), &doc); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]map[string]any{"base": {"port": 1, "name": "x"}, "one": {"port": 2, "name": "x"}, "two": {"port": 3, "name": "y"}} {
		if doc[k]["port"] != want["port"] || doc[k]["name"] != want["name"] || len(doc[k]) != 2 {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
}

// Files that hold nothing yet, or nothing but a comment, take the values.
func TestYAMLFillsAnEmptyFile(t *testing.T) {
	for _, body := range []string{"", "\n", "# nothing yet\n", "a:\n", "{}\n"} {
		dir := t.TempDir()
		write(t, dir, "c.yml", body)
		if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"a.b": "1"}}}, env(nil)); err != nil {
			t.Errorf("%q: %v", body, err)
			continue
		}
		var doc map[string]map[string]any
		if err := yaml.Unmarshal([]byte(read(t, dir, "c.yml")), &doc); err != nil || doc["a"]["b"] != 1 {
			t.Errorf("%q gives %q (%v)", body, read(t, dir, "c.yml"), err)
		}
	}
}

// A folded text keeps its value, however many times the server starts.
func TestYAMLKeepsAFoldedText(t *testing.T) {
	for _, mark := range []string{">", ">-", ">+"} {
		dir := t.TempDir()
		write(t, dir, "c.yml", "motd: "+mark+"\n  one\n    further in\n  two\n  three\n\nport: 1\n")
		motd := func() any {
			var doc map[string]any
			if err := yaml.Unmarshal([]byte(read(t, dir, "c.yml")), &doc); err != nil {
				t.Fatal(err)
			}
			return doc["motd"]
		}
		was := motd()
		for range 3 {
			if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"port": "2"}}}, env(nil)); err != nil {
				t.Fatal(err)
			}
			if got := motd(); got != was {
				t.Fatalf("%s: %q, want %q", mark, got, was)
			}
		}
	}
}

// The comments at the top and at the end of the file, apart from any key, stay
// too, whatever the line endings.
func TestYAMLKeepsTheCommentsAroundTheMap(t *testing.T) {
	for was, want := range map[string]string{
		"# title\n# by hand\n\nport: 1\n\n# the end\n": "# title\n# by hand\n\nport: 2\n\n# the end\n",
		"# nothing yet\n# but this\n":                  "# nothing yet\n# but this\n\nport: 2\n",
	} {
		for _, eol := range []string{"\n", "\r\n"} {
			dir := t.TempDir()
			write(t, dir, "c.yml", strings.ReplaceAll(was, "\n", eol))
			for range 2 {
				if err := Render(dir, []Spec{{Path: "c.yml", Parser: "yaml", Find: map[string]string{"port": "2"}}}, env(nil)); err != nil {
					t.Fatal(err)
				}
				if got := read(t, dir, "c.yml"); got != want {
					t.Errorf("%q, want %q", got, want)
				}
			}
		}
	}
}
