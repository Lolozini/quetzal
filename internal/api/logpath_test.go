package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// One request is one line of the log, whatever its path.
func TestARequestIsOneLogLine(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	h := logRequests(http.NotFoundHandler())
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/a%0APOST%20/api/login%20200%1B[2J", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/servers/1", nil))
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || strings.ContainsRune(out.String(), '\x1b') {
		t.Fatalf("two requests wrote %d lines: %q", len(lines), out.String())
	}
	if !strings.Contains(lines[1], "GET /api/servers/1 404 ") {
		t.Errorf("an ordinary request reads %q", lines[1])
	}
}
