package models

import (
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"

	"github.com/lolozini/quetzal/internal/apierr"
)

// Limits on the regular expressions a template brings: those of its variables'
// rules, matched against every value given to them, and of its done lines,
// matched against a starting game's output. The largest of the eggs in use are
// a few hundred characters long. A short expression can stand for a huge one
// ("(a{1000}){1000}"), so its size is bounded as well.
const (
	MaxPatternLen  = 2048 // characters of one expression, in bytes
	MaxPatternSize = 5000 // its length and the instructions it compiles to, about
	// MaxPatternValue is the longest value matched against a rule's expression.
	MaxPatternValue = 32 << 10
	// MaxDoneLines and MaxDoneSize bound a template's done lines, all together.
	MaxDoneLines = 100
	MaxDoneSize  = 4 * MaxPatternSize
	// MaxRuleSize bounds the expressions of one variable's rules together, and
	// MaxRulesSize those of all the variables of a template.
	MaxRuleSize  = 4 * MaxPatternSize
	MaxRulesSize = 40 * MaxPatternSize
)

// patternClass is what one Unicode class counts for in an expression's size.
const patternClass = 500

var (
	ignoresCase = regexp.MustCompile(`\(\?[a-zA-Z]*i`)
	beyondASCII = regexp.MustCompile(`[^\x00-\x7f]|\\x`)
)

// ErrPatternTooLarge is CompilePattern's answer to an expression over the limits.
var ErrPatternTooLarge = fmt.Errorf("the expression is too large (at most %d bytes, and %d steps once its repetitions are written out)", MaxPatternLen, MaxPatternSize)

// CompilePattern compiles a template's regular expression, unless it is over
// the limits, which is known before anything of its size is allocated. It
// returns its size as well.
func CompilePattern(expr string) (*regexp.Regexp, int, error) {
	if len(expr) > MaxPatternLen {
		return nil, 0, ErrPatternTooLarge
	}
	// Reading it costs too, a class such as \p{L} above all: it stands for
	// hundreds of ranges, which are merged before patternSize sees them.
	// So does a range beyond ASCII when case is ignored: it is gone through
	// letter by letter.
	size := len(expr) + patternClass*(strings.Count(expr, `\p`)+strings.Count(expr, `\P`))
	if ignoresCase.MatchString(expr) && beyondASCII.MatchString(expr) {
		size += patternClass * strings.Count(expr, "-")
	}
	if size > MaxPatternSize {
		return nil, 0, ErrPatternTooLarge
	}
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return nil, 0, err
	}
	size += patternSize(tree)
	if size > MaxPatternSize {
		return nil, 0, ErrPatternTooLarge
	}
	re, err := regexp.Compile(expr)
	return re, size, err
}

// patternSize estimates how many instructions an expression compiles to, up to
// a little over MaxPatternSize.
func patternSize(re *syntax.Regexp) int {
	n := 0
	for _, sub := range re.Sub {
		n = min(n+patternSize(sub), MaxPatternSize+1)
	}
	switch re.Op {
	case syntax.OpLiteral:
		n = len(re.Rune)
	case syntax.OpConcat:
	case syntax.OpAlternate:
		n += len(re.Sub)
	case syntax.OpRepeat: // each optional repetition is one more; Max is -1 without an upper bound
		n = n*max(re.Max, re.Min+1) + max(re.Max-re.Min, 1)
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpCapture:
		n += 2
	default:
		n = 1
	}
	return min(n, MaxPatternSize+1)
}

// CheckPatterns refuses a template whose regular expressions are over the
// limits. One that cannot be read is not refused: eggs hold some that only PHP
// reads, and a check that cannot be made is not made.
func (t *Template) CheckPatterns() error {
	all := 0
	for _, v := range t.Variables {
		size := 0
		for _, rule := range splitRules(v.Rules) {
			pat, ok := patternOf(rule)
			if !ok {
				continue
			}
			_, n, err := phpRegexp(pat)
			n += 1 + len(pat) // one that cannot be read counts too: there may be many
			size, all = size+n, all+n
			if errors.Is(err, ErrPatternTooLarge) || size > MaxRuleSize || all > MaxRulesSize {
				return apierr.Newf("template_pattern_too_large", apierr.Params{"where": v.EnvVariable},
					"the rules of variable %s: %v", v.EnvVariable, ErrPatternTooLarge)
			}
		}
	}
	lines, size := t.DoneLines(), 0
	tooMany := apierr.Newf("template_done_too_many", apierr.Params{"max": MaxDoneLines},
		"too many done lines, or too large together (at most %d)", MaxDoneLines)
	if len(lines) > MaxDoneLines {
		return tooMany
	}
	for i, l := range lines {
		if expr, ok := DonePattern(l); ok {
			_, n, err := CompilePattern(expr)
			if errors.Is(err, ErrPatternTooLarge) {
				return apierr.Newf("template_pattern_too_large", apierr.Params{"where": fmt.Sprintf("done %d", i+1)}, "done line %d: %v", i+1, err)
			}
			if size += n; size > MaxDoneSize {
				return tooMany
			}
		}
	}
	return nil
}
