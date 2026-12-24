package ratelimit

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAllowBlocksAfterLimit(t *testing.T) {
	l := New(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("a") {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
	}
	if l.Allow("a") {
		t.Error("4th attempt should be blocked")
	}
	// A different key is independent.
	if !l.Allow("b") {
		t.Error("other key should be allowed")
	}
	if ra := l.RetryAfter("a"); ra <= 0 || ra > 60 {
		t.Errorf("RetryAfter = %d, want 1..60", ra)
	}
}

func TestResetClearsCounter(t *testing.T) {
	l := New(2, time.Minute)
	l.Allow("a")
	l.Allow("a")
	if l.Allow("a") {
		t.Fatal("should be blocked before reset")
	}
	l.Reset("a")
	if !l.Allow("a") {
		t.Error("should be allowed after reset")
	}
}

func TestWindowRollsOver(t *testing.T) {
	l := New(1, 20*time.Millisecond)
	if !l.Allow("a") {
		t.Fatal("first allowed")
	}
	if l.Allow("a") {
		t.Fatal("second blocked within window")
	}
	time.Sleep(30 * time.Millisecond)
	if !l.Allow("a") {
		t.Error("should be allowed after the window rolls over")
	}
}

func TestZeroLimitDisables(t *testing.T) {
	l := New(0, time.Minute)
	for i := 0; i < 100; i++ {
		if !l.Allow("a") {
			t.Fatal("limit<=0 must never block")
		}
	}
	var nilL *Limiter
	if !nilL.Allow("a") {
		t.Error("nil limiter must allow")
	}
}

func TestGCDropsExpired(t *testing.T) {
	l := New(1, 10*time.Millisecond)
	l.Allow("a")
	time.Sleep(20 * time.Millisecond)
	l.GC()
	l.mu.Lock()
	n := len(l.hits)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("GC should have dropped expired counters, %d remain", n)
	}
}

// keyRecorder is a Backend that keeps the keys it is handed and counts nothing.
type keyRecorder struct{ keys []string }

func (k *keyRecorder) RateAllow(key string, _ int, window time.Duration, now time.Time) (bool, time.Time, error) {
	k.keys = append(k.keys, key)
	return true, now.Add(window), nil
}
func (k *keyRecorder) RateReset(key string) error { k.keys = append(k.keys, key); return nil }
func (k *keyRecorder) RateGC(time.Time) error     { return nil }

// A login's username or a reset's identifier is what the client sent, up to a
// megabyte: the limiter keeps a bounded form of it, in memory and in storage,
// and still counts that key on its own.
func TestLongKeysAreKeptBounded(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	l := New(2, time.Minute)
	l.Allow(long)
	l.Allow(long)
	if l.Allow(long) {
		t.Error("a long key escaped its limit")
	}
	if ra := l.RetryAfter(long); ra <= 0 {
		t.Errorf("RetryAfter = %d for a blocked long key, want a positive wait", ra)
	}
	if !l.Allow(long + "y") {
		t.Error("another long key shares the first one's counter")
	}
	if !l.Allow("short") {
		t.Error("a short key shares a long key's counter")
	}
	l.mu.Lock()
	for k := range l.hits {
		if len(k) > 2*maxKeyLen {
			t.Errorf("the limiter keeps a %d-byte key in memory", len(k))
		}
	}
	l.mu.Unlock()
	l.Reset(long)
	if !l.Allow(long) {
		t.Error("a long key is still blocked after a reset")
	}

	rec := &keyRecorder{}
	shared := New(2, time.Minute).Share(rec, "login:")
	shared.Allow(long)
	shared.Reset(long)
	shared.Allow("alice")
	if len(rec.keys) != 3 {
		t.Fatalf("storage was handed %d keys, want 3", len(rec.keys))
	}
	for _, k := range rec.keys[:2] {
		if len(k) > 2*maxKeyLen {
			t.Errorf("storage was handed a %d-byte key", len(k))
		}
	}
	if rec.keys[0] != rec.keys[1] {
		t.Error("Reset cleared another key than the one Allow counted")
	}
	if rec.keys[2] != "login:alice" {
		t.Errorf("a short key reached storage as %q, want it as it came", rec.keys[2])
	}
	shared.mu.Lock()
	for k := range shared.hits {
		if len(k) > 2*maxKeyLen {
			t.Errorf("the shared limiter keeps a %d-byte key in memory", len(k))
		}
	}
	shared.mu.Unlock()
}

func TestAllowUpToHoldsAKeyToItsOwnLimit(t *testing.T) {
	l := New(60, time.Minute)
	got := []bool{l.AllowUpTo("a", 1), l.AllowUpTo("a", 1), l.AllowUpTo("b", 2), l.AllowUpTo("b", 2), l.AllowUpTo("b", 2), l.AllowUpTo("c", 0)}
	if want := []bool{true, false, true, true, false, true}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
