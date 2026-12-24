package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

func createKey(s *Server, r *http.Request) (int, string) {
	w := httptest.NewRecorder()
	s.handleCreateAPIKey(w, r)
	var got struct{ Code string }
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	return w.Code, got.Code
}

// A reset ends the sessions and deletes the keys: one asked for from a session it
// ended is not made after it.
func TestAnAPIKeyNeedsItsSession(t *testing.T) {
	s, u := identityServer(t)
	r := signedIn(t, s, u, http.MethodPost, `{"name":"script"}`)
	justBeforeTheWrite(t, s, func(db *gorm.DB) { db.Exec("DELETE FROM sessions") })
	if status, code := createKey(s, r); status != http.StatusUnauthorized || code != "credentials_changed" {
		t.Errorf("answered %d %q, want 401 credentials_changed", status, code)
	}
	if keys, _ := s.Store.ListAPIKeysForUser(u.ID); len(keys) != 0 {
		t.Errorf("%d keys left on the account", len(keys))
	}
}

func TestAPIKeysAreHeldToANumberAndAName(t *testing.T) {
	s, u := identityServer(t)
	for name, code := range map[string]string{
		"  ": "name_required", strings.Repeat("é", 191): "name_too_long", `two\nlines`: "name_multiline",
	} {
		if status, got := createKey(s, signedIn(t, s, u, http.MethodPost, `{"name":"`+name+`"}`)); status != http.StatusBadRequest || got != code {
			t.Errorf("a name of %d bytes = %d %q, want 400 %s", len(name), status, got, code)
		}
	}
	for i := range models.MaxAPIKeysPerUser {
		if status, code := createKey(s, signedIn(t, s, u, http.MethodPost, `{"name":"`+strings.Repeat("é", 190)+`"}`)); status != http.StatusCreated {
			t.Fatalf("key %d = %d %q", i+1, status, code)
		}
	}
	if status, code := createKey(s, signedIn(t, s, u, http.MethodPost, `{"name":"one more"}`)); status != http.StatusConflict || code != "api_key_limit_reached" {
		t.Errorf("one key too many = %d %q, want 409 api_key_limit_reached", status, code)
	}
	keys, _ := s.Store.ListAPIKeysForUser(u.ID)
	if len(keys) != models.MaxAPIKeysPerUser {
		t.Fatalf("%d keys, want %d", len(keys), models.MaxAPIKeysPerUser)
	}
	if err := s.Store.DeleteAPIKey(keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := createKey(s, signedIn(t, s, u, http.MethodPost, `{"name":"in its place"}`)); status != http.StatusCreated {
		t.Errorf("a key in the place of a deleted one = %d, want 201", status)
	}
}

func TestAnSSHKeysNameIsHeldToALength(t *testing.T) {
	s, u := identityServer(t)
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"
	for _, body := range []string{
		`{"name":"` + strings.Repeat("n", 191) + `","publicKey":"` + key + `"}`,
		`{"publicKey":"` + key + " " + strings.Repeat("c", 191) + `"}`,
	} {
		w := httptest.NewRecorder()
		s.handleAddSSHKey(w, signedIn(t, s, u, http.MethodPost, body))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "name_too_long") {
			t.Errorf("answered %d %s, want 400 name_too_long", w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	s.handleAddSSHKey(w, signedIn(t, s, u, http.MethodPost, `{"publicKey":"`+key+` me@laptop"}`))
	if w.Code != http.StatusCreated {
		t.Errorf("an ordinary key = %d %s", w.Code, w.Body)
	}
}

func TestAnAddressIsHeldToALength(t *testing.T) {
	at := func(n int) string { return strings.Repeat("a", n-len("@example.com")) + "@example.com" }
	if !looksLikeEmail(at(maxEmailLength)) || looksLikeEmail(at(maxEmailLength+1)) {
		t.Errorf("an address is not held to %d characters", maxEmailLength)
	}
}
