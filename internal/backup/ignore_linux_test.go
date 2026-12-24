package backup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/lolozini/quetzal/internal/fileops"
)

// The file helper of the data manager's image, run by TestReadingAnIgnoreFile
// in a process of its own.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "fileop" {
		os.Exit(fileops.Run(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// An ignore file is read when it is a file, and anything else in its place ends
// the read at once: a pipe is not waited on.
func TestReadingAnIgnoreFile(t *testing.T) {
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(readIgnoreScript, "/quetzal-bin/sftp", helper)
	// The file can be replaced between a check and the read: what the script
	// checks beforehand is left out, for the read alone to answer.
	_, read, ok := strings.Cut(script, "\n")
	if !ok {
		t.Fatal("the script has no read of its own")
	}
	for _, c := range []struct {
		name, script string
		put          func(path string) error
		code         int
		out          string
	}{
		{"a file", script, func(p string) error { return os.WriteFile(p, []byte("*.log\n"), 0600) }, 0, "*.log\n"},
		{"no file", script, func(string) error { return nil }, 6, ""},
		{"a link", script, func(p string) error { return os.Symlink("other", p) }, 4, ""},
		{"a directory", script, func(p string) error { return os.Mkdir(p, 0700) }, 4, ""},
		{"a pipe", script, func(p string) error { return syscall.Mkfifo(p, 0600) }, 4, ""},
		{"a pipe put there late", read, func(p string) error { return syscall.Mkfifo(p, 0600) }, 4, ""},
		{"a link out put there late", read, func(p string) error { return os.Symlink("/etc/passwd", p) }, 4, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := c.put(filepath.Join(dir, IgnoreFile)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), ignoreReadTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", c.script, "sh", dir, IgnoreFile)
			out, _ := cmd.Output()
			if ctx.Err() != nil {
				t.Fatal("the read was still waiting")
			}
			if got := cmd.ProcessState.ExitCode(); got != c.code || string(out) != c.out {
				t.Errorf("exit %d, output %q; want %d, %q", got, out, c.code, c.out)
			}
		})
	}
}
