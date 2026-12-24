// Package images names the images Quetzal runs beside its own, each pinned by
// digest: a tag its publisher moves, or that someone else came to push, does
// not change what runs next to the servers' files and databases.
package images

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed Dockerfile
var list string

var (
	// Restic backs up and restores, unless the backup target names another.
	Restic = named(list, "restic")
	// MariaDB is reconciler.DefaultMariaDBImage at the digest this release was
	// made with.
	MariaDB = named(list, "mariadb")
)

// named returns the image of the "FROM <image> AS <name>" line of list.
func named(list, name string) string {
	for line := range strings.Lines(list) {
		if f := strings.Fields(line); len(f) == 4 && f[0] == "FROM" && f[2] == "AS" && f[3] == name {
			return f[1]
		}
	}
	panic(fmt.Sprintf("images: no line for %q in the Dockerfile", name))
}

// Tag returns an image reference without its digest.
func Tag(ref string) string {
	tag, _, _ := strings.Cut(ref, "@")
	return tag
}
