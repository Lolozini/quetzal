package api

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/safefetch"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

// clusterDown is what client-go returns when a cluster does not answer.
var clusterDown = &url.Error{Op: "Get", URL: "https://k8s.internal:6443/api/v1/pods",
	Err: &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 1, 2, 3), Port: 6443}, Err: syscall.ECONNREFUSED}}

// What is behind the panel is named in its log, not in its answers.
func TestErrorsKeepThePanelsAddresses(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "err.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	cs := fake.NewSimpleClientset()
	s := New(st, cs, &rest.Config{})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	alice := uploadUser(t, st, "alice")
	srv := &models.Server{Slug: "a", Namespace: "quetzal-srv-a", OwnerID: alice.ID, DesiredState: models.StateRunning}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	c := uploadLogin(t, ts.URL, "alice")
	cs.PrependReactor("*", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, clusterDown })
	check := func(name string, r *http.Response, err error, status int, code string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var got map[string]any
		_ = json.NewDecoder(r.Body).Decode(&got)
		b, _ := json.Marshal(got)
		if r.StatusCode != status || got["code"] != code || strings.Contains(string(b), "6443") || strings.Contains(string(b), "10.1.2.3") {
			t.Errorf("%s = %d %s, want %d %s without an address", name, r.StatusCode, b, status, code)
		}
	}
	r, err := c.Get(ts.URL + "/api/servers/1/stats")
	check("stats", r, err, http.StatusServiceUnavailable, "pod_unreadable")
	r, err = c.Post(ts.URL+"/api/servers/1/power", "application/json", strings.NewReader(`{"action":"kill"}`))
	check("kill", r, err, http.StatusInternalServerError, "internal")

	// Nor what a name leads to on the panel's network, or whether it does.
	texts := map[string]bool{}
	for _, err := range []error{
		&url.Error{Op: "Get", URL: "http://db.internal/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: safefetch.ErrBlocked, Addr: &net.TCPAddr{IP: net.IPv4(10, 1, 2, 3)}}},
		&url.Error{Op: "Get", URL: "http://nope.internal/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "nope.internal", IsNotFound: true}}},
	} {
		texts[fetchProblem(err).Error()] = true
	}
	if len(texts) != 1 {
		t.Errorf("a private address and no address read differently: %v", texts)
	}
	if got := fetchProblem(errors.New("fetch failed: HTTP 404")).Error(); !strings.Contains(got, "404") {
		t.Errorf("what the address answered is lost: %s", got)
	}

	// The database's own errors, on the route anyone may ask.
	if db, err := st.DB().DB(); err != nil || db.Close() != nil {
		t.Fatal(err)
	}
	r, err = http.Get(ts.URL + "/api/setup/status")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var got struct{ Error, Code string }
	_ = json.NewDecoder(r.Body).Decode(&got)
	if r.StatusCode != http.StatusInternalServerError || got.Code != "internal" || strings.Contains(got.Error, "sql") || !strings.Contains(got.Error, "log") {
		t.Errorf("setup status without a database = %d %+v", r.StatusCode, got)
	}
}
