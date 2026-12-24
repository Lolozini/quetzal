package main

import (
	"log"
	"net"
	"os"
	"time"
)

// The same as reconciler.PolicyCheckMode and what it reads, whose package this
// small binary does not pull in.
const (
	policyCheckMode    = "policy-check"
	policyCheckBlocked = "blocked"
	policyCheckOpen    = "open"
)

// policyCheck dials a place its pod's NetworkPolicy denies it, and says whether
// that policy is applied (see CheckNetworkPolicies in internal/reconciler).
//
// Some network plugins fence a pod in a few seconds after it started, and some
// give it its network that late: neither a dial that gets through nor one that
// does not says anything at first. It is the dials at the end of the window that
// count.
type policyCheck struct {
	dial    func() error
	window  time.Duration // how long the network is given to settle
	every   time.Duration
	blocked int // dials stopped in a row that settle it
}

// enforced reports whether the dials are stopped once the window is over.
func (c policyCheck) enforced() bool {
	stopped := 0
	for end := time.Now().Add(c.window); ; time.Sleep(c.every) {
		if c.dial() != nil {
			if stopped++; stopped >= c.blocked && time.Now().After(end) {
				return true
			}
			continue
		}
		stopped = 0
		if time.Now().After(end) {
			return false
		}
	}
}

func runPolicyCheck() {
	// Set by the kubelet in every pod: the API server's Service.
	addr := net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))
	if addr == ":" {
		log.Fatal("policy check: KUBERNETES_SERVICE_HOST is not set")
	}
	c := policyCheck{window: 45 * time.Second, every: 2 * time.Second, blocked: 3, dial: func() error {
		conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err == nil {
			conn.Close()
		}
		return err
	}}
	said := policyCheckBlocked
	if !c.enforced() {
		said = policyCheckOpen
	}
	log.Printf("policy check: %s to %s", said, addr)
	if err := os.WriteFile("/dev/termination-log", []byte(said), 0o600); err != nil {
		log.Fatalf("policy check: %v", err)
	}
}
