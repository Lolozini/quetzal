package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestWakerDebounces(t *testing.T) {
	var calls int32
	base := time.Now()
	now := base
	w := &waker{
		cooldown: 15 * time.Second,
		post:     func(string) error { atomic.AddInt32(&calls, 1); return nil },
		now:      func() time.Time { return now },
	}

	// A burst within the cooldown window fires exactly once.
	for i := 0; i < 5; i++ {
		w.trigger("203.0.113.7")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("burst fired %d wakes, want 1", got)
	}

	// After the cooldown elapses, it can fire again.
	now = base.Add(20 * time.Second)
	w.trigger("203.0.113.7")
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("post-cooldown wakes = %d, want 2", got)
	}
}

func TestWakerRetriesAfterFailure(t *testing.T) {
	var calls int32
	now := time.Now()
	fail := true
	w := &waker{
		cooldown: 15 * time.Second,
		now:      func() time.Time { return now },
		post: func(string) error {
			atomic.AddInt32(&calls, 1)
			if fail {
				return errFakePost
			}
			return nil
		},
	}

	// A failed wake must not suppress retries within the cooldown window.
	w.trigger("203.0.113.7")
	w.trigger("203.0.113.7")
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("failed wake suppressed retry: calls = %d, want 2", got)
	}
	// Once it succeeds, the cooldown applies again.
	fail = false
	w.trigger("203.0.113.7")
	w.trigger("203.0.113.7")
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("post-success calls = %d, want 3 (cooldown should hold)", got)
	}
}

var errFakePost = fakeErr("post failed")

type fakeErr string

func (e fakeErr) Error() string { return string(e) }

func TestSplitPorts(t *testing.T) {
	got := splitPorts("25565, 25575 ,, 2456")
	want := []string{"25565", "25575", "2456"}
	if len(got) != len(want) {
		t.Fatalf("splitPorts = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("port[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// A panel that turns a callback away has not woken anything: it counts as a
// failure, which the next connection tries again.
func TestARefusedCallbackIsAFailure(t *testing.T) {
	status := http.StatusTooManyRequests
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	if err := postCallback(srv.URL, "s", "t", ""); err == nil {
		t.Error("a refused callback passed for a wake")
	}
	status = http.StatusNoContent
	if err := postCallback(srv.URL, "s", "t", ""); err != nil {
		t.Errorf("an accepted callback failed: %v", err)
	}
}

// An address the panel refuses holds nobody else back: not by the cooldown its
// call started, nor while that call is under way.
func TestARefusedAddressHoldsNobodyBack(t *testing.T) {
	base := time.Now()
	now := base
	var asked []string
	var w *waker
	w = &waker{
		cooldown: 15 * time.Second,
		now:      func() time.Time { return now },
		post: func(source string) error {
			asked = append(asked, source)
			if source != "scanner" {
				return nil
			}
			if len(asked) == 1 {
				w.trigger("early") // comes while the scanner's call is answered
			}
			return wakeLimited{time.Hour}
		},
	}
	if w.trigger("scanner") {
		t.Error("the refused address is told it may wake the server")
	}
	if want := []string{"scanner", "early"}; !slices.Equal(asked, want) {
		t.Fatalf("asked for %v, want %v", asked, want)
	}

	// Not asked for again, and no cooldown started, until its time is over.
	now = base.Add(20 * time.Second)
	if w.trigger("scanner") {
		t.Error("the refused address is told it may wake the server")
	}
	if !w.trigger("player") {
		t.Error("a player is told they may not")
	}
	now = base.Add(2 * time.Hour)
	w.trigger("scanner")
	w.trigger("another") // the moment after
	if want := []string{"scanner", "early", "player", "scanner", "another"}; !slices.Equal(asked, want) {
		t.Errorf("asked for %v, want %v", asked, want)
	}
}

func TestAWakerRemembersSoManyAddresses(t *testing.T) {
	now := time.Now()
	w := &waker{now: func() time.Time { return now }, post: func(string) error { return wakeLimited{time.Minute} }}
	for i := range maxSources + 50 {
		w.trigger(strconv.Itoa(i))
	}
	if len(w.refused) != maxSources {
		t.Errorf("%d addresses kept, want %d", len(w.refused), maxSources)
	}
	now = now.Add(time.Hour)
	w.trigger("new")
	if len(w.refused) != 1 {
		t.Errorf("%d addresses kept once theirs ran out, want 1", len(w.refused))
	}
}

// Only the panel's word about the address is about the address: its limit on
// the server's calls is not.
func TestPostCallbackTellsWhoIsLimited(t *testing.T) {
	code, got := "wake_limit_reached", ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = string(body)
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":"x","code":"`+code+`"}`)
	}))
	defer srv.Close()
	var limited wakeLimited
	if err := postCallback(srv.URL, "s", "t", "203.0.113.7"); !errors.As(err, &limited) || limited.wait != 90*time.Second {
		t.Errorf("limited address: %v", err)
	}
	if got != `{"slug":"s","source":"203.0.113.7","token":"t"}` {
		t.Errorf("sent %s", got)
	}
	code = "rate_limited"
	if err := postCallback(srv.URL, "s", "t", "203.0.113.7"); err == nil || errors.As(err, &limited) {
		t.Errorf("limited server: %v", err)
	}
}

// The panel's refusal holds for the rest of the address's hour, and the limit
// may be raised or removed before: the panel is asked again after a few
// minutes, where the players of an address stayed locked out for the hour.
func TestARefusalIsAskedAgainBeforeLong(t *testing.T) {
	now := time.Now()
	limited, asked := true, 0
	w := &waker{
		cooldown: 15 * time.Second,
		now:      func() time.Time { return now },
		post: func(string) error {
			if asked++; limited {
				return wakeLimited{time.Hour}
			}
			return nil
		},
	}
	if w.trigger("nat") || !w.refusing("nat") {
		t.Fatal("the refused address is told it may wake the server")
	}
	now = now.Add(refusalMemory - time.Second)
	if w.trigger("nat") || asked != 1 {
		t.Fatalf("asked %d times within %s, want once", asked, refusalMemory)
	}
	// The limit is removed in the panel.
	limited = false
	now = now.Add(2 * time.Second)
	if w.refusing("nat") || !w.trigger("nat") || asked != 2 {
		t.Errorf("after %s: asked %d times, want the panel asked again and its yes passed on", refusalMemory, asked)
	}
}
