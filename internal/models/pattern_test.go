package models

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCompilePatternBoundsWhatItCompiles(t *testing.T) {
	for _, ok := range []string{
		`^([\w\d._-]+)(\.jar)$`, `^(latest|snapshot|\d+\.\d+(\.\d+)?)$`, `^[a-zA-Z0-9]{1,1000}$`,
		`^([a-z0-9-]{1,63}\.){1,8}[a-z]{2,63}$`, strings.Repeat("a", MaxPatternLen), `^[\p{L}\p{N}\p{M}_ -]{1,64}$`, `(?i)^[a-z0-9 é-ü_-]+$`,
	} {
		if _, size, err := CompilePattern(ok); err != nil || size == 0 {
			t.Errorf("%.60q: size %d, %v", ok, size, err)
		}
	}
	for _, large := range []string{
		`[` + strings.Repeat(`\p{L}`, 100) + `]`, `(?si)[` + strings.Repeat("B-\U0001E942", 20) + `]`,
		strings.Repeat("a", MaxPatternLen+1), strings.Repeat(`a{1000}`, 50), strings.Repeat(`(?:a?){1000}`, 20), `([a-z]{10}[0-9]{10}){100}[a-z]{1000,}` + strings.Repeat(`(\d{30}x){30}`, 3),
	} {
		if _, _, err := CompilePattern(large); !errors.Is(err, ErrPatternTooLarge) {
			t.Errorf("%.60q: %v, want it refused as too large", large, err)
		}
	}
	if _, _, err := CompilePattern(`(?!a)`); err == nil || errors.Is(err, ErrPatternTooLarge) {
		t.Errorf("a pattern RE2 does not read: %v", err)
	}
}

// A rule over the limits is not checked, as one RE2 does not read, and a value
// too long to be matched is refused.
func TestARuleOverTheLimitsIsNotRun(t *testing.T) {
	start := time.Now()
	v := TemplateVariable{EnvVariable: "X", Rules: "regex:/" + strings.Repeat(`(?:a?){1000}`, 100) + "$/"}
	if err := v.Validate(strings.Repeat("a", 20000)); err != nil {
		t.Errorf("refused: %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %s", took)
	}
	v.Rules = `regex:/^a+$/`
	if err := v.Validate(strings.Repeat("a", MaxPatternValue)); err != nil {
		t.Errorf("a value at the limit was refused: %v", err)
	}
	if err := v.Validate(strings.Repeat("a", MaxPatternValue+1)); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("a value past the limit: %v", err)
	}
}

func TestSplitRules(t *testing.T) {
	for expr, want := range map[string][]string{
		"":                               nil,
		"required|string|max:20":         {"required", "string", "max:20"},
		" required | string ||":          {"required", "string"},
		"regex:/^(a|b)$/|required":       {"regex:/^(a|b)$/", "required"},
		"required|regex:/^(a|b)$/i |max": {"required", "regex:/^(a|b)$/i", "max"},
		"not_regex:/a|b/|in:x,y":         {"not_regex:/a|b/", "in:x,y"},
		"regex:/a/|regex:#b|/#s|c":       {"regex:/a/", "regex:#b|/#s", "c"},
		"regex:/never|closed|required":   {"regex:/never|closed|required"},
		"regex:/a/b|c/|d":                {"regex:/a/b|c/", "d"},
		"regex:":                         {"regex:"},
		"regex :/a|b/|c":                 {"regex :/a|b/", "c"},
		"regex:/|/|x":                    {"regex:/|/", "x"},
	} {
		if got := splitRules(expr); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", expr, got, want)
		}
	}
	// A pattern that never ends is read once, whatever its length.
	start := time.Now()
	if got := splitRules("regex:/" + strings.Repeat("|", 200_000)); len(got) != 1 {
		t.Errorf("%d rules, want 1", len(got))
	}
	if got := splitRules(strings.Repeat("a|", 500_000)); len(got) != 500_000 {
		t.Errorf("%d rules, want 500000", len(got))
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %s", took)
	}
}

// Expressions within their own limit are bounded together as well, and the
// check stops at the limit rather than after compiling them all.
func TestPatternsAreBoundedTogether(t *testing.T) {
	rule := `regex:/^[a-z]{0,1000}[0-9]{0,1000}$/`
	many := strings.Repeat(rule+"|", 20_000)
	vars := func(n int, rules string) (out []TemplateVariable) {
		for range n {
			out = append(out, TemplateVariable{EnvVariable: "X", Rules: rules})
		}
		return out
	}
	start := time.Now()
	for name, tmpl := range map[string]*Template{
		"one variable":        {Variables: vars(1, many)},
		"unicode classes":     {Variables: vars(1, strings.Repeat(`regex:/^[`+strings.Repeat(`\p{L}\P{N}`, 4)+`]$/|`, 5000))},
		"wide ranges":         {Variables: vars(1, strings.Repeat(`regex:/[`+strings.Repeat("B-\U0001E942", 250)+`]/i|`, 200))},
		"a space in the name": {Variables: vars(1, strings.Repeat("regex :/^[a-z]{0,1000}$/|", 20_000))},
		"unreadable patterns": {Variables: vars(1, strings.Repeat(`regex:/(?!a)/|`, 100_000))},
		"many variables":      {Variables: vars(10_000, rule)},
		"done lines":          {Done: strings.Split(strings.Repeat("regex:^[a-z]{0,1000}$\n", 90), "\n")},
		"many done lines":     {Done: strings.Split(strings.Repeat("regex:^[a-z]{0,1000}$\n", 50_000), "\n")},
	} {
		if err := tmpl.CheckPatterns(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := (&Template{Variables: vars(30, rule), Done: []string{"regex:^Done$", "x"}}).CheckPatterns(); err != nil {
		t.Errorf("a template with 30 such variables: %v", err)
	}
	if err := vars(1, many)[0].Validate("abc123"); err != nil {
		t.Errorf("a value that follows the rules: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %s", took)
	}
}
