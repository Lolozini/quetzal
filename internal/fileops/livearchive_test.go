package fileops

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

type onFirstWrite struct {
	bytes.Buffer
	f func()
}

func (w *onFirstWrite) Write(p []byte) (int, error) {
	if w.f != nil && w.Len() > 200<<10 {
		w.f()
		w.f = nil
	}
	return w.Buffer.Write(p)
}

// The files of a running server come and go: the archive holds those there are.
func TestAnArchiveOfALiveFolder(t *testing.T) {
	// The change comes once 200 KiB of the first file have gone out.
	for name, change := range map[string]func(string) error{
		"removed":   os.Remove,
		"truncated": func(p string) error { return os.Truncate(p, 0) },
		"untouched": func(string) error { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			data := make([]byte, 1<<20)
			rand.New(rand.NewSource(1)).Read(data)
			for _, n := range []string{"a", "b"} {
				if err := os.WriteFile(filepath.Join(root, n), data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var errs bytes.Buffer
			out := &onFirstWrite{f: func() {
				// Whichever is being read, both change: one is under way, one to come.
				_ = change(filepath.Join(root, "a"))
				_ = change(filepath.Join(root, "b"))
			}}
			if code := Run([]string{root, "archive", root}, nil, out, &errs); code != 0 {
				t.Errorf("code %d after %d bytes: %s", code, out.Len(), errs.String())
			}
		})
	}
}
