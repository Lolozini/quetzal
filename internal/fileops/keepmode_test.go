package fileops

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

// A volume that refuses to change permissions still takes a file over another.
func TestReplacingAFileWhereItsModeCannotBeSet(t *testing.T) {
	was := chmod
	t.Cleanup(func() { chmod = was })
	for _, refusal := range []error{syscall.EPERM, syscall.EOPNOTSUPP} {
		chmod = func(f *os.File, _ os.FileMode) error {
			return &os.PathError{Op: "chmod", Path: f.Name(), Err: refusal}
		}
		root := t.TempDir()
		name := filepath.Join(root, "start.sh")
		if err := os.WriteFile(name, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, code := runOperation(t, root, "write", strings.NewReader("new"), name, "3"); code != 0 {
			t.Fatalf("%v: %q, %d", refusal, out, code)
		}
		if b, _ := os.ReadFile(name); string(b) != "new" {
			t.Errorf("%v: the file holds %q", refusal, b)
		}
	}
}
