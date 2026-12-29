package fileops

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What is left of a piece whose sender was cut off, and that comes while the
// next piece is written or after it, changes nothing of the file.
func TestALatePieceLandsWhereItBelongs(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "part")
	in, late := io.Pipe()
	done := make(chan int)
	go func() { done <- Run([]string{root, "upload-append", dst, "0"}, in, io.Discard, io.Discard) }()
	if _, err := late.Write([]byte("ab")); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if b, _ := os.ReadFile(dst); string(b) == "ab" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the first bytes were never written")
		}
	}
	if out, code := runOperation(t, root, "upload-append", strings.NewReader("cdef"), dst, "2"); code != 0 || out != "6" {
		t.Fatalf("next piece = %q, %d", out, code)
	}
	_, _ = io.Copy(late, strings.NewReader("cd"))
	late.Close()
	<-done
	if b, _ := os.ReadFile(dst); string(b) != "abcdef" {
		t.Errorf("the file holds %q, want %q", b, "abcdef")
	}
}
