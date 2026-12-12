package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/totp"
)

func freshClient() (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	return &http.Client{Jar: jar}, err
}

func code(t *testing.T, secret string) string {
	t.Helper()
	c, err := totp.Code(secret, time.Now())
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	return c
}

func TestTwoFactorEnrollmentAndLogin(t *testing.T) {
	ts, admin, _ := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	// Enrolling spends a time step, so the login below has to use another one.
	// See TestTOTPCodeCannotBeReplayed for why a code is single-use.
	step := alignToStep(t)

	// Enroll: setup returns a secret, enable confirms with a code.
	r := post(t, admin, ts.URL+"/api/me/2fa/setup", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("setup = %d", r.StatusCode)
	}
	var setup struct{ Secret, URI string }
	json.NewDecoder(r.Body).Decode(&setup)
	r.Body.Close()
	if setup.Secret == "" || setup.URI == "" {
		t.Fatal("setup must return a secret and otpauth URI")
	}

	// A wrong code is rejected; the right code enables 2FA and returns recovery codes.
	if r := post(t, admin, ts.URL+"/api/me/2fa/enable", map[string]string{"code": "000000", "password": "supersecret"}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("enable with bad code = %d, want 400", r.StatusCode)
	}
	r = post(t, admin, ts.URL+"/api/me/2fa/enable", map[string]string{"code": codeForStep(t, setup.Secret, step), "password": "supersecret"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("enable = %d", r.StatusCode)
	}
	var enabled struct{ RecoveryCodes []string }
	json.NewDecoder(r.Body).Decode(&enabled)
	r.Body.Close()
	if len(enabled.RecoveryCodes) != 10 {
		t.Fatalf("want 10 recovery codes, got %d", len(enabled.RecoveryCodes))
	}

	// /api/me reflects the enabled state.
	var me struct {
		ID               uint
		TwoFactorEnabled bool
	}
	getJSON(t, admin, ts.URL+"/api/me", &me)
	if !me.TwoFactorEnabled {
		t.Error("/api/me should report twoFactorEnabled=true")
	}

	// A fresh client: password alone yields a challenge, not a session.
	fresh, _ := freshClient()
	r = post(t, fresh, ts.URL+"/api/login", map[string]string{"username": "admin", "password": "supersecret"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("login step 1 = %d", r.StatusCode)
	}
	var chal map[string]bool
	json.NewDecoder(r.Body).Decode(&chal)
	r.Body.Close()
	if !chal["twoFactorRequired"] {
		t.Fatal("login without code should return twoFactorRequired")
	}
	if r, _ := fresh.Get(ts.URL + "/api/me"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("no session should exist after step 1, /me = %d", r.StatusCode)
	}

	// Wrong code -> 401; correct TOTP -> session.
	if r := post(t, fresh, ts.URL+"/api/login", map[string]string{"username": "admin", "password": "supersecret", "code": "000000"}); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("login with bad code = %d, want 401", r.StatusCode)
	}
	if r := post(t, fresh, ts.URL+"/api/login", map[string]string{"username": "admin", "password": "supersecret", "code": codeForStep(t, setup.Secret, step+1)}); r.StatusCode != http.StatusOK {
		t.Fatalf("login with TOTP = %d", r.StatusCode)
	}
	if r, _ := fresh.Get(ts.URL + "/api/me"); r.StatusCode != http.StatusOK {
		t.Errorf("session should exist after TOTP login, /me = %d", r.StatusCode)
	}

	// A recovery code logs in once and is then consumed.
	rc, _ := freshClient()
	if r := post(t, rc, ts.URL+"/api/login", map[string]string{"username": "admin", "password": "supersecret", "code": enabled.RecoveryCodes[0]}); r.StatusCode != http.StatusOK {
		t.Fatalf("recovery-code login = %d", r.StatusCode)
	}
	rc2, _ := freshClient()
	if r := post(t, rc2, ts.URL+"/api/login", map[string]string{"username": "admin", "password": "supersecret", "code": enabled.RecoveryCodes[0]}); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("reusing a recovery code = %d, want 401", r.StatusCode)
	}
}

// Turning two-factor on decides who can sign in, so it asks for the password: a
// stolen session that could enrol its own authenticator would lock the owner
// out, and the owner's password reset does not clear a second factor.
func TestTwoFactorEnableNeedsPassword(t *testing.T) {
	ts, admin, _ := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	step := alignToStep(t)

	r := post(t, admin, ts.URL+"/api/me/2fa/setup", nil)
	var setup struct{ Secret string }
	json.NewDecoder(r.Body).Decode(&setup)
	r.Body.Close()
	if setup.Secret == "" {
		t.Fatal("setup returned no secret")
	}
	valid := codeForStep(t, setup.Secret, step)

	// The session and a right code are not enough without the right password.
	for _, body := range []map[string]string{
		{"code": valid},
		{"code": valid, "password": "not-the-password"},
	} {
		r := post(t, admin, ts.URL+"/api/me/2fa/enable", body)
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("enable with password %q = %d, want 401", body["password"], r.StatusCode)
		}
	}
	var me struct{ TwoFactorEnabled bool }
	getJSON(t, admin, ts.URL+"/api/me", &me)
	if me.TwoFactorEnabled {
		t.Fatal("two-factor was turned on without the password")
	}
	// The owner still signs in with the password alone.
	fresh, _ := freshClient()
	r = post(t, fresh, ts.URL+"/api/login", map[string]string{"username": "admin", "password": "supersecret"})
	var chal map[string]bool
	json.NewDecoder(r.Body).Decode(&chal)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || chal["twoFactorRequired"] {
		t.Fatalf("password login after refused enrolment = %d, twoFactorRequired=%v", r.StatusCode, chal["twoFactorRequired"])
	}

	// With the password the same code still enrols: a refused attempt did not spend it.
	r = post(t, admin, ts.URL+"/api/me/2fa/enable", map[string]string{"code": valid, "password": "supersecret"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("enable with the password = %d, want 200", r.StatusCode)
	}
	getJSON(t, admin, ts.URL+"/api/me", &me)
	if !me.TwoFactorEnabled {
		t.Error("/api/me should report twoFactorEnabled=true")
	}
}

func TestTwoFactorAdminReset(t *testing.T) {
	ts, admin, _ := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	var me struct{ ID uint }
	getJSON(t, admin, ts.URL+"/api/me", &me)

	// Bob enrolls.
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	var bobMe struct{ ID uint }
	getJSON(t, bob, ts.URL+"/api/me", &bobMe)
	r := post(t, bob, ts.URL+"/api/me/2fa/setup", nil)
	var setup struct{ Secret string }
	json.NewDecoder(r.Body).Decode(&setup)
	r.Body.Close()
	post(t, bob, ts.URL+"/api/me/2fa/enable", map[string]string{"code": code(t, setup.Secret), "password": "bobpw1234"})

	// A non-admin cannot reset anyone's.
	if r := post(t, bob, ts.URL+"/api/users/"+itoa(me.ID)+"/2fa/disable", nil); r.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin reset = %d, want 403", r.StatusCode)
	}

	// Admin reset clears Bob's 2FA; password-only login works again.
	if r := post(t, admin, ts.URL+"/api/users/"+itoa(bobMe.ID)+"/2fa/disable", nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("admin reset = %d", r.StatusCode)
	}
	fresh, _ := freshClient()
	if r := post(t, fresh, ts.URL+"/api/login", map[string]string{"username": "bob", "password": "bobpw1234"}); r.StatusCode != http.StatusOK {
		t.Fatalf("post-reset login = %d", r.StatusCode)
	}
	if r, _ := fresh.Get(ts.URL + "/api/me"); r.StatusCode != http.StatusOK {
		t.Errorf("password-only login should now create a session, /me = %d", r.StatusCode)
	}
}
