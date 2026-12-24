package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/api"
	"github.com/lolozini/quetzal/internal/auth"
	"github.com/lolozini/quetzal/internal/ratelimit"
)

// Two-factor codes tried with the right password are counted until one is
// accepted, not a quarter of an hour at a time.
func TestTwoFactorCodesAreCountedUntilOneIsRight(t *testing.T) {
	var panel *api.Server
	ts, owner := securedServer(t, func(s *api.Server) {
		panel = s
		s.LoginLimiter = ratelimit.New(1000, time.Minute)
		s.DeviceLimiter = ratelimit.New(1000, time.Minute)
		s.AuthIPLimiter = ratelimit.New(1000, time.Minute)
		s.SensitiveAuthLimiter = ratelimit.New(1000, time.Minute)
	})
	setupAdmin(t, ts.URL, owner)
	step := alignToStep(t)
	secret := enrollTOTP(t, ts.URL, owner, step-1)
	login := func(c *http.Client, password, code string) int {
		r := post(t, c, ts.URL+"/api/login", map[string]string{"username": "admin", "password": password, "code": code})
		r.Body.Close()
		return r.StatusCode
	}
	right := codeForStep(t, secret, step)
	wrong := "000000"
	for wrong == right || wrong == codeForStep(t, secret, step-1) || wrong == codeForStep(t, secret, step+1) {
		wrong = "1" + wrong[1:]
	}

	stranger := browser()
	n := 0
	for ; n < 120 && login(stranger, "supersecret", wrong) == http.StatusUnauthorized; n++ {
	}
	if n < 10 || n > 100 {
		t.Fatalf("%d wrong codes are taken from new browsers, want a few tens", n)
	}
	if code := login(browser(), "supersecret", right); code != http.StatusTooManyRequests {
		t.Errorf("a new browser with the right code = %d, want 429", code)
	}
	// The owner's browser counts on its own, and the log says what went on.
	if code := login(owner, "supersecret", right); code != http.StatusOK {
		t.Errorf("the owner's browser = %d, want 200", code)
	}
	log, err := panel.Store.ListAudit(0, 200)
	if err != nil {
		t.Fatal(err)
	}
	said := 0
	for _, e := range log {
		if e.Action == "2fa.failed" && strings.Contains(e.Detail, "admin") {
			said++
		}
	}
	if said != n {
		t.Errorf("%d wrong codes in the log, want %d", said, n)
	}
	// A new password is one the others do not have: the count starts afresh.
	// Set as a mail's link does, without a code.
	setPassword := func(password string) {
		t.Helper()
		u, err := panel.Store.GetUserByUsername("admin")
		if err != nil {
			t.Fatal(err)
		}
		hash, err := auth.HashPassword(password)
		if err != nil {
			t.Fatal(err)
		}
		if err := panel.Store.ResetUserPassword(u.ID, hash, u.PasswordHash); err != nil {
			t.Fatal(err)
		}
	}
	setPassword("brandnewsecret")
	if code := login(browser(), "brandnewsecret", wrong); code != http.StatusUnauthorized {
		t.Errorf("a new browser after a new password = %d, want 401", code)
	}
	// Up to a point: passwords can be changed again and again by mail.
	password, taken := "brandnewsecret", n+1
	for i := 0; i < 5; i++ {
		for login(stranger, password, wrong) == http.StatusUnauthorized {
			taken++
		}
		next := "newsecret-" + itoa(uint(i))
		setPassword(next)
		password = next
	}
	if taken > 100 {
		t.Errorf("%d wrong codes taken across new passwords, want 100 at most", taken)
	}
}
