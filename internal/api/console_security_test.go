package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lolozini/quetzal/internal/models"
)

func TestConsoleClosesOversizedMessage(t *testing.T) {
	ts, _, st := newTestServerStore(t)
	u := &models.User{Username: "console-owner"}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "console-limit", Namespace: "console-limit", OwnerID: u.ID, DesiredState: models.StateRunning}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	token := "console-limit-session"
	hash := sha256.Sum256([]byte(token))
	if err := st.CreateSession(&models.Session{Token: hex.EncodeToString(hash[:]), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/api/servers/"+itoa(srv.ID)+"/console", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	// 64 KiB is enough to exercise framing, without a memory exhaustion payload.
	// The server closes as soon as it reads the frame's header, with the rest
	// unread: the kernel may then reset the connection rather than end it, and
	// the reset can beat both the end of the write and the close frame to the
	// client (about one run in ten). Either way the message was refused.
	if err := ws.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("x", 64*1024))); err != nil {
		if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
			return
		}
		t.Fatal(err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, _, err := ws.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseMessageTooBig) && !errors.Is(err, syscall.ECONNRESET) {
				t.Fatalf("want close 1009, got %v", err)
			}
			return
		}
	}
}

// An account's consoles are bounded, and the page is told why the next one
// closes.
func TestConsolesAreBoundedByAccount(t *testing.T) {
	ts, _, st := newTestServerStore(t)
	u := &models.User{Username: "many-consoles", PasswordHash: "x"}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "many-consoles", Namespace: "many-consoles", OwnerID: u.ID, DesiredState: models.StateRunning}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	token := "many-consoles-session"
	hash := sha256.Sum256([]byte(token))
	if err := st.CreateSession(&models.Session{Token: hex.EncodeToString(hash[:]), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	open := func() (*websocket.Conn, map[string]any) {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/api/servers/"+itoa(srv.ID)+"/console", http.Header{"Authorization": {"Bearer " + token}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.Close() })
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		var m map[string]any
		if err := ws.ReadJSON(&m); err != nil {
			t.Fatal(err)
		}
		return ws, m
	}
	var first *websocket.Conn
	for range 20 {
		ws, m := open()
		if m["type"] != "status" {
			t.Fatalf("a console within the limit = %v", m)
		}
		if first == nil {
			first = ws
		}
	}
	ws, m := open()
	if m["type"] != "error" || m["code"] != "console_limit_reached" || m["params"].(map[string]any)["max"] != float64(20) {
		t.Fatalf("one more = %v, want console_limit_reached with its limit", m)
	}
	if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseTryAgainLater) {
		t.Errorf("then %v, want close 1013", err)
	}
	_ = first.Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, m := open(); m["type"] == "status" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("a console that closed did not give its place back")
		}
	}
}

func TestConsoleRevokesExistingConnection(t *testing.T) {
	for _, kind := range []string{"session", "expired-session", "key", "access", "idle-access"} {
		t.Run(kind, func(t *testing.T) {
			ts, _, st := newTestServerStore(t)
			u := &models.User{Username: "console-subuser"}
			if err := st.CreateUser(u); err != nil {
				t.Fatal(err)
			}
			srv := &models.Server{Slug: "console-revoke", Namespace: "console-revoke", DesiredState: models.StateRunning}
			if err := st.CreateServer(srv); err != nil {
				t.Fatal(err)
			}
			if err := st.GrantAccess(srv.ID, u.ID, []string{models.PermView, models.PermConsole}); err != nil {
				t.Fatal(err)
			}
			token := "console-live-session"
			if kind == "key" {
				token = "qk_console-live-key"
			}
			hash := sha256.Sum256([]byte(token))
			hashed := hex.EncodeToString(hash[:])
			key := &models.APIKey{UserID: u.ID, Name: "console", Hash: hashed}
			if kind == "key" {
				if err := st.CreateAPIKey(key); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := st.CreateSession(&models.Session{Token: hashed, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
					t.Fatal(err)
				}
			}
			ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/api/servers/"+itoa(srv.ID)+"/console", http.Header{"Authorization": {"Bearer " + token}})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()
			if _, _, err := ws.ReadMessage(); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "session":
				err = st.DeleteSession(hashed)
			case "expired-session":
				if err = st.DeleteSession(hashed); err == nil {
					err = st.CreateSession(&models.Session{Token: hashed, UserID: u.ID, ExpiresAt: time.Now().Add(-time.Hour)}, u.PasswordHash)
				}
			case "key":
				err = st.DeleteAPIKey(key.ID)
			default:
				err = st.RevokeAccess(srv.ID, u.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if kind != "idle-access" {
				if err := ws.WriteJSON(map[string]string{"type": "stdin", "data": "must-not-execute"}); err != nil {
					t.Fatal(err)
				}
			}
			_ = ws.SetReadDeadline(time.Now().Add(7 * time.Second))
			for {
				_, _, err := ws.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
						t.Fatalf("want authorization close 1008, got %v", err)
					}
					break
				}
			}
		})
	}
}
