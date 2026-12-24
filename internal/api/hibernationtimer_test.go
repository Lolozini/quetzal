package api_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/hibernate"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// A server nobody had joined for a day went to sleep five seconds after
// hibernation was turned on: the idle timer ran from its last activity, not
// from the moment it was asked to sleep when idle. The countdown starts when
// hibernation is turned on, and again when its policy changes.
func TestTurningHibernationOnStartsTheCountdown(t *testing.T) {
	ts, c, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, c)
	dayAgo := time.Now().Add(-24 * time.Hour)
	srv := &models.Server{
		Slug: "idle-a1b2", DisplayName: "idle", Namespace: reconciler.NamespaceFor("idle-a1b2"),
		DesiredState: models.StateRunning, LastActiveAt: &dayAgo,
		Ports: []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP", Primary: true}},
	}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	patch := func(body string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/servers/"+itoa(srv.ID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r, err := c.Do(req)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("patch %s = %v %v", body, err, r.StatusCode)
		}
	}
	// Nobody connected, as the probe tells it.
	m := hibernate.New(st, func(context.Context, *models.Server) (int, error) { return 0, nil })
	asleepAt := func(at time.Time) bool {
		t.Helper()
		m.Now = func() time.Time { return at }
		m.Tick(context.Background())
		got, err := st.GetServer(srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Hibernated
	}

	patch(`{"hibernation":{"enabled":true,"idleMinutes":15}}`)
	if asleepAt(time.Now().Add(time.Minute)) {
		t.Fatal("asleep a minute after hibernation was turned on, with a 15-minute idle window")
	}
	if !asleepAt(time.Now().Add(16 * time.Minute)) {
		t.Fatal("still awake 16 minutes after hibernation was turned on")
	}

	// A new idle window counts from when it is set too.
	if err := st.Wake(srv.ID, dayAgo); err != nil {
		t.Fatal(err)
	}
	patch(`{"hibernation":{"enabled":true,"idleMinutes":30}}`)
	if asleepAt(time.Now().Add(time.Minute)) {
		t.Error("asleep a minute after the idle window changed")
	}
}

// The per-address limits are numbers a client sends: they have to be between 0
// (the default) and what the proxy can hold, or the most wakes an hour.
func TestHibernationPerAddressLimitIsBounded(t *testing.T) {
	ts, c, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, c)
	srv := &models.Server{
		Slug: "limit-a1b2", DisplayName: "limit", Namespace: reconciler.NamespaceFor("limit-a1b2"),
		DesiredState: models.StateRunning,
		Ports:        []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP", Primary: true}},
	}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	field := "maxPerAddress"
	patch := func(n int) int {
		t.Helper()
		body := `{"hibernation":{"enabled":true,"idleMinutes":15,"proxy":true,"` + field + `":` + strconv.Itoa(n) + `}}`
		req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/servers/"+itoa(srv.ID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode
	}
	for _, n := range []int{0, 1, 128, models.MaxProxyPerAddress} {
		if got := patch(n); got != http.StatusOK {
			t.Errorf("maxPerAddress %d answered %d, want 200", n, got)
		}
	}
	if got, _ := st.GetServer(srv.ID); got.Hibernation.MaxPerAddress != models.MaxProxyPerAddress {
		t.Errorf("stored maxPerAddress = %d, want %d", got.Hibernation.MaxPerAddress, models.MaxProxyPerAddress)
	}
	if got := patch(models.MaxProxyPerAddress + 1); got != http.StatusBadRequest {
		t.Errorf("maxPerAddress above the proxy's capacity answered %d, want 400", got)
	}
	field = "wakesPerAddress"
	for n, want := range map[int]int{-1: http.StatusBadRequest, 0: http.StatusOK, models.MaxWakesPerAddress: http.StatusOK, models.MaxWakesPerAddress + 1: http.StatusBadRequest} {
		if got := patch(n); got != want {
			t.Errorf("wakesPerAddress %d answered %d, want %d", n, got, want)
		}
	}
}

// The PROXY protocol passes players' addresses through the transparent proxy:
// without it there is nothing to pass them through.
func TestProxyProtocolNeedsTheProxy(t *testing.T) {
	ts, c, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, c)
	srv := &models.Server{
		Slug: "pp-a1b2", DisplayName: "pp", Namespace: reconciler.NamespaceFor("pp-a1b2"),
		DesiredState: models.StateRunning,
		Ports:        []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP", Primary: true}},
	}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	patch := func(proxy bool, enabled ...bool) int {
		t.Helper()
		on := len(enabled) == 0 || enabled[0]
		body := `{"hibernation":{"enabled":` + map[bool]string{true: "true", false: "false"}[on] + `,"idleMinutes":15,"proxy":` + map[bool]string{true: "true", false: "false"}[proxy] + `,"proxyProtocol":true}}`
		req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/servers/"+itoa(srv.ID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if got := patch(false); got != http.StatusBadRequest {
		t.Errorf("proxyProtocol without the proxy answered %d, want 400", got)
	}
	// Hibernation off takes the proxy out of the way: players would reach the
	// game themselves, and tell it any address.
	if got := patch(true, false); got != http.StatusBadRequest {
		t.Errorf("proxyProtocol with hibernation off answered %d, want 400", got)
	}
	if got := patch(true); got != http.StatusOK {
		t.Errorf("proxyProtocol with the proxy answered %d, want 200", got)
	}
	if got, _ := st.GetServer(srv.ID); !got.Hibernation.ProxyProtocol {
		t.Error("proxyProtocol was not stored")
	}
}
