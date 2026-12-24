package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// A database that does not answer is not a session that ended: the page would
// send its reader back to the sign-in form, and drop the upload it was sending
// in pieces, for the time of a restart.
func TestASilentDatabaseIsNotASessionThatEnded(t *testing.T) {
	h, c := newUploadHarness(t)
	silent := h.silence(t)
	about := h.ts.URL + "/api/me"

	silent.Store(true)
	if code, out := send(t, c, http.MethodGet, about, nil, ""); code != http.StatusServiceUnavailable || out["code"] != "unavailable" {
		t.Errorf("with a silent database: %d %v, want 503 unavailable", code, out)
	}
	// A key is not said to be unknown either, where only a session is taken.
	keyed := func() (int, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, h.ts.URL+"/api/apikeys", strings.NewReader(`{"name":"k"}`))
		req.Header.Set("Authorization", "Bearer "+apiKeyPrefix+"unknown")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	if code, out := keyed(); code != http.StatusServiceUnavailable || out["code"] != "unavailable" {
		t.Errorf("a key, with a silent database: %d %v, want 503 unavailable", code, out)
	}
	silent.Store(false)
	if code, out := send(t, c, http.MethodGet, about, nil, ""); code != http.StatusOK {
		t.Errorf("once it answers again: %d %v", code, out)
	}
	if code, out := keyed(); code != http.StatusUnauthorized || out["code"] != "authentication_required" {
		t.Errorf("an unknown key: %d %v, want 401 authentication_required", code, out)
	}
	// A session that is gone is still said to be.
	if err := h.st.DB().Exec("DELETE FROM sessions").Error; err != nil {
		t.Fatal(err)
	}
	if code, out := send(t, c, http.MethodGet, about, nil, ""); code != http.StatusUnauthorized || out["code"] != "authentication_required" {
		t.Errorf("without a session: %d %v, want 401 authentication_required", code, out)
	}
	if code, out := send(t, http.DefaultClient, http.MethodGet, about, nil, ""); code != http.StatusUnauthorized || out["code"] != "authentication_required" {
		t.Errorf("without a cookie: %d %v, want 401 authentication_required", code, out)
	}
}

// What the panel writes when the database is silent is one line, whatever the
// path asked for.
func TestASilentDatabaseIsOneLogLine(t *testing.T) {
	h, c := newUploadHarness(t)
	silent := h.silence(t)
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	silent.Store(true)
	code, _ := send(t, c, http.MethodGet, h.ts.URL+"/api/servers/a%0APOST%20%2Fapi%2Flogin%20200%1B%5B2J", nil, "")
	silent.Store(false)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("with a silent database: %d, want 503", code)
	}
	written := out.String()
	if !strings.Contains(written, "could not read who sends") {
		t.Fatalf("nothing was written: %q", written)
	}
	stamped := regexp.MustCompile(`^\d{4}/\d{2}/\d{2} `)
	for _, line := range strings.Split(strings.TrimSpace(written), "\n") {
		if !stamped.MatchString(line) {
			t.Errorf("a line of the log was written by the request: %q", line)
		}
	}
	if strings.ContainsRune(written, '\x1b') {
		t.Errorf("the log carries a control character: %q", written)
	}
}
