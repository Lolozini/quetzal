package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/api"
	"github.com/lolozini/quetzal/internal/crypto"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/ratelimit"
	"github.com/lolozini/quetzal/internal/reconciler"
)

func TestWakeEndpoint(t *testing.T) {
	srv, _, st := newTestServerStore(t)

	// A hibernated, wake-on-connect server.
	s := &models.Server{
		Slug: "sleepy", Namespace: reconciler.NamespaceFor("sleepy"), DesiredState: models.StateRunning,
		Hibernated:  true,
		Hibernation: models.Hibernation{Enabled: true, WakeOnConnect: true},
	}
	if err := st.CreateServer(s); err != nil {
		t.Fatalf("create: %v", err)
	}

	noCookie := &http.Client{}
	wake := func(slug, token string) int {
		r := post(t, noCookie, srv.URL+"/api/internal/wake", map[string]string{"slug": slug, "token": token})
		return r.StatusCode
	}

	// Valid token wakes the server.
	if code := wake("sleepy", crypto.WakeToken(nil, "sleepy")); code != http.StatusNoContent {
		t.Fatalf("valid wake = %d, want 204", code)
	}
	if got, _ := st.GetServer(s.ID); got.Hibernated {
		t.Errorf("server should be woken")
	}

	// Re-hibernate and try a bad token: must be a no-op AND indistinguishable
	// from an unknown slug (both 204), so existence can't be probed.
	s, err := st.GetServer(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.Hibernated = true
	if err := st.UpdateServer(s); err != nil {
		t.Fatalf("re-hibernate: %v", err)
	}
	if code := wake("sleepy", "wrong-token"); code != http.StatusNoContent {
		t.Errorf("bad token = %d, want 204 (no leak)", code)
	}
	if got, _ := st.GetServer(s.ID); !got.Hibernated {
		t.Errorf("bad token must not wake the server")
	}
	if code := wake("does-not-exist", "whatever"); code != http.StatusNoContent {
		t.Errorf("unknown slug = %d, want 204 (no leak)", code)
	}

	// Proxy mode sets WakeOnConnect=false but must still wake on a valid token.
	p := &models.Server{
		Slug: "proxysrv", Namespace: reconciler.NamespaceFor("proxysrv"), DesiredState: models.StateRunning,
		Hibernated:  true,
		Hibernation: models.Hibernation{Enabled: true, Proxy: true, WakeOnConnect: false},
	}
	if err := st.CreateServer(p); err != nil {
		t.Fatalf("create proxy server: %v", err)
	}
	if code := wake("proxysrv", crypto.WakeToken(nil, "proxysrv")); code != http.StatusNoContent {
		t.Fatalf("proxy wake = %d, want 204", code)
	}
	if got, _ := st.GetServer(p.ID); got.Hibernated {
		t.Errorf("proxy-mode server should wake on a valid token")
	}
}

// Calls without a server's token use up nothing of what its activator, which may
// come from the same address, needs to wake it.
func TestJunkCallbacksDoNotHoldBackAWake(t *testing.T) {
	ts, _ := securedServer(t, func(s *api.Server) {
		s.InternalLimiter = ratelimit.New(5, time.Minute)
		for _, slug := range []string{"sleepy", "other"} {
			if err := s.Store.CreateServer(&models.Server{Slug: slug, Namespace: reconciler.NamespaceFor(slug), DesiredState: models.StateRunning}); err != nil {
				t.Fatal(err)
			}
		}
	})
	call := func(path, slug, token string) int {
		r := post(t, &http.Client{}, ts.URL+"/api/internal/"+path, map[string]string{"slug": slug, "token": token})
		r.Body.Close()
		return r.StatusCode
	}
	last := 0
	for range 20 {
		last = call("wake", "sleepy", "junk")
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("junk calls are not counted: %d", last)
	}
	for _, path := range []string{"wake", "active"} {
		if code := call(path, "sleepy", crypto.WakeToken(nil, "sleepy")); code != http.StatusNoContent {
			t.Errorf("%s = %d after junk from the same address, want 204", path, code)
		}
	}
	// One server's calls are counted, and are its own.
	for range 20 {
		last = call("active", "sleepy", crypto.WakeToken(nil, "sleepy"))
	}
	if other := call("wake", "other", crypto.WakeToken(nil, "other")); last != http.StatusTooManyRequests || other != http.StatusNoContent {
		t.Errorf("one server's calls = %d, another's = %d; want 429 and 204", last, other)
	}
}

// One address may wake a server so many times an hour, when the server says so;
// what wakes nothing is not counted, and the others are not held back.
func TestWakesAreLimitedByAddress(t *testing.T) {
	srv, _, st := newTestServerStore(t)
	made := func(slug string, limit int) *models.Server {
		s := &models.Server{Slug: slug, Namespace: reconciler.NamespaceFor(slug), DesiredState: models.StateRunning,
			Hibernation: models.Hibernation{Enabled: true, WakeOnConnect: true, WakesPerAddress: limit}}
		if err := st.CreateServer(s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	limited, free := made("limited", 2), made("free", 0)
	// wake puts the server to sleep and has source connect to it.
	wake := func(s *models.Server, source string) (code int, woken bool, retry string) {
		t.Helper()
		if err := st.DB().Model(s).Update("hibernated", true).Error; err != nil {
			t.Fatal(err)
		}
		body := map[string]string{"slug": s.Slug, "token": crypto.WakeToken(nil, s.Slug)}
		if source != "" {
			body["source"] = source
		}
		r := post(t, &http.Client{}, srv.URL+"/api/internal/wake", body)
		r.Body.Close()
		got, err := st.GetServer(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode, !got.Hibernated, r.Header.Get("Retry-After")
	}
	for i, c := range []struct {
		s      *models.Server
		source string
		woken  bool
	}{
		{limited, "203.0.113.7", true},
		{limited, "203.0.113.7", true},
		{limited, "203.0.113.7", false},
		{limited, "203.0.113.8", true},
		{limited, "", true}, // an activator from before the source was sent
		{free, "203.0.113.7", true},
		{free, "203.0.113.7", true},
		{free, "203.0.113.7", true},
	} {
		code, woken, retry := wake(c.s, c.source)
		if woken != c.woken || (code == http.StatusTooManyRequests) == c.woken || (retry == "") != c.woken {
			t.Errorf("call %d, %s from %q: %d, woken %v, Retry-After %q", i, c.s.Slug, c.source, code, woken, retry)
		}
	}
	// Awake: not a wake, so not counted against 203.0.113.9.
	for range 5 {
		r := post(t, &http.Client{}, srv.URL+"/api/internal/wake", map[string]string{"slug": "limited", "token": crypto.WakeToken(nil, "limited"), "source": "203.0.113.9"})
		r.Body.Close()
	}
	if _, woken, _ := wake(limited, "203.0.113.9"); !woken {
		t.Error("calls that woke nothing were counted")
	}
}
