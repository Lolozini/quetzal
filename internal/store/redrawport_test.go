package store

import (
	"errors"
	"testing"
)

func TestRedrawNodePort(t *testing.T) {
	st := newTestStore(t)
	const lo, hi = 30100, 30101
	draw := func(server uint, key string) int32 {
		t.Helper()
		p, err := st.AllocateNodePort(server, key, lo, hi)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := draw(1, "p1")
	second, err := st.RedrawNodePort(1, "p1", first, lo, hi)
	if err != nil || second == first {
		t.Fatalf("redraw of %d = %d, %v", first, second, err)
	}
	if p := draw(1, "p1"); p != second {
		t.Errorf("the port is on %d, want %d", p, second)
	}
	// The refused one is free again; a pool with no other changes nothing.
	if p := draw(2, "p1"); p != first {
		t.Errorf("server 2 drew %d, want %d", p, first)
	}
	if _, err := st.RedrawNodePort(2, "p1", first, lo, hi); !errors.Is(err, ErrNoFreeNodePort) {
		t.Errorf("redraw in a full pool: %v", err)
	}
	if p := draw(2, "p1"); p != first {
		t.Errorf("a refused redraw moved server 2 to %d", p)
	}
	// Another server's port, or one set aside already, is not given back.
	if _, err := st.RedrawNodePort(3, "p1", first, lo, hi+1); err != nil {
		t.Fatal(err)
	}
	if p := draw(2, "p1"); p != first {
		t.Errorf("server 2 lost its port to %d", p)
	}
}
