package fileops

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func TestFramedOutput(t *testing.T) {
	root := t.TempDir()
	want := bytes.Repeat([]byte("0123456789abcdef"), 200_000) // more than one frame
	if err := os.WriteFile(filepath.Join(root, "big"), want, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(name string) ([]byte, int) {
		var out bytes.Buffer
		code := Run([]string{root, "read", filepath.Join(root, name), Framed}, nil, &out, io.Discard)
		return out.Bytes(), code
	}
	undo := func(sent []byte, one bool) (got []byte, ends int, err error) {
		var out bytes.Buffer
		u := &Unframer{W: &out, End: func() { ends++ }}
		var r io.Reader = bytes.NewReader(sent)
		if one {
			r = iotest.OneByteReader(r)
		}
		if _, err := io.Copy(struct{ io.Writer }{u}, struct{ io.Reader }{r}); err != nil {
			return nil, ends, err
		}
		return out.Bytes(), ends, u.Err()
	}

	sent, code := run("big")
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	for _, one := range []bool{false, true} {
		if got, ends, err := undo(sent, one); err != nil || ends != 1 || !bytes.Equal(got, want) {
			t.Errorf("byte by byte %v: %d bytes, %d ends, %v", one, len(got), ends, err)
		}
	}
	// Wherever it is cut, between two frames included.
	for _, n := range []int{0, 3, 4, 5, 4 + 32<<10, len(sent) / 2, len(sent) - 4, len(sent) - 1} {
		if _, ends, err := undo(sent[:n], false); err == nil || ends != 0 {
			t.Errorf("cut at %d of %d: %d ends, %v", n, len(sent), ends, err)
		}
	}
	if _, _, err := undo(append(bytes.Clone(sent), 'x'), false); err == nil {
		t.Error("takes what follows the last frame")
	}
	if _, _, err := undo([]byte("plain text"), false); err == nil {
		t.Error("takes an output without frames")
	}

	sent, code = run("empty")
	if got, ends, err := undo(sent, false); code != 0 || err != nil || ends != 1 || len(got) != 0 {
		t.Errorf("empty file: exit %d, %q, %d ends, %v", code, got, ends, err)
	}
	// A failure ends the output too: the reader lets go of the command.
	sent, code = run("missing")
	if _, ends, err := undo(sent, false); code != 6 || err == nil || ends != 1 {
		t.Errorf("missing file: exit %d, %d ends, %v", code, ends, err)
	}
}
