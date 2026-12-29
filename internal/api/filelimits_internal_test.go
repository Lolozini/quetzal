package api

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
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
	if code != http.StatusTooManyRequests || out["code"] != "file_request_limit_reached" || out["params"].(map[string]any)["max"] != float64(maxFileRequests) {
		t.Errorf("one more = %d %v, want 429 file_request_limit_reached with its limit", code, out)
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
			if code, out := send(t, client[who], j.method, h.files(j.path), []byte(j.body), ""); code != http.StatusTooManyRequests || out["code"] != "file_job_limit_reached" {
				t.Errorf("%s, %s = %d %v, want 429 file_job_limit_reached", who, j.path, code, out)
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
	// Without room, for the account or for all, it gets a single try.
	for name, of := range map[string]struct {
		key  uint
		most int64
	}{"the account's": {h.srv.OwnerID, writeBufferEach}, "everybody's": {0, writeBufferTotal}} {
		if !h.s.work.writeBuffer.take(of.key, of.most-4, of.most) {
			t.Fatalf("%s: a write did not give its room back", name)
		}
		tries = 0
		if code, _ := send(t, c, http.MethodPut, h.files("/content?path=f"), []byte("12345678"), ""); code != http.StatusBadGateway || tries != 1 {
			t.Errorf("%s room taken = %d after %d tries, want one try", name, code, tries)
		}
		write()
		h.s.work.writeBuffer.give(of.key, of.most-4)
	}
}

// A job goes on in the pod when its client leaves: it keeps its place, and is
// recorded, until it ends.
func TestAJobOutlivesItsClient(t *testing.T) {
	watchOften(t)
	h, c := newUploadHarness(t)
	mkfile(t, filepath.Join(h.data, "f"), "x")
	began, gate := make(chan struct{}, 8), make(chan struct{})
	h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
		began <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return h.run(ctx, cs, cfg, ns, pod, cmd, in, out)
	}
	for range maxFileJobsEach {
		ctx, leave := context.WithCancel(context.Background())
		go func() { <-began; leave() }()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, h.files("/compress"), strings.NewReader(`{"root":"","files":["f"]}`))
		if r, err := c.Do(req); err == nil {
			r.Body.Close()
			t.Fatal("answered before the job ended")
		}
	}
	// Losing the access does not end it either: signing out and in again would
	// give a place back.
	if err := h.st.DeleteSessionsForUser(h.srv.OwnerID); err != nil {
		t.Fatal(err)
	}
	c = uploadLogin(t, h.ts.URL, "alice")
	time.Sleep(200 * time.Millisecond) // the panel has seen them leave, and checked
	if code, out := send(t, c, http.MethodPost, h.files("/copy"), []byte(`{"path":"f"}`), ""); code != http.StatusTooManyRequests {
		t.Errorf("a job beside those still running = %d %v, want 429", code, out)
	}
	close(gate)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		// All three carry the same name when they start within a second, so
		// one at least is recorded, and all give their places back.
		if len(h.audited(t, "files.compress")) > 0 && h.s.work.jobs.take(serverJobs{server: h.srv.ID}, maxFileJobs, maxFileJobs) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("recorded %v once they ended", h.audited(t, "files.compress"))
		}
	}
}

// audited is what the server's activity says of an action.
func (h *uploadHarness) audited(t *testing.T, action string) []string {
	t.Helper()
	entries, err := h.st.ListAuditForServer(h.srv.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Action == action {
			out = append(out, e.Username+": "+e.Detail)
		}
	}
	return out
}

// An operation that stops halfway is recorded: what it did before stays done.
func TestAnOperationThatStopsHalfwayIsRecorded(t *testing.T) {
	h, c := newUploadHarness(t)
	var pack bytes.Buffer
	tw := tar.NewWriter(&pack)
	for _, e := range []*tar.Header{
		{Name: "plugins/a.jar", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
		{Name: "pipe", Typeflag: tar.TypeFifo, Mode: 0o644},
	} {
		if err := tw.WriteHeader(e); err != nil {
			t.Fatal(err)
		}
		if e.Size > 0 {
			_, _ = tw.Write([]byte("new"))
		}
	}
	_ = tw.Close()
	mkfile(t, filepath.Join(h.data, "p.tar"), pack.String())
	mkfile(t, filepath.Join(h.data, "dir", "f"), "x")
	mkfile(t, filepath.Join(h.data, "g"), "x")
	const partly = " (failed, may be partly done)"
	for _, op := range []struct {
		method, path, action, detail string
		body                         []byte
	}{
		{http.MethodPost, "/extract?path=&format=tar", "files.extract", " (tar)", pack.Bytes()},
		{http.MethodPost, "/decompress", "files.decompress", "p.tar", []byte(`{"path":"p.tar"}`)},
		// A folder does not go into itself, which the second rename finds out.
		{http.MethodPost, "/move", "files.move", "g, dir -> dir", []byte(`{"root":"","files":["g","dir"],"destination":"dir"}`)},
	} {
		code, out := send(t, c, op.method, h.files(op.path), op.body, "")
		if code < 400 {
			t.Errorf("%s = %d %v, want a failure", op.path, code, out)
		}
		if got := h.audited(t, op.action); len(got) != 1 || got[0] != "alice: "+op.detail+partly {
			t.Errorf("%s recorded %q, want %q", op.path, got, "alice: "+op.detail+partly)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(h.data, "plugins", "a.jar")); string(b) != "new" {
		t.Errorf("a.jar = %q: the archive was to be unpacked up to its last entry", b)
	}
	if !exists(filepath.Join(h.data, "dir", "g")) {
		t.Error("g was to be moved before the move failed")
	}
	// Names no file can have are refused before anything is done.
	mkfile(t, filepath.Join(h.data, "kept"), "x")
	code, out := send(t, c, http.MethodPost, h.files("/delete"), []byte(`{"root":"","files":["kept","`+strings.Repeat("a", 300)+`"]}`), "")
	if code != http.StatusBadRequest || out["code"] != "file_name_invalid" || !exists(filepath.Join(h.data, "kept")) {
		t.Errorf("a name of 300 bytes = %d %v", code, out)
	}
	if got := h.audited(t, "files.delete"); len(got) != 0 {
		t.Errorf("recorded %q for a refused delete", got)
	}
}

// A name that is not text is recorded all the same: PostgreSQL takes no other.
func TestANameThatIsNotTextIsRecorded(t *testing.T) {
	h, c := newUploadHarness(t)
	s := h.s
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r = r.WithContext(context.WithValue(r.Context(), userCtxKey, &models.User{ID: 1, Username: "alice"}))
	s.auditFiles(r, h.srv, "files.delete", note.Text("caf\xe9\x00.txt"), nil)
	if got := h.audited(t, "files.delete"); len(got) != 1 || got[0] != "alice: caf\uFFFD\uFFFD.txt" {
		t.Errorf("recorded %q", got)
	}
	if code, _ := send(t, c, http.MethodPost, h.files("/mkdir?path=d%E9"), nil, ""); code < 400 {
		if got := h.audited(t, "files.mkdir"); len(got) != 1 || got[0] != "alice: d\uFFFD" {
			t.Errorf("recorded %q", got)
		}
	}
}

// A request that names no path is about the server's folder itself, and is
// answered and recorded like any other.
func TestAnOperationWithNoPathIsAnsweredAndRecorded(t *testing.T) {
	h, c := newUploadHarness(t)
	if code, out := send(t, c, http.MethodPost, h.files("/mkdir"), nil, ""); code != http.StatusNoContent {
		t.Errorf("a folder with no path = %d %v, want 204: it is there", code, out)
	}
	if got := h.audited(t, "files.mkdir"); len(got) != 1 || got[0] != "alice: /" {
		t.Errorf("recorded %q", got)
	}
	if code, out := send(t, c, http.MethodPut, h.files("/content"), []byte("x"), ""); code < 400 || out["error"] == nil {
		t.Errorf("a file with no path = %d %v, want the reason it was refused", code, out)
	}
	if got := h.audited(t, "files.write"); len(got) != 1 || got[0] != "alice: / (failed, may be partly done)" {
		t.Errorf("recorded %q", got)
	}
}

// The short operations too are recorded when their client leaves before the
// answer: the pod does them all the same.
func TestAShortOperationIsRecordedWithoutItsClient(t *testing.T) {
	for action, req := range map[string][3]string{
		"files.mkdir":  {http.MethodPost, "/mkdir?path=d", ""},
		"files.rename": {http.MethodPost, "/rename?path=f&to=g", ""},
		"files.write":  {http.MethodPut, "/content?path=h", "x"},
	} {
		t.Run(action, func(t *testing.T) {
			h, c := newUploadHarness(t)
			mkfile(t, filepath.Join(h.data, "f"), "x")
			ctx, leave := context.WithCancel(context.Background())
			h.s.execHook = func(execCtx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
				// Done in the pod, then the client leaves before it is told.
				if err := h.run(context.WithoutCancel(execCtx), cs, cfg, ns, pod, cmd, in, out); err != nil {
					return err
				}
				leave()
				time.Sleep(100 * time.Millisecond)
				return execCtx.Err()
			}
			r, _ := http.NewRequestWithContext(ctx, req[0], h.files(req[1]), strings.NewReader(req[2]))
			if resp, err := c.Do(r); err == nil {
				resp.Body.Close()
			}
			eventuallyTrue(t, func() bool { return len(h.audited(t, action)) == 1 })
		})
	}
}

// So is a write whose second attempt was refused: the first may have done it.
func TestAWriteIsRecordedWhenItsRetryIsRefused(t *testing.T) {
	h, c := newUploadHarness(t)
	h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
		if err := h.run(ctx, cs, cfg, ns, pod, cmd, in, out); err != nil {
			return err
		}
		if err := h.st.SetDesiredState(h.srv.ID, models.StateSuspended); err != nil {
			t.Error(err)
		}
		return io.ErrUnexpectedEOF // the answer is lost on the way back
	}
	if code, out := send(t, c, http.MethodPut, h.files("/content?path=h"), []byte("x"), ""); code < 400 {
		t.Errorf("answer = %d %v, want the failure", code, out)
	}
	if got := h.audited(t, "files.write"); len(got) != 1 || !strings.HasPrefix(got[0], "alice: h (failed") {
		t.Errorf("recorded %q", got)
	}
}

func eventuallyTrue(t *testing.T, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !f(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still not so after 5 seconds")
		}
	}
}
