package fileops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file is only created where nothing is, and whole.
func TestCreateReplacesNothing(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "server.properties")
	if _, code := runOperation(t, root, "create", strings.NewReader("ne"), name, "3"); code != 1 {
		t.Errorf("a cut body: code %d, want 1", code)
	}
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		t.Errorf("a cut body left a file: %v", err)
	}
	if _, code := runOperation(t, root, "create", strings.NewReader("new"), name, "3"); code != 0 {
		t.Fatalf("create: code %d", code)
	}
	if err := os.Mkdir(filepath.Join(root, "world"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, taken := range []string{"server.properties", "world", "link"} {
		if _, code := runOperation(t, root, "create", strings.NewReader(""), filepath.Join(root, taken), "0"); code != 8 {
			t.Errorf("%s: code %d, want 8", taken, code)
		}
	}
	if b, _ := os.ReadFile(name); string(b) != "new" {
		t.Errorf("the file holds %q, want what it was created with", b)
	}
}
