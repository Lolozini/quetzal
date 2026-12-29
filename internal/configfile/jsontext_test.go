package configfile

import "testing"

// Text that reads as a number JSON cannot hold is written as text.
func TestJSONTakesAnyText(t *testing.T) {
	for _, v := range []string{"Infinity", "nan"} {
		dir := t.TempDir()
		write(t, dir, "c.json", `{"port":1}`)
		if err := Render(dir, []Spec{{Path: "c.json", Parser: "json", Find: map[string]string{"port": "2", "name": "${N}"}}}, env(map[string]string{"N": v})); err != nil {
			t.Errorf("%s: %v; file %s", v, err, read(t, dir, "c.json"))
		}
	}
}
