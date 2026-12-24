package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// silence makes the harness's database refuse its reads while the returned
// switch is on, as one that is restarting does.
func (h *uploadHarness) silence(t *testing.T) *atomic.Bool {
	t.Helper()
	var silent atomic.Bool
	if err := h.st.DB().Callback().Query().Before("gorm:query").Register("test:silence", func(tx *gorm.DB) {
		if silent.Load() {
			_ = tx.AddError(errors.New("connection refused"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	return &silent
}

// An upload whose last byte comes while the database is silent waits for it, as
// one still under way does: it is neither lost nor put in place unchecked.
func TestAnUploadEndingUnderASilentDatabaseWaitsForIt(t *testing.T) {
	for name, tc := range map[string]struct {
		patience time.Duration
		status   int
		code     string
	}{
		"back in time": {time.Minute, http.StatusNoContent, ""},
		"silent":       {150 * time.Millisecond, http.StatusServiceUnavailable, "file_access_unchecked"},
	} {
		t.Run(name, func(t *testing.T) {
			watchOften(t)
			was := fileWatchPatience
			fileWatchPatience = tc.patience
			t.Cleanup(func() { fileWatchPatience = was })
			h, c := newUploadHarness(t)
			silent := h.silence(t)
			streaming := make(chan struct{}, 1)
			exec := h.s.execHook
			h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
				if in != nil {
					select {
					case streaming <- struct{}{}:
					default:
					}
				}
				return exec(ctx, cs, cfg, ns, pod, cmd, in, out)
			}
			code, out := sendHeld(t, c, streaming, http.MethodPut, h.files("/content?path=f.txt"), []byte("whole"), -1, func() {
				silent.Store(true)
				time.AfterFunc(600*time.Millisecond, func() { silent.Store(false) })
			})
			got, _ := out["code"].(string)
			if code != tc.status || got != tc.code {
				t.Errorf("answer = %d %v, want %d %q", code, out, tc.status, tc.code)
			}
			b, err := os.ReadFile(filepath.Join(h.data, "f.txt"))
			if tc.status == http.StatusNoContent && string(b) != "whole" {
				t.Errorf("f.txt = %q, %v", b, err)
			}
			if tc.status != http.StatusNoContent && err == nil {
				t.Errorf("f.txt was put in place unchecked: %q", b)
			}
		})
	}
}
