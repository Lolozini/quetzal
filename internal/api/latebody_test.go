package api_test

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// lateBody opens a request whose body does not come yet, and returns what
// sends it and gives the answer.
func lateBody(t *testing.T, c *http.Client, method, url, body string) func() *http.Response {
	t.Helper()
	pr, pw := io.Pipe()
	req, err := http.NewRequest(method, url, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(body))
	type answer struct {
		r   *http.Response
		err error
	}
	done := make(chan answer, 1)
	go func() {
		r, err := c.Do(req)
		done <- answer{r, err}
	}()
	// The first byte leaves with the headers; then the server gets the time to
	// reach the point where it waits for the rest.
	if _, err := io.WriteString(pw, body[:1]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	return func() *http.Response {
		t.Helper()
		_, _ = io.WriteString(pw, body[1:])
		pw.Close()
		a := <-done
		if a.err != nil {
			t.Fatalf("%s %s: %v", method, url, a.err)
		}
		t.Cleanup(func() { a.r.Body.Close() })
		return a.r
	}
}

// A power request that ends after the suspension is judged by it.
func TestAPowerRequestEndingAfterASuspension(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	for _, action := range []string{"start", "stop"} {
		srv := &models.Server{Slug: "late-" + action, Namespace: "late-" + action, OwnerID: userID(t, admin, ts.URL, "alice"), DesiredState: models.StateRunning}
		if err := st.CreateServer(srv); err != nil {
			t.Fatal(err)
		}
		url := ts.URL + "/api/servers/" + itoa(srv.ID)
		send := lateBody(t, alice, "POST", url+"/power", `{"action":"`+action+`"}`)
		if r := post(t, admin, url+"/suspend", nil); r.StatusCode != http.StatusOK {
			t.Fatalf("suspend = %d", r.StatusCode)
		}
		if r := send(); r.StatusCode != http.StatusConflict {
			t.Errorf("%s = %d, want 409", action, r.StatusCode)
		}
		if got, _ := st.GetServer(srv.ID); got.DesiredState != models.StateSuspended {
			t.Errorf("after a %s: %s, want still suspended", action, got.DesiredState)
		}
	}
}
