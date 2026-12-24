package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	utilexec "k8s.io/client-go/util/exec"

	"github.com/lolozini/quetzal/internal/console"
)

// Before the first byte is written, a failure is still an ordinary error
// response — and it must not keep the attachment headers set in advance for a
// download that is not coming.
func TestStreamFailedBeforeAnyBytes(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/gzip")
	rec.Header().Set("Content-Disposition", `attachment; filename="world.tar.gz"`)

	streamFailed(rec, "archive failed", 0, errors.New("boom"))

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "" {
		t.Errorf("Content-Disposition = %q on an error response", got)
	}
	if !strings.Contains(rec.Body.String(), "archive failed") {
		t.Errorf("body does not carry the error: %q", rec.Body.String())
	}
}

// Once bytes are on the wire the status line already said 200. Appending a JSON
// error there hands the caller a truncated file that claims to be complete,
// which is how a half-downloaded world passed for a whole one. The response has
// to be aborted instead, so the transfer breaks and the client notices.
func TestStreamFailedMidStreamAborts(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.WriteHeader(http.StatusOK)
	rec.Body.WriteString("the first megabyte")

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("a failure mid-download did not abort the response")
		}
		if r != http.ErrAbortHandler {
			t.Fatalf("panicked with %v, want http.ErrAbortHandler", r)
		}
		if strings.Contains(rec.Body.String(), "error") {
			t.Errorf("an error was appended to the download: %q", rec.Body.String())
		}
	}()
	streamFailed(rec, "archive failed", 18, errors.New("boom"))
}

// countingWriter is what tells those two cases apart, so it has to agree with
// what actually reached the writer.
func TestCountingWriter(t *testing.T) {
	rec := httptest.NewRecorder()
	cw := &countingWriter{w: rec}
	for _, chunk := range []string{"abc", "", "defgh"} {
		if _, err := cw.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if cw.n != 8 {
		t.Errorf("counted %d bytes, want 8", cw.n)
	}
	if rec.Body.String() != "abcdefgh" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

// What the helper says is for the caller. What went wrong on the way to it is
// not: it names addresses of the cluster.
func TestAFileErrorKeepsTheClustersAddresses(t *testing.T) {
	refused := errors.New("error dialing backend: dial tcp 10.0.0.4:10250: connect: connection refused")
	for name, c := range map[string]struct {
		err        error
		code, says string
	}{
		"transport":     {&console.ExitError{Err: refused}, "files_unreachable", "write failed: this server's files could not be reached"},
		"other":         {refused, "files_unreachable", "could not be reached"},
		"helper failed": {&console.ExitError{Err: utilexec.CodeExitError{Err: errors.New("exit 1"), Code: 1}, Stderr: "no space left on device"}, "upstream_failed", "write failed: no space left on device"},
	} {
		rec := httptest.NewRecorder()
		writeFileOpError(rec, "write failed", c.err)
		body := rec.Body.String()
		if rec.Code != http.StatusBadGateway || !strings.Contains(body, c.code) || !strings.Contains(body, c.says) || strings.Contains(body, "10.0.0.4") {
			t.Errorf("%s = %d %s", name, rec.Code, body)
		}
	}
	if got := kubeNotice("could not read its log", refused); strings.Contains(got, "10.0.0.4") {
		t.Errorf("a connection error reads %q", got)
	}
	waiting := apierrors.NewBadRequest("container install is waiting to start: PodInitializing")
	if got := kubeNotice("could not read its log", waiting); !strings.Contains(got, "waiting to start") {
		t.Errorf("a container that has not started reads %q", got)
	}
	relayed := apierrors.NewInternalError(refused)
	if got := kubeNotice("could not read its log", relayed); strings.Contains(got, "10.0.0.4") {
		t.Errorf("a kubelet's error relayed by the API server reads %q", got)
	}
}
