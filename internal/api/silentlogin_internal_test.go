package api

import (
	"net/http"
	"testing"
)

// A sign-in while the database is silent is not a wrong password: it is neither
// said as one nor counted against the account.
func TestASilentDatabaseIsNotAWrongPassword(t *testing.T) {
	h, c := newUploadHarness(t)
	silent := h.silence(t)
	login := []byte(`{"username":"nobody-knows","password":"whatever-it-is"}`)
	silent.Store(true)
	for range 30 {
		if code, out := send(t, c, http.MethodPost, h.ts.URL+"/api/login", login, "application/json"); code != http.StatusServiceUnavailable {
			t.Fatalf("sign-in = %d %v, want 503", code, out)
		}
	}
	silent.Store(false)
	if code, out := send(t, c, http.MethodPost, h.ts.URL+"/api/login", login, "application/json"); code != http.StatusUnauthorized {
		t.Errorf("once it answers = %d %v, want 401", code, out)
	}
}
