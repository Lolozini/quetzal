package templates_test

import (
	"strings"
	"testing"

	"github.com/lolozini/quetzal/templates"
)

// A default password in a public repository is everyone's.
func TestBuiltinTemplatesShipNoPassword(t *testing.T) {
	st := newStore(t)
	if err := templates.Seed(st); err != nil {
		t.Fatal(err)
	}
	ts, err := st.ListTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ts {
		for _, v := range x.Variables {
			if n := strings.ToUpper(v.EnvVariable); v.Default != "" && (v.Secret || strings.Contains(n, "PASS") || strings.Contains(n, "KEY") || strings.Contains(n, "TOKEN")) {
				t.Errorf("%s: %s has a default", x.Slug, v.EnvVariable)
			}
		}
	}
}
