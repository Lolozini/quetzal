package api

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/models"
)

// holdOps makes the pod commands named hang until release, and signals each.
func (h *uploadHarness) holdOps(t *testing.T, ops ...string) (started <-chan struct{}, release func()) {
	t.Helper()
	began, gate := make(chan struct{}, 256), make(chan struct{})
	h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
		for _, op := range ops {
			if cmd[3] == op {
				began <- struct{}{}
				select {
				case <-gate:
				case <-ctx.Done():
				}
				return ctx.Err()
			}
		}
		return h.run(ctx, cs, cfg, ns, pod, cmd, in, out)
	}
	return began, func() { close(gate) }
}

// An account's file requests are bounded, whatever they do, and those of
// another are not counted with them.
func TestFileRequestsAreBoundedByAccount(t *testing.T) {
	h, alice := newUploadHarness(t)
	bob := uploadUser(t, h.st, "bob")
	if err := h.st.GrantAccess(h.srv.ID, bob.ID, []string{models.PermView, models.PermFiles}); err != nil {
		t.Fatal(err)
	}
	bc := uploadLogin(t, h.ts.URL, "bob")
	mkfile(t, filepath.Join(h.data, "f"), "x")
	started, release := h.holdOps(t, "read")
	ended := make(chan struct{})
	for range maxFileRequests {
		go func() {
			defer func() { ended <- struct{}{} }()
			if r, err := alice.Get(h.files("/content?path=f")); err == nil {
				r.Body.Close()
			}
		}()
	}
	for range maxFileRequests {
		<-started
	}
	code, out := send(t, alice, http.MethodGet, h.files("?path="), nil, "")
	if code != http.StatusTooManyRequests || out["code"] != "file_requests_too_many" || out["params"].(map[string]any)["max"] != float64(maxFileRequests) {
		t.Errorf("one more = %d %v, want 429 file_requests_too_many with its limit", code, out)
	}
	if code, out := send(t, bc, http.MethodPost, h.files("/mkdir?path=d"), nil, ""); code != http.StatusNoContent {
		t.Errorf("bob's = %d %v", code, out)
	}
	release()
	for range maxFileRequests {
		<-ended
	}
	if code, out := send(t, alice, http.MethodPost, h.files("/mkdir?path=e"), nil, ""); code != http.StatusNoContent {
		t.Errorf("once they ended = %d %v", code, out)
	}
}

// So are the jobs that take a server's processor, and one account does not have
// them all.
func TestFileJobsAreBounded(t *testing.T) {
	h, alice := newUploadHarness(t)
	mkfile(t, filepath.Join(h.data, "f"), "x")
	mkfile(t, filepath.Join(h.data, "a.zip"), "x")
	client := map[string]*http.Client{"alice": alice}
	for _, name := range []string{"bob", "carol"} {
		if err := h.st.GrantAccess(h.srv.ID, uploadUser(t, h.st, name).ID, []string{models.PermView, models.PermFiles}); err != nil {
			t.Fatal(err)
		}
		client[name] = uploadLogin(t, h.ts.URL, name)
	}
	started, release := h.holdOps(t, "compress", "copy", "decompress", "archive", "upload-append")
	defer release()
	jobs := []struct{ method, path, body string }{
		{http.MethodPost, "/compress", `{"root":"","files":["f"]}`},
		{http.MethodPost, "/copy", `{"path":"f"}`},
		{http.MethodPost, "/decompress", `{"path":"a.zip"}`},
		{http.MethodGet, "/archive?path=f", ""},
		{http.MethodPost, "/extract?path=x&format=tar", "x"},
	}
	begin := func(name string, i int) {
		j := jobs[i%len(jobs)]
		go func() {
			req, _ := http.NewRequest(j.method, h.files(j.path), strings.NewReader(j.body))
			if r, err := client[name].Do(req); err == nil {
				r.Body.Close()
			}
		}()
		<-started
	}
	refused := func(who string) {
		t.Helper()
		for _, j := range jobs {
			if code, out := send(t, client[who], j.method, h.files(j.path), []byte(j.body), ""); code != http.StatusTooManyRequests || out["code"] != "file_jobs_too_many" {
				t.Errorf("%s, %s = %d %v, want 429 file_jobs_too_many", who, j.path, code, out)
			}
		}
	}
	for i := range maxFileJobsEach {
		begin("alice", i)
	}
	refused("alice")
	for i := range maxFileJobs - maxFileJobsEach {
		begin("bob", i+3)
	}
	refused("carol")
	// What is not a job goes on.
	if code, out := send(t, alice, http.MethodPost, h.files("/mkdir?path=d"), nil, ""); code != http.StatusNoContent {
		t.Errorf("mkdir = %d %v", code, out)
	}
}

func TestHeadReadsNoFile(t *testing.T) {
	h, c := newUploadHarness(t)
	ran := false
	h.s.execHook = func(context.Context, kubernetes.Interface, *rest.Config, string, string, []string, io.Reader, io.Writer) error {
		ran = true
		return nil
	}
	for _, path := range []string{"/content?path=f", "/archive?path=f"} {
		r, err := c.Head(h.files(path))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed || r.Header.Get("Allow") != "GET" {
			t.Errorf("HEAD %s = %d, Allow %q", path, r.StatusCode, r.Header.Get("Allow"))
		}
	}
	if ran {
		t.Error("a HEAD request ran a command in the pod")
	}
}

// Small writes are held in memory within a budget; past it they still land, as
// they come.
func TestHeldWritesStayWithinTheirBudget(t *testing.T) {
	h, c := newUploadHarness(t)
	write := func() {
		t.Helper()
		if code, out := send(t, c, http.MethodPut, h.files("/content?path=f"), []byte("12345678"), ""); code != http.StatusNoContent {
			t.Fatalf("write = %d %v", code, out)
		}
		if b, _ := os.ReadFile(filepath.Join(h.data, "f")); string(b) != "12345678" {
			t.Fatalf("f = %q", b)
		}
	}
	tries := 0
	h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
		tries++
		if tries == 1 {
			return io.ErrClosedPipe // the first exec into a fresh container can fail
		}
		return h.run(ctx, cs, cfg, ns, pod, cmd, in, out)
	}
	write() // held, so tried again
	if tries != 2 {
		t.Errorf("a held write ran %d times, want 2", tries)
	}
	if !h.s.work.writeBuffer.take(struct{}{}, writeBufferTotal-4, writeBufferTotal) {
		t.Fatal("the write did not give its room back")
	}
	tries = 0
	if code, _ := send(t, c, http.MethodPut, h.files("/content?path=f"), []byte("12345678"), ""); code != http.StatusBadGateway || tries != 1 {
		t.Errorf("without room = %d after %d tries, want one try", code, tries)
	}
	write()
}
