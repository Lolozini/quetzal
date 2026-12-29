package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// codesInSource collects the codes the server can answer: the literals given to
// apierr.New, Newf and Detail, to writeCode and to writeMissing, wherever they are, and the codes
// of the sentinels and of the statuses.
func codesInSource(t *testing.T) map[string]bool {
	t.Helper()
	codes := map[string]bool{internalCode: true}
	for _, c := range statusCodes {
		codes[c] = true
	}
	for _, s := range sentinelCodes {
		codes[s.code] = true
	}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		if filepath.Base(filepath.Dir(path)) == "apierr" || path == filepath.Join("..", "api", "errors.go") {
			return nil // the helpers, which take the code as an argument
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			at := -1
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				if fn.Name == "writeCode" || fn.Name == "writeMissing" {
					at = 2
				}
			case *ast.SelectorExpr:
				if x, ok := fn.X.(*ast.Ident); ok && x.Name == "apierr" && fn.Sel.Name != "Params" {
					at = 0
				}
			}
			if at < 0 {
				return true
			}
			lit, ok := call.Args[at].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("%s: the code must be a string literal, for this test to see it", fset.Position(call.Pos()))
				return true
			}
			code, _ := strconv.Unquote(lit.Value)
			codes[code] = true
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return codes
}

// The codes are a contract: the ones the server answers, the ones openapi.yaml
// publishes and the ones the panel has words for must be the same. A code
// renamed or dropped fails here, before it breaks a client.
func TestErrorCodes(t *testing.T) {
	source := codesInSource(t)
	wellFormed := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	for c := range source {
		if !wellFormed.MatchString(c) {
			t.Errorf("%q is not a snake_case code", c)
		}
	}

	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	raw, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	published := spec.Components.Schemas["ErrorCode"].Enum
	compareCodes(t, "the server answers", source, "openapi.yaml lists", toSet(published))
	if !slices.IsSorted(published) {
		t.Error("openapi.yaml: keep ErrorCode sorted")
	}

	ts, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "errors.ts"))
	if err != nil {
		t.Fatal(err)
	}
	worded := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z0-9_]+): \(t`).FindAllStringSubmatch(string(ts), -1) {
		worded[m[1]] = true
	}
	specific := maps.Clone(source)
	delete(specific, internalCode)
	for _, c := range statusCodes {
		// method_not_allowed has words; the other generic codes say nothing
		// beyond the server's message.
		if !worded[c] {
			delete(specific, c)
		}
	}
	compareCodes(t, "the server answers", specific, "web/src/errors.ts has words for", worded)
}

func toSet(in []string) map[string]bool {
	out := map[string]bool{}
	for _, s := range in {
		out[s] = true
	}
	return out
}

func compareCodes(t *testing.T, a string, as map[string]bool, b string, bs map[string]bool) {
	t.Helper()
	for _, c := range slices.Sorted(maps.Keys(as)) {
		if !bs[c] {
			t.Errorf("%s %q, but not what %s", a, c, b)
		}
	}
	for _, c := range slices.Sorted(maps.Keys(bs)) {
		if !as[c] {
			t.Errorf("%s %q, but not what %s", b, c, a)
		}
	}
}
