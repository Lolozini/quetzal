package api

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	s := &Server{}

	r := httptest.NewRequest("POST", "/x", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 5.6.7.8")

	// Untrusted: X-Forwarded-For is ignored (spoofable), use the socket address.
	if got := s.clientIP(r); got != "10.0.0.1" {
		t.Errorf("untrusted clientIP = %q, want 10.0.0.1", got)
	}

	// Trusted single-hop proxy: the real client is the RIGHTMOST entry (the one
	// the trusted proxy appended); a client-supplied leftmost value is ignored.
	s.TrustProxy = true
	if got := s.clientIP(r); got != "5.6.7.8" {
		t.Errorf("trusted clientIP = %q, want 5.6.7.8 (rightmost, not the spoofable leftmost)", got)
	}

	// Trusted with a single XFF value.
	r.Header.Set("X-Forwarded-For", "9.9.9.9")
	if got := s.clientIP(r); got != "9.9.9.9" {
		t.Errorf("single XFF = %q, want 9.9.9.9", got)
	}

	// Trusted, proxy adds its own header line (HAProxy "option forwardfor")
	// after a client-supplied one: the client's line is ignored.
	r.Header.Del("X-Forwarded-For")
	r.Header.Add("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
	r.Header.Add("X-Forwarded-For", "7.7.7.7")
	if got := s.clientIP(r); got != "7.7.7.7" {
		t.Errorf("multi-line XFF = %q, want 7.7.7.7 (the proxy's last line, not the client's first)", got)
	}

	// Trusted but no XFF: fall back to the socket address (host only).
	r.Header.Del("X-Forwarded-For")
	if got := s.clientIP(r); got != "10.0.0.1" {
		t.Errorf("no XFF clientIP = %q, want 10.0.0.1", got)
	}
}

// Behind a proxy in front of the ingress, the client is as many entries from the
// right as there are proxies.
func TestClientIPBehindSeveralProxies(t *testing.T) {
	s := &Server{TrustProxy: true, TrustedHops: 2}
	for _, c := range []struct {
		lines []string
		want  string
	}{
		{[]string{"9.9.9.9, 5.6.7.8, 10.0.0.1"}, "5.6.7.8"},
		{[]string{"9.9.9.9", "5.6.7.8", "10.0.0.1"}, "5.6.7.8"},
		{[]string{"5.6.7.8, 10.0.0.1, "}, "5.6.7.8"},
		{[]string{"5.6.7.8"}, "5.6.7.8"},
		{nil, "10.9.8.7"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "10.9.8.7:1234"
		for _, l := range c.lines {
			r.Header.Add("X-Forwarded-For", l)
		}
		if got := s.clientIP(r); got != c.want {
			t.Errorf("%q: %s, want %s", c.lines, got, c.want)
		}
	}
}
