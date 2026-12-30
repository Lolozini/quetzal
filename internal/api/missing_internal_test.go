package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// What was asked for is said not to exist only when the database says so: a
// read that failed is a failure, that the caller may try again.
func TestAFailedReadIsNotAMissingThing(t *testing.T) {
	h, c := newUploadHarness(t)
	if err := h.st.DB().Exec("UPDATE users SET is_admin = ? WHERE username = 'alice'", true).Error; err != nil {
		t.Fatal(err)
	}
	inv := &models.ServerInvite{ServerID: h.srv.ID, Email: "bob@example.org", InvitedBy: h.srv.OwnerID,
		Permissions: []string{models.PermView}, TokenHash: hashToken("letter"), ExpiresAt: time.Now().Add(time.Hour)}
	if err := h.st.DB().Create(inv).Error; err != nil {
		t.Fatal(err)
	}
	// table and where name the read that fails: its table, and a value or a
	// column its condition holds.
	var table, where string
	hit := false
	if err := h.st.DB().Callback().Query().Before("gorm:query").Register("test:one", func(tx *gorm.DB) {
		if table != "" && tx.Statement.Table == table && strings.Contains(fmt.Sprintf("%v", tx.Statement.Clauses["WHERE"].Expression), where) {
			hit = true
			_ = tx.AddError(errors.New("connection reset"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	server := strings.TrimSuffix(h.url, "/uploads")
	for name, tc := range map[string]struct {
		method, url, body string
		table, where      string
		code              string // when the database does answer
		refused           int
	}{
		"account to share with": {http.MethodPost, server + "/access", `{"username":"nobody","permissions":["view"]}`, "users", "username", "user_not_found", http.StatusNotFound},
		"upload":                {http.MethodGet, h.url + "/unknown", "", "file_uploads", "unknown", "upload_not_found", http.StatusNotFound},
		"database":              {http.MethodGet, server + "/databases/9871", "", "server_databases", "9871", "database_not_found", http.StatusNotFound},
		"SSH key":               {http.MethodDelete, h.ts.URL + "/api/me/sshkeys/9872", "", "ssh_keys", "9872", "key_not_found", http.StatusNotFound},
		"API key":               {http.MethodDelete, h.ts.URL + "/api/apikeys/9873", "", "api_keys", "9873", "key_not_found", http.StatusNotFound},
		"invitation":            {http.MethodDelete, server + "/invites/9874", "", "server_invites", "9874", "invitation_not_found", http.StatusNotFound},
		"invitation link":       {http.MethodPost, h.ts.URL + "/api/invites/inspect", `{"token":"unknown"}`, "server_invites", "token_hash", "invitation_expired", http.StatusNotFound},
		"template":              {http.MethodPost, h.ts.URL + "/api/servers", `{"name":"n","template":"unknown"}`, "templates", "slug", "template_unknown", http.StatusBadRequest},
		"template to change to": {http.MethodPost, server + "/reinstall", `{"template":"unknown"}`, "templates", "slug", "template_unknown", http.StatusBadRequest},
		"cluster":               {http.MethodPost, h.ts.URL + "/api/servers", `{"name":"n","template":"minecraft-paper","cluster":"unknown"}`, "clusters", "slug", "cluster_unknown", http.StatusBadRequest},
		"cluster to move to":    {http.MethodPost, server + "/transfer", `{"cluster":"unknown"}`, "clusters", "slug", "cluster_unknown", http.StatusBadRequest},
		"account's two-factor":  {http.MethodPost, h.ts.URL + "/api/users/9875/2fa/disable", "", "users", "9875", "user_not_found", http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			do := func() (int, map[string]any) {
				return send(t, c, tc.method, tc.url, []byte(tc.body), "application/json")
			}
			if status, out := do(); status != tc.refused || out["code"] != tc.code {
				t.Fatalf("one that does not exist: %d %v, want %d %s", status, out, tc.refused, tc.code)
			}
			hit = false
			table, where = tc.table, tc.where
			status, out := do()
			table = ""
			if !hit {
				t.Fatal("no read failed: nothing was tested")
			}
			if status != http.StatusInternalServerError {
				t.Errorf("with a read that fails: %d %v, want 500", status, out)
			}
		})
	}
	// The server behind a link, too.
	table, where = "servers", ""
	status, out := send(t, http.DefaultClient, http.MethodPost, h.ts.URL+"/api/invites/inspect", []byte(`{"token":"letter"}`), "application/json")
	table = ""
	if !hit || status != http.StatusInternalServerError {
		t.Errorf("the invitation's server, with a read that fails: %d %v, want 500", status, out)
	}
}

// A value no row can have, whatever the database, names nothing: that is not a
// failure of the panel's.
func TestAnImpossibleValueNamesNothing(t *testing.T) {
	h, c := newUploadHarness(t)
	if err := h.st.DB().Exec("UPDATE users SET is_admin = ? WHERE username = 'alice'", true).Error; err != nil {
		t.Fatal(err)
	}
	server := strings.TrimSuffix(h.url, "/uploads")
	for name, tc := range map[string]struct{ method, url, body string }{
		"template":           {http.MethodPost, h.ts.URL + "/api/servers", `{"name":"n","template":"a\u0000b"}`},
		"cluster":            {http.MethodPost, h.ts.URL + "/api/servers", `{"name":"n","template":"minecraft-paper","cluster":"a\u0000b"}`},
		"cluster to move to": {http.MethodPost, server + "/transfer", `{"cluster":"a\u0000b"}`},
		"account":            {http.MethodPost, server + "/access", `{"username":"a\u0000b","permissions":["view"]}`},
		"upload":             {http.MethodGet, h.url + "/a%00b", ""},
		"database":           {http.MethodGet, server + "/databases/18446744073709551615", ""},
		"API key":            {http.MethodDelete, h.ts.URL + "/api/apikeys/9223372036854775808", ""},
	} {
		if status, out := send(t, c, tc.method, tc.url, []byte(tc.body), "application/json"); status != http.StatusNotFound && status != http.StatusBadRequest {
			t.Errorf("%s: %d %v, want 400 or 404", name, status, out)
		}
	}
}
