package api_test

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

func portList(numbers ...int) []map[string]any {
	out := make([]map[string]any, 0, len(numbers))
	for i, n := range numbers {
		out = append(out, map[string]any{"port": n, "protocol": "TCP", "primary": i == 0})
	}
	return out
}

func heldNodePorts(t *testing.T, st *store.Store, serverID uint) int64 {
	t.Helper()
	var n int64
	if err := st.DB().Model(&models.PortAllocation{}).Where("server_id = ?", serverID).Count(&n).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// A PATCH that the pool refused had already given back the server's old node
// ports and kept the new ones it had drawn: the server still published its old
// number, now free for the next server, while entries it did not use held the
// pool. A refused change now changes nothing.
func TestARefusedPortChangeKeepsTheServersNodePorts(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	apiSrv.NodePortMin, apiSrv.NodePortMax = 30000, 30002
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	r := post(t, admin, ts.URL+"/api/servers", map[string]any{
		"name": "a", "template": "generic-process", "ports": portList(25565),
		"expose": map[string]string{"type": "NodePort"},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	var a struct {
		ID    uint
		Ports []struct{ NodePort int32 }
	}
	json.NewDecoder(r.Body).Decode(&a)
	r.Body.Close()
	before := a.Ports[0].NodePort

	// Four numbers do not fit in a pool of three.
	resp := doPatch(t, admin, ts.URL+"/api/servers/"+itoa(a.ID), map[string]any{"ports": portList(1001, 1002, 1003, 1004)})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("patch = %d, want 409", resp.StatusCode)
	}
	var after struct{ Ports []struct{ NodePort int32 } }
	getJSON(t, admin, ts.URL+"/api/servers/"+itoa(a.ID), &after)
	if len(after.Ports) != 1 || after.Ports[0].NodePort != before {
		t.Fatalf("ports after the refused change = %+v, want the old node port %d", after.Ports, before)
	}
	if n := heldNodePorts(t, st, a.ID); n != 1 {
		t.Errorf("server holds %d pool entries after the refused change, want 1", n)
	}
	// The two other entries are still free for another server.
	r = post(t, admin, ts.URL+"/api/servers", map[string]any{
		"name": "b", "template": "generic-process", "ports": portList(27015, 27016),
		"expose": map[string]string{"type": "NodePort"},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Errorf("second server = %d, want 201: the refused change kept pool entries", r.StatusCode)
	}
}

// Each PATCH gave back the ports it had read and drew new ones, then wrote its
// list: requests sent together each left the entries of the list another one
// overwrote held, with nothing to give them back.
func TestConcurrentPortChangesLeaveNoNodePortHeld(t *testing.T) {
	ts, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	r := post(t, admin, ts.URL+"/api/servers", map[string]any{
		"name": "a", "template": "generic-process", "ports": portList(25565),
		"expose": map[string]string{"type": "NodePort"},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	var a struct{ ID uint }
	json.NewDecoder(r.Body).Decode(&a)
	r.Body.Close()
	url := ts.URL + "/api/servers/" + itoa(a.ID)

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			base := 2000 + i*10
			resp := doPatch(t, admin, url, map[string]any{"ports": portList(base, base+1, base+2)})
			resp.Body.Close()
		}(i)
	}
	wg.Wait()

	var after struct{ Ports []struct{ NodePort int32 } }
	getJSON(t, admin, url, &after)
	if n := heldNodePorts(t, st, a.ID); n != int64(len(after.Ports)) {
		t.Errorf("server holds %d pool entries for %d ports", n, len(after.Ports))
	}
}

// A tenant's server took as many node ports as its list had numbers, so one
// list of thousands emptied the pool that every server shares.
func TestATenantServerHasAtMost32PortNumbers(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, ts.URL, map[string]any{"username": "tina", "password": "tinapw1234"})
	tina := loginAs(t, ts.URL, "tina", "tinapw1234")

	numbers := func(n int) []int {
		out := make([]int, n)
		for i := range out {
			out[i] = 20000 + i
		}
		return out
	}
	create := func(c *http.Client, name string, n int) (int, uint) {
		t.Helper()
		r := post(t, c, ts.URL+"/api/servers", map[string]any{
			"name": name, "template": "generic-process", "memory": "512Mi", "ports": portList(numbers(n)...),
		})
		defer r.Body.Close()
		var s struct{ ID uint }
		json.NewDecoder(r.Body).Decode(&s)
		return r.StatusCode, s.ID
	}
	if code, _ := create(tina, "big", 33); code != http.StatusForbidden {
		t.Errorf("tenant server with 33 port numbers = %d, want 403", code)
	}
	code, id := create(tina, "ok", 32)
	if code != http.StatusCreated {
		t.Fatalf("tenant server with 32 port numbers = %d, want 201", code)
	}
	// TCP and UDP on one number are one node port.
	both := portList(numbers(32)...)
	both = append(both, map[string]any{"port": 20000, "protocol": "UDP"})
	resp := doPatch(t, tina, ts.URL+"/api/servers/"+itoa(id), map[string]any{"ports": both})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("tenant adding UDP to a number it has = %d, want 200", resp.StatusCode)
	}
	resp = doPatch(t, tina, ts.URL+"/api/servers/"+itoa(id), map[string]any{"ports": portList(numbers(33)...)})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("tenant patching to 33 port numbers = %d, want 403", resp.StatusCode)
	}

	// An administrator may give a server more, and its tenant may still edit it.
	code, big := create(admin, "admin-big", 40)
	if code != http.StatusCreated {
		t.Fatalf("admin server with 40 port numbers = %d, want 201", code)
	}
	var tinaUser models.User
	if err := st.DB().Where("username = ?", "tina").First(&tinaUser).Error; err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if err := st.DB().Model(&models.Server{}).Where("id = ?", big).Update("owner_id", tinaUser.ID).Error; err != nil {
		t.Fatalf("hand over: %v", err)
	}
	resp = doPatch(t, tina, ts.URL+"/api/servers/"+itoa(big), map[string]any{"ports": portList(numbers(39)...)})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("tenant trimming an admin's 40-number server to 39 = %d, want 200", resp.StatusCode)
	}
}
