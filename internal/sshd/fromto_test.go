package sshd

import (
	"strconv"
	"strings"
	"testing"
)

// The two paths of a rename read back from the log as they were, whatever the
// names hold.
func TestFromToTellsThePathsApart(t *testing.T) {
	names := []string{"/a", "/a -> /b", "/x ->", "-> /y", `/q"uo"te`, `"/a" -> /z`, "/new\nline", "/a -> /b -> /c"}
	seen := map[string][2]string{}
	read := func(s string) (string, string) {
		q, err := strconv.QuotedPrefix(s)
		if err != nil {
			name, rest, _ := strings.Cut(s, " -> ")
			return name, rest
		}
		name, _ := strconv.Unquote(q)
		return name, strings.TrimPrefix(s[len(q):], " -> ")
	}
	for _, from := range names {
		for _, to := range names {
			line := fromTo(from, to)
			if other, ok := seen[line]; ok {
				t.Errorf("%q and %q are written alike: %s", other, [2]string{from, to}, line)
			}
			seen[line] = [2]string{from, to}
			gotFrom, rest := read(line)
			gotTo, left := read(rest)
			if gotFrom != from || gotTo != to || left != "" {
				t.Errorf("%s reads back as %q and %q, want %q and %q", line, gotFrom, gotTo, from, to)
			}
		}
	}
	if got := fromTo("/a.txt", "/b.txt"); got != "/a.txt -> /b.txt" {
		t.Errorf("an ordinary rename reads %q", got)
	}
}
