package fileops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file written over keeps its permissions.
func TestAWriteKeepsTheMode(t *testing.T) {
	for _, op := range []string{"write", "upload-finish-file"} {
		for _, mode := range []os.FileMode{0o755, 0o600} {
			root := t.TempDir()
			name := filepath.Join(root, "start.sh")
			if err := os.WriteFile(name, []byte("old"), mode); err != nil {
				t.Fatal(err)
			}
			args := []string{name, "3"}
			if op != "write" {
				part := filepath.Join(root, "part")
				_ = os.WriteFile(part, []byte("new"), 0o644)
				args = []string{part, name, "3"}
			}
			if out, code := runOperation(t, root, op, strings.NewReader("new"), args...); code != 0 {
				t.Fatal(out, code)
			}
			fi, _ := os.Stat(name)
			if fi.Mode().Perm() != mode {
				t.Errorf("%s: mode %v became %v", op, mode, fi.Mode().Perm())
			}
		}
	}
}
