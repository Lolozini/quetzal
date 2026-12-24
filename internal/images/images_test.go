package images

import (
	"regexp"
	"testing"
)

func TestImagesArePinned(t *testing.T) {
	pinned := regexp.MustCompile(`^[a-z0-9/]+:[0-9.]+@sha256:[0-9a-f]{64}$`)
	for _, ref := range []string{Restic, MariaDB} {
		if !pinned.MatchString(ref) {
			t.Errorf("%q is not a tag with its digest", ref)
		}
	}
	if got := Tag("mariadb:12.3@sha256:ab"); got != "mariadb:12.3" {
		t.Errorf("Tag = %q", got)
	}
}
