package store

import (
	"errors"
	"sync"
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

// Several requests at once for one node port: it goes to one server, the
// others are told it is taken and keep the port they had. On PostgreSQL the
// transactions run side by side, and the pool's lock is what orders them:
// without it the unique index fails the losers, with an error that is not
// ErrNodePortTaken, and the API answers 500.
func TestOneNodePortChosenAtOnceGoesToOneServer(t *testing.T) {
	st := newTestStore(t)
	const lo, hi = 30100, 30140
	const servers, wanted = 8, int32(30140)
	expose := models.Expose{Type: models.ExposeNodePort}
	ports := []models.PortSpec{{Port: 25565, Protocol: "TCP"}}
	before := map[uint]int32{}
	for id := uint(1); id <= servers; id++ {
		got, err := st.SetServerNetworking(id, expose, ports, true, map[int32]int32{25565: lo + int32(id)}, nil, lo, hi)
		if err != nil {
			t.Fatal(err)
		}
		before[id] = got[0].NodePort
	}
	errs := make([]error, 2*servers+1)
	var wg sync.WaitGroup
	for id := uint(1); id <= servers; id++ {
		wg.Go(func() {
			_, errs[id] = st.SetServerNetworking(id, expose, ports, true, map[int32]int32{25565: wanted}, nil, lo, hi)
		})
		// And as many servers created meanwhile, which draw theirs from the
		// rest of the range: one that drew the port wanted would have it rightly.
		wg.Go(func() {
			_, errs[servers+id] = st.SetServerNetworking(servers+id, expose, ports, true, nil, nil, lo, wanted-1)
		})
	}
	wg.Wait()
	var winner uint
	for id := uint(1); id <= 2*servers; id++ {
		switch err := errs[id]; {
		case err == nil && id <= servers && winner != 0:
			t.Errorf("servers %d and %d both got node port %d", winner, id, wanted)
		case err == nil && id <= servers:
			winner = id
		case err != nil && (id > servers || !errors.Is(err, ErrNodePortTaken)):
			t.Errorf("server %d: %v, want the port or ErrNodePortTaken", id, err)
		}
	}
	if winner == 0 {
		t.Fatal("nobody got the node port")
	}
	var held []models.PortAllocation
	if err := st.DB().Order("server_id").Find(&held).Error; err != nil {
		t.Fatal(err)
	}
	if len(held) != 2*servers {
		t.Errorf("%d pool entries, want one for each of the %d servers", len(held), 2*servers)
	}
	for _, a := range held {
		want, had := before[a.ServerID]
		if a.ServerID == winner {
			want = wanted
		}
		if had && a.NodePort != want {
			t.Errorf("server %d has node port %d, want %d", a.ServerID, a.NodePort, want)
		}
	}
}
