package fileops

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// A volume without a rename that replaces nothing still renames to a free name,
// and still replaces nothing.
func TestRenameOnAVolumeThatKnowsOnlyThePlainOne(t *testing.T) {
	was := renameat2
	t.Cleanup(func() { renameat2 = was })
	root := t.TempDir()
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	holds := func(name, want string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", name, b, err, want)
		}
	}
	for _, refusal := range []error{unix.EINVAL, unix.ENOSYS, unix.EOPNOTSUPP} {
		// The name is taken only once it was looked at.
		taken := false
		renameat2 = func(int, string, int, string, uint) error {
			if taken {
				put("taken", "theirs")
			}
			return refusal
		}
		put("a", "mine")
		if err := RenameNew(r, "a", "b"); err != nil {
			t.Fatalf("%v: to a free name: %v", refusal, err)
		}
		holds("b", "mine")
		if _, err := os.Lstat(filepath.Join(root, "a")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%v: the old name is still there: %v", refusal, err)
		}
		if err := os.MkdirAll(filepath.Join(root, "dir", "in"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := RenameNew(r, "dir", "moved"); err != nil {
			t.Errorf("%v: a directory: %v", refusal, err)
		}
		taken = true
		if err := RenameNew(r, "b", "taken"); err == nil {
			t.Errorf("%v: a name taken meanwhile was replaced", refusal)
		}
		holds("taken", "theirs")
		holds("b", "mine")
		for _, name := range []string{"b", "taken", "moved"} {
			_ = os.RemoveAll(filepath.Join(root, name))
		}
	}
}

// Whatever the volume answers when the old name goes, the file keeps a name.
func TestRenameByLinkNeverLosesTheFile(t *testing.T) {
	was, unlink := renameat2, unlinkat
	t.Cleanup(func() { renameat2, unlinkat = was, unlink })
	renameat2 = func(int, string, int, string, uint) error { return unix.EINVAL }
	for name, tc := range map[string]struct {
		gone   bool // the old name went, whatever the answer
		answer error
		fails  bool
		left   string
	}{
		"gone, answered as not found":   {true, unix.ENOENT, false, "b"},
		"gone, answered as an error":    {true, unix.EIO, true, "b"},
		"still there, refused":          {false, unix.EACCES, true, "a"},
		"still there, an unclear error": {false, unix.EIO, true, "a b"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			r, err := os.OpenRoot(root)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if err := os.WriteFile(filepath.Join(root, "a"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			unlinkat = func(dir int, entry string, flags int) error {
				if entry != "a" {
					return unlink(dir, entry, flags)
				}
				if tc.gone {
					if err := unlink(dir, entry, flags); err != nil {
						t.Error(err)
					}
				}
				return tc.answer
			}
			if err := RenameNew(r, "a", "b"); (err != nil) != tc.fails {
				t.Errorf("err = %v, want one: %v", err, tc.fails)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			var left []string
			for _, e := range entries {
				left = append(left, e.Name())
			}
			if got := strings.Join(left, " "); got != tc.left {
				t.Errorf("left: %q, want %q", got, tc.left)
			}
		})
	}
}
