package store

import (
	"errors"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

func TestSetServerNetworkingTakesTheNodePortsChosen(t *testing.T) {
	st := newTestStore(t)
	const lo, hi = 30100, 30110
	ports := []models.PortSpec{
		{Port: 25565, Protocol: "TCP"}, {Port: 25565, Protocol: "UDP"}, {Port: 25575, Protocol: "TCP"},
	}
	set := func(id uint, chosen map[int32]int32) ([]models.PortSpec, error) {
		return st.SetServerNetworking(id, models.Expose{Type: models.ExposeNodePort}, ports, true, chosen, nil, lo, hi)
	}
	want := func(got []models.PortSpec, err error, game, rcon int32) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if got[0].NodePort != game || got[1].NodePort != game || got[2].NodePort != rcon {
			t.Fatalf("node ports = %d %d %d, want %d for both protocols and %d",
				got[0].NodePort, got[1].NodePort, got[2].NodePort, game, rcon)
		}
	}
	got, err := set(1, map[int32]int32{25565: 30105, 25575: 30106})
	want(got, err, 30105, 30106)
	// Kept by a later change that chooses nothing, or another port only.
	got, err = set(1, nil)
	want(got, err, 30105, 30106)
	got, err = set(1, map[int32]int32{25575: 30107})
	want(got, err, 30105, 30107)
	// Two ports of one server swap theirs.
	got, err = set(1, map[int32]int32{25565: 30107, 25575: 30105})
	want(got, err, 30107, 30105)

	// Another server's is refused, and the refusal moves neither.
	got, err = set(2, map[int32]int32{25565: 30100, 25575: 30101})
	want(got, err, 30100, 30101)
	if _, err := set(2, map[int32]int32{25565: 30102, 25575: 30105}); !errors.Is(err, ErrNodePortTaken) {
		t.Fatalf("choosing another server's node port: %v, want ErrNodePortTaken", err)
	}
	got, err = set(2, nil)
	want(got, err, 30100, 30101)
	got, err = set(1, nil)
	want(got, err, 30107, 30105)

	// One node port for two numbers is refused as well.
	if _, err := set(2, map[int32]int32{25565: 30103, 25575: 30103}); !errors.Is(err, ErrNodePortTaken) {
		t.Errorf("one node port for two ports: %v, want ErrNodePortTaken", err)
	}
}

// A port the cluster once refused stays set aside, as nothing says when it is
// let go of. An administrator who chooses it knows.
func TestANodePortSetAsideCanBeChosen(t *testing.T) {
	st := newTestStore(t)
	const lo, hi = 30100, 30110
	first, err := st.AllocateNodePort(1, NodePortKey(25565), lo, hi)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetAsideNodePort(1, NodePortKey(25565), first, lo, hi); err != nil {
		t.Fatal(err)
	}
	got, err := st.SetServerNetworking(1, models.Expose{Type: models.ExposeNodePort},
		[]models.PortSpec{{Port: 25565, Protocol: "TCP"}}, true, map[int32]int32{25565: first}, nil, lo, hi)
	if err != nil || got[0].NodePort != first {
		t.Fatalf("got %+v, %v, want node port %d", got, err, first)
	}
	var n int64
	st.DB().Model(&models.PortAllocation{}).Count(&n)
	if n != 1 {
		t.Errorf("%d pool entries, want the server's alone", n)
	}
}
