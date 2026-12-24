package reconciler

import (
	"regexp"

	"github.com/lolozini/quetzal/internal/models"
)

var (
	// shellVarRe is a variable in a command, $NAME or ${NAME...}.
	shellVarRe = regexp.MustCompile(`\$\{?[!#]?([A-Za-z_][A-Za-z0-9_]*)`)
	// notPlainRe is what makes quoting hard to follow, or has a value read as
	// shell again: another shell, a substitution, arithmetic, single quotes,
	// comments, escapes, here-documents, loops.
	notPlainRe = regexp.MustCompile("(?i)\\b(eval|for|while|read|set|declare|local|let|xargs)\\b|\\s-e\\s|(^|\\s)\\.\\s|\\bsource\\b|\\btrap\\b|\\benv\\b|sh\\b|\\s-[a-z]*c\\b|[`'\\\\#]|\\$[('\"]|\\$\\{[^}]*[^}A-Za-z0-9_]|\\(\\(|\\[|<<")
	// assignRe is the start of a word that sets a shell variable, up to where the
	// text it is matched against ends: what goes in comes out again unquoted.
	assignRe = regexp.MustCompile(`(^|[\s;&|(])"?[A-Za-z_][A-Za-z0-9_]*\+?=("[^"]*"|[^\s;&|"])*("[^"]*)?$`)
)

// SplitVariables returns the variables a server's startup command does not hold
// for certain to one argument each: the shell that runs it cuts an unquoted
// value into words, options included. In a command of plain words and double
// quotes, they are those outside the quotes; in any other, all of them.
func SplitVariables(s *models.Server, t *models.Template) map[string]bool {
	return splitVariables(startupShell(serverStartup(s, t)))
}

func splitVariables(cmd string) map[string]bool {
	out := map[string]bool{}
	plain := !notPlainRe.MatchString(cmd)
	quoted, at := false, 0
	for _, m := range shellVarRe.FindAllStringSubmatchIndex(cmd, -1) {
		for ; at < m[0]; at++ {
			if cmd[at] == '"' {
				quoted = !quoted
			}
		}
		if !plain || !quoted || assignRe.MatchString(cmd[:m[0]]) {
			out[cmd[m[2]:m[3]]] = true
		}
	}
	return out
}
