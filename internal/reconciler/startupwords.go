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
	// assignRe is a shell variable being set, however it is quoted.
	assignRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)["]?\+?=`)
	// inAssignRe is the text before what goes into one, its quote open or not.
	inAssignRe = regexp.MustCompile(`(^|[\s;&|(])("[A-Za-z_][A-Za-z0-9_]*\+?=[^"]*|"?[A-Za-z_][A-Za-z0-9_]*"?\+?=("[^"]*"|[^\s;&|"])*("[^"]*)?)$`)
	// searchPaths are set from themselves by many startups, to add a directory,
	// and are not a way to pass a value on.
	searchPaths = map[string]bool{"PATH": true, "LD_LIBRARY_PATH": true, "LD_PRELOAD": true, "templdpath": true}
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
	set := map[string]bool{}
	for _, m := range assignRe.FindAllStringSubmatch(cmd, -1) {
		set[m[1]] = !searchPaths[m[1]]
	}
	used := shellVarRe.FindAllStringSubmatchIndex(cmd, -1)
	for _, m := range used {
		if set[cmd[m[2]:m[3]]] {
			plain = false // what went into it comes out somewhere else
		}
	}
	quoted, at := false, 0
	for _, m := range used {
		for ; at < m[0]; at++ {
			if cmd[at] == '"' {
				quoted = !quoted
			}
		}
		name := cmd[m[2]:m[3]]
		if !plain || !quoted || (!searchPaths[name] && inAssignRe.MatchString(cmd[:m[0]])) {
			out[name] = true
		}
	}
	return out
}
