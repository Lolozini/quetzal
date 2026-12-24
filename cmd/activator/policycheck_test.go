package main

import (
	"errors"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/reconciler"
)

// A plugin that fences a pod a moment after it started lets the first dials
// through, one that sets up its network as late stops them, and one lost packet
// is not a policy: only what holds counts.
func TestPolicyCheckBelievesWhatLasts(t *testing.T) {
	stopped := errors.New("i/o timeout")
	for name, c := range map[string]struct {
		dial     func(n int) error
		enforced bool
	}{
		"never stopped":     {func(int) error { return nil }, false},
		"stopped at once":   {func(int) error { return stopped }, true},
		"stopped late":      {func(n int) error { return map[bool]error{true: stopped}[n > 5] }, true},
		"no network yet":    {func(n int) error { return map[bool]error{true: stopped}[n <= 8] }, false},
		"one dial was lost": {func(n int) error { return map[bool]error{true: stopped}[n == 2] }, false},
		"every other is":    {func(n int) error { return map[bool]error{true: stopped}[n%2 == 0] }, false},
	} {
		n := 0
		got := policyCheck{window: 60 * time.Millisecond, every: 2 * time.Millisecond, blocked: 3, dial: func() error {
			n++
			return c.dial(n)
		}}.enforced()
		if got != c.enforced {
			t.Errorf("%s: enforced = %v after %d dials", name, got, n)
		}
	}
}

// The controller starts the check and reads it by these words.
func TestPolicyCheckSpeaksTheControllersWords(t *testing.T) {
	if policyCheckMode != reconciler.PolicyCheckMode || policyCheckBlocked != reconciler.PolicyCheckBlocked || policyCheckOpen != reconciler.PolicyCheckOpen {
		t.Error("the activator and the controller disagree on the check's words")
	}
}
