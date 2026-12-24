package api

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
)

// Every way of setting a server's variables holds them to a size.
func TestVariablesAreHeldToASize(t *testing.T) {
	tmpl := &models.Template{}
	for i := range 8 {
		tmpl.Variables = append(tmpl.Variables, models.TemplateVariable{EnvVariable: fmt.Sprintf("V%d", i), Editable: true})
	}
	filled := func(n, size int) map[string]string {
		m := map[string]string{}
		for i := range n {
			m[fmt.Sprintf("V%d", i)] = strings.Repeat("x", size)
		}
		return m
	}
	ways := map[string]func(cur, req map[string]string) error{
		"creation": func(cur, req map[string]string) error {
			all := map[string]string{}
			for _, m := range []map[string]string{cur, req} {
				for k, v := range m {
					all[k] = v
				}
			}
			_, err := resolveEnv(tmpl, all)
			return err
		},
		"edit":     func(cur, req map[string]string) error { _, err := resolveEnvUpdate(tmpl, cur, req); return err },
		"template": func(cur, req map[string]string) error { _, _, err := resolveEnvSwitch(tmpl, cur, req); return err },
	}
	last := map[string]string{"V7": "small"}
	for name, set := range ways {
		for _, c := range []struct {
			what     string
			cur, req map[string]string
			code     string
		}{
			{"the largest value", nil, filled(1, maxVariableBytes), ""},
			{"one value too long", nil, filled(1, maxVariableBytes+1), "variable_too_large"},
			{"three large values", filled(3, maxVariableBytes), last, ""},
			// Set a few at a time, they add up all the same.
			{"too much together", filled(4, maxVariableBytes), last, "variables_too_large"},
		} {
			err := set(c.cur, c.req)
			var ae *apierr.Error
			got := ""
			if errors.As(err, &ae) {
				got = ae.Code
			} else if err != nil {
				t.Errorf("%s, %s: %v", name, c.what, err)
			}
			if got != c.code {
				t.Errorf("%s, %s: code %q, want %q", name, c.what, got, c.code)
			}
		}
	}
}
