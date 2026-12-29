package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// An archive whose unpacking never reached the pod is kept, to be finished.
func TestAnUnreachablePodKeepsTheArchive(t *testing.T) {
	h, c := newUploadHarness(t)
	archive := makeTarGz(t, "level.dat", "a world")
	_, id := startUpload(t, c, h, map[string]any{"path": "world", "size": len(archive), "kind": "archive", "format": "tar"})
	if code, _ := piece(t, c, h, id, 0, archive); code != http.StatusOK {
		t.Fatalf("piece = %d", code)
	}
	down := true
	h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
		if down && cmd[3] == "upload-finish-archive" {
			down = false
			return errors.New("dial tcp: connection refused")
		}
		return h.run(ctx, cs, cfg, ns, pod, cmd, in, out)
	}
	code, _ := send(t, c, http.MethodPost, h.url+"/"+id+"/complete", nil, "")
	t.Logf("first finish = %d", code)
	left, _ := filepath.Glob(filepath.Join(h.data, "world", ".quetzal-upload-*"))
	_, getErr := h.st.GetUpload(id, h.srv.ID, h.srv.OwnerID)
	if len(left) == 1 && getErr != nil {
		t.Errorf("the archive is still on the volume and the panel has forgotten it: %v", getErr)
	}
	if code, out := send(t, c, http.MethodPost, h.url+"/"+id+"/complete", nil, ""); code != http.StatusNoContent {
		t.Errorf("finishing again = %d %v, want 204", code, out)
	}
}
