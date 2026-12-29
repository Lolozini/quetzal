package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// create=1 writes a new file and refuses to replace one.
func TestCreatingAFileReplacesNone(t *testing.T) {
	h, c := newUploadHarness(t)
	name := filepath.Join(h.data, "server.properties")
	create := func(body string) (int, any) {
		t.Helper()
		code, out := send(t, c, http.MethodPut, h.files("/content?create=1&path=server.properties"), []byte(body), "")
		return code, out["code"]
	}
	if code, why := create("motd=hi"); code != http.StatusNoContent {
		t.Fatalf("create = %d %v", code, why)
	}
	if code, why := create(""); code != http.StatusConflict || why != "file_exists" {
		t.Errorf("creating it again = %d %v, want 409 file_exists", code, why)
	}
	if b, _ := os.ReadFile(name); string(b) != "motd=hi" {
		t.Errorf("the file holds %q", b)
	}

	// Without its length, nothing tells a whole file from the start of one.
	req, _ := http.NewRequest(http.MethodPut, h.files("/content?create=1&path=other"), io.MultiReader(bytes.NewReader([]byte("x"))))
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusLengthRequired {
		t.Errorf("no length = %d, want 411", r.StatusCode)
	}
}

// A first attempt whose answer was lost may have made the file: a second one
// would say that it is in the way. One the helper refused left nothing.
func TestCreatingAFileIsTriedAgainOnlyWhenNothingWasLeft(t *testing.T) {
	h, c := newUploadHarness(t)
	for name, tc := range map[string]struct {
		lost        bool
		code, tries int
	}{"lost answer": {true, http.StatusBadGateway, 1}, "lost body": {false, http.StatusNoContent, 2}} {
		tries := 0
		h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
			tries++
			if tries == 1 && tc.lost {
				_ = h.run(ctx, cs, cfg, ns, pod, cmd, in, out)
				return io.ErrClosedPipe
			}
			if tries == 1 {
				in = bytes.NewReader(nil)
			}
			return h.run(ctx, cs, cfg, ns, pod, cmd, in, out)
		}
		path := map[bool]string{true: "a", false: "b"}[tc.lost]
		if code, out := send(t, c, http.MethodPut, h.files("/content?create=1&path="+path), []byte("whole"), ""); code != tc.code || tries != tc.tries {
			t.Errorf("%s: %d %v after %d tries, want %d after %d", name, code, out, tries, tc.code, tc.tries)
		}
		if b, _ := os.ReadFile(filepath.Join(h.data, path)); string(b) != "whole" {
			t.Errorf("%s: the file holds %q", name, b)
		}
	}
}
