package configfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPropertiesPatchAndAppendAndExpand(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "server.properties", "# header\nmotd=old\nmax-players=20\n")
	specs := []Spec{{
		Path:   "server.properties",
		Parser: "properties",
		Find: map[string]string{
			"motd":          "Hello ${WORLD}",
			"server-port":   "25565", // new key -> appended
			"rcon.password": "${SECRET}",
		},
	}}
	if err := Render(dir, specs, env(map[string]string{"WORLD": "Quetzal", "SECRET": "s3cr3t"})); err != nil {
		t.Fatal(err)
	}
	got := read(t, dir, "server.properties")
	for _, want := range []string{"# header", "motd=Hello Quetzal", "max-players=20", "server-port=25565", "rcon.password=s3cr3t"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "motd=old") {
		t.Error("old value not replaced")
	}
}

func TestPropertiesCreatesFileWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	specs := []Spec{{Path: "sub/new.properties", Parser: "properties", Find: map[string]string{"a": "1"}}}
	if err := Render(dir, specs, env(nil)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "sub/new.properties"); strings.TrimSpace(got) != "a=1" {
		t.Errorf("created file = %q", got)
	}
}

func TestJSONNestedAndCoercion(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "config.json", `{"server":{"name":"old"},"keep":true}`)
	specs := []Spec{{
		Path:   "config.json",
		Parser: "json",
		Find: map[string]string{
			"server.name":        "New",
			"server.port":        "25565",
			"server.pvp":         "true",
			"server.ratio":       "1.5",
			"server.description": "a string",
		},
	}}
	if err := Render(dir, specs, env(nil)); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(read(t, dir, "config.json")), &doc); err != nil {
		t.Fatal(err)
	}
	srv := doc["server"].(map[string]any)
	if srv["name"] != "New" {
		t.Errorf("name = %v", srv["name"])
	}
	if srv["port"].(float64) != 25565 { // JSON numbers decode as float64
		t.Errorf("port not coerced to number: %v (%T)", srv["port"], srv["port"])
	}
	if srv["pvp"] != true {
		t.Errorf("pvp not coerced to bool: %v", srv["pvp"])
	}
	if srv["ratio"].(float64) != 1.5 {
		t.Errorf("ratio = %v", srv["ratio"])
	}
	if srv["description"] != "a string" {
		t.Errorf("description = %v", srv["description"])
	}
	if doc["keep"] != true {
		t.Errorf("existing key not preserved: %v", doc["keep"])
	}
}

func TestYAMLNested(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "config.yml", "settings:\n  name: old\n  extra: keep\n")
	specs := []Spec{{
		Path:   "config.yml",
		Parser: "yaml",
		Find:   map[string]string{"settings.name": "New", "settings.maxplayers": "100"},
	}}
	if err := Render(dir, specs, env(nil)); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(read(t, dir, "config.yml")), &doc); err != nil {
		t.Fatal(err)
	}
	settings := doc["settings"].(map[string]any)
	if settings["name"] != "New" {
		t.Errorf("name = %v", settings["name"])
	}
	if settings["maxplayers"] != 100 {
		t.Errorf("maxplayers not coerced to int: %v (%T)", settings["maxplayers"], settings["maxplayers"])
	}
	if settings["extra"] != "keep" {
		t.Errorf("existing key lost: %v", settings["extra"])
	}
}

func TestINISections(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ini", "[net]\nport=1\n[other]\nx=y\n")
	specs := []Spec{{
		Path:   "app.ini",
		Parser: "ini",
		Find:   map[string]string{"net.port": "25565", "net.host": "0.0.0.0", "top": "v"},
	}}
	if err := Render(dir, specs, env(nil)); err != nil {
		t.Fatal(err)
	}
	got := read(t, dir, "app.ini")
	if !strings.Contains(got, "port=25565") {
		t.Errorf("net.port not patched:\n%s", got)
	}
	for _, want := range []string{"host=0.0.0.0", "top=v", "x=y"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestFileParserReplacesLine(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run.sh", "#!/bin/sh\nJAVA_OPTS=-Xmx1G\necho run\n")
	specs := []Spec{{Path: "run.sh", Parser: "file", Find: map[string]string{"JAVA_OPTS": "JAVA_OPTS=-Xmx4G"}}}
	if err := Render(dir, specs, env(nil)); err != nil {
		t.Fatal(err)
	}
	got := read(t, dir, "run.sh")
	if !strings.Contains(got, "JAVA_OPTS=-Xmx4G") || strings.Contains(got, "Xmx1G") {
		t.Errorf("line not replaced:\n%s", got)
	}
}

func TestEnvValueInsertedLiterallyNoRecursion(t *testing.T) {
	// A secret value containing '$' must be inserted verbatim, not re-expanded.
	dir := t.TempDir()
	specs := []Spec{{Path: "x.properties", Parser: "properties", Find: map[string]string{"pw": "${PW}"}}}
	if err := Render(dir, specs, env(map[string]string{"PW": "a$bc${NOPE}", "NOPE": "LEAK"})); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "x.properties"); !strings.Contains(got, "pw=a$bc${NOPE}") {
		t.Errorf("env value was re-expanded: %q", got)
	}
}

func TestRenderConfinesPath(t *testing.T) {
	dir := t.TempDir()
	specs := []Spec{{Path: "../../escape.txt", Parser: "properties", Find: map[string]string{"a": "1"}}}
	if err := Render(dir, specs, env(nil)); err != nil {
		t.Fatal(err)
	}
	// The file must land under dir, never at the real parent.
	if _, err := os.Stat(filepath.Join(dir, "escape.txt")); err != nil {
		t.Errorf("expected confined file under root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape.txt")); err == nil {
		t.Error("path traversal escaped the root")
	}
}

// An existing config that cannot be read must abort the render, not be treated
// as empty: every parser rewrites the whole file from what it read, so an
// unreadable file would come back holding only the managed keys.
func TestRenderRefusesToClobberUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: an unreadable file cannot be simulated")
	}
	root := t.TempDir()
	path := filepath.Join(root, "server.properties")
	const original = "motd=my server\nmax-players=40\n"
	if err := os.WriteFile(path, []byte(original), 0o000); err != nil {
		t.Fatal(err)
	}
	err := Render(root, []Spec{{
		Path: "server.properties", Parser: "properties",
		Find: map[string]string{"server-port": "25565"},
	}}, func(string) string { return "" })
	if err == nil {
		t.Fatal("render reported success on an unreadable config")
	}
	// The file must be untouched (read it back with the mode restored).
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	got, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != original {
		t.Errorf("config was overwritten:\n got %q\nwant %q", got, original)
	}
}

// A startup variable is typed by whoever may edit the server's variables, who
// is not necessarily allowed to edit its files. A line break in its value must
// not turn into a line, and so a key, of the config file.
func TestValueCannotAddLines(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "server.properties", "online-mode=true\nmax-players=10\n")
	write(t, dir, "config.ini", "[server]\nname=a\n")
	specs := []Spec{
		{Path: "server.properties", Parser: "properties", Find: map[string]string{"max-players": "${MAX}"}},
		{Path: "config.ini", Parser: "ini", Find: map[string]string{"server.name": "${MAX}"}},
	}
	if err := Render(dir, specs, env(map[string]string{"MAX": "20\nonline-mode=false\r\nop=me"})); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, dir, "server.properties"), "online-mode=true\nmax-players=20 online-mode=false  op=me\n"; got != want {
		t.Errorf("server.properties = %q, want %q", got, want)
	}
	if got, want := read(t, dir, "config.ini"), "[server]\nname=20 online-mode=false  op=me\n"; got != want {
		t.Errorf("config.ini = %q, want %q", got, want)
	}
}

// A key missing from an INI file goes into its own section; a top-level one
// before the first section, where it is still top-level when read back.
func TestINIInsertsWhereTheKeyBelongs(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "c.ini", "[a]\nx=1\n\n[b]\ny=2\n")
	specs := []Spec{{Path: "c.ini", Parser: "ini", Find: map[string]string{"top": "0", "a.z": "3", "c.w": "4"}}}
	for range 2 { // the second pass must change nothing
		if err := Render(dir, specs, env(nil)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := read(t, dir, "c.ini"), "top=0\n[a]\nx=1\nz=3\n\n[b]\ny=2\n[c]\nw=4\n"; got != want {
		t.Errorf("c.ini = %q, want %q", got, want)
	}
}

// Unreal Engine games name their sections after classes, dots included, and
// their eggs bracket the section: "[/Script/Engine.GameSession].MaxPlayers" is
// MaxPlayers in [/Script/Engine.GameSession], as Wings reads it. Split at its
// first dot, it became a section "[/Script/Engine" holding a key
// "GameSession].MaxPlayers", added at the end of the file, and the game never
// saw the value: Satisfactory's egg sets its player cap, its autosaves and its
// connection timeouts this way.
func TestINIBracketedSectionKeepsItsDots(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Engine.ini", "[/Script/OnlineSubsystemUtils.IpNetDriver]\nInitialConnectTimeout=120\nMaxClientRate=100000\n\n[Core.Log]\nLogNet=Warning\n")
	specs := []Spec{
		{Path: "Engine.ini", Parser: "ini", Find: map[string]string{
			"[/Script/OnlineSubsystemUtils.IpNetDriver].InitialConnectTimeout": "30",
			"[/Script/OnlineSubsystemUtils.IpNetDriver].ConnectionTimeout":     "20",
			"[/Script/FactoryGame.FGSaveSession].mNumRotatingAutosaves":        "3",
		}},
		{Path: "Game.ini", Parser: "ini", Find: map[string]string{"[/Script/Engine.GameSession].MaxPlayers": "4"}},
	}
	for range 2 { // the second pass must change nothing
		if err := Render(dir, specs, env(nil)); err != nil {
			t.Fatal(err)
		}
	}
	want := "[/Script/OnlineSubsystemUtils.IpNetDriver]\nInitialConnectTimeout=30\nMaxClientRate=100000\nConnectionTimeout=20\n\n" +
		"[Core.Log]\nLogNet=Warning\n[/Script/FactoryGame.FGSaveSession]\nmNumRotatingAutosaves=3\n"
	if got := read(t, dir, "Engine.ini"); got != want {
		t.Errorf("Engine.ini = %q, want %q", got, want)
	}
	if got, want := read(t, dir, "Game.ini"), "[/Script/Engine.GameSession]\nMaxPlayers=4\n"; got != want {
		t.Errorf("Game.ini = %q, want %q", got, want)
	}
}

func TestINIKeysAreReadAsWingsReadsThem(t *testing.T) {
	for in, want := range map[string]iniKey{
		"top":          {"", "top"},
		"net.port":     {"net", "port"},
		"net.a.b":      {"net", "a.b"},
		"[Core.Log].x": {"Core.Log", "x"},
		"[a.b]":        {"", "a.b"},
		" net . port ": {"net", "port"},
		"[/Script/Engine.GameSession].MaxPlayers": {"/Script/Engine.GameSession", "MaxPlayers"},
	} {
		if got := parseINIKey(in); got != want {
			t.Errorf("%q -> %+v, want %+v", in, got, want)
		}
	}
}

// In a line the egg writes, a value stays between the quotes it was put
// between: it cannot end them and go on with something else.
func TestValueStaysBetweenItsQuotes(t *testing.T) {
	for _, c := range []struct{ line, value, want string }{
		{`sv_hostname "${NAME}"`, `My server; the best`, `sv_hostname "My server; the best"`},
		{`sv_hostname "${NAME}"`, `x"; rcon_password "y`, `sv_hostname "x; rcon_password y"`},
		{`sv_hostname "${NAME}"`, `x\`, `sv_hostname "x"`},
		{`sv_hostname "$NAME" // set by "the panel"`, `x" ; quit "`, `sv_hostname "x ; quit " // set by "the panel"`},
		{`name = '${NAME}',`, `Bob's "place"`, `name = 'Bobs "place"',`},
		{`"a": "${NAME}${NONE}", "b": 1`, `x\`, `"a": "x", "b": 1`},
		{`"port": ${PORT}`, ``, `"port": 27015`},
		// Outside quotes the value is the egg's to frame: lists use ";".
		{`Mods=${NAME}`, `a;b"c"\`, `Mods=a;b"c"\`},
		{`motd: ${NAME}`, "a\u0085online-mode: false\u2028x: 1\r\ny: 2", `motd: a online-mode: false x: 1  y: 2`},
	} {
		dir := t.TempDir()
		specs := []Spec{{Path: "server.cfg", Parser: "file", Find: map[string]string{"key": c.line}}}
		if err := Render(dir, specs, env(map[string]string{"NAME": c.value, "PORT": "27015"})); err != nil {
			t.Fatal(err)
		}
		if got := read(t, dir, "server.cfg"); got != c.want+"\n" {
			t.Errorf("%s with %q: %q, want %q", c.line, c.value, got, c.want)
		}
	}
}

// A .properties value that ends with a backslash does not take the next key in;
// one inside a value, a unicode escape say, is left as it is.
func TestPropertiesValueEndsItsLine(t *testing.T) {
	for value, want := range map[string]string{
		`10\`:           `10\\`,
		`10\\`:          `10\\`,
		"10\\\n":        `10\ `,
		`\u00A7cHello`:  `\u00A7cHello`,
		`C:\\games\\x\`: `C:\\games\\x\\`,
	} {
		dir := t.TempDir()
		write(t, dir, "server.properties", "view-distance=8\nwhite-list=true\n")
		specs := []Spec{{Path: "server.properties", Parser: "properties", Find: map[string]string{"view-distance": "${V}"}}}
		for range 2 { // the second start changes nothing
			if err := Render(dir, specs, env(map[string]string{"V": value})); err != nil {
				t.Fatal(err)
			}
		}
		if got := read(t, dir, "server.properties"); got != "view-distance="+want+"\nwhite-list=true\n" {
			t.Errorf("%q written as %q, want %q", value, got, want)
		}
	}
}
