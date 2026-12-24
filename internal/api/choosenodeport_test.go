package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

func TestAnAdministratorChoosesANodePort(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	apiSrv.NodePortMin, apiSrv.NodePortMax = 30000, 30010
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")

	create := func(c *http.Client, name string, numbers ...int) uint {
		t.Helper()
		r := post(t, c, ts.URL+"/api/servers", map[string]any{
			"name": name, "template": "generic-process", "memory": "512Mi", "ports": portList(numbers...),
			"expose": map[string]string{"type": "NodePort"},
		})
		defer r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d", name, r.StatusCode)
		}
		var s struct{ ID uint }
		json.NewDecoder(r.Body).Decode(&s)
		return s.ID
	}
	patch := func(c *http.Client, id uint, body map[string]any, status int, code string) {
		t.Helper()
		resp := doPatch(t, c, ts.URL+"/api/servers/"+itoa(id), body)
		defer resp.Body.Close()
		var e struct{ Code string }
		json.NewDecoder(resp.Body).Decode(&e)
		if resp.StatusCode != status || (code != "" && e.Code != code) {
			t.Errorf("PATCH %v = %d %q, want %d %q", body, resp.StatusCode, e.Code, status, code)
		}
	}
	nodePorts := func(id uint) (out []int32) {
		t.Helper()
		var s struct{ Ports []struct{ NodePort int32 } }
		getJSON(t, admin, ts.URL+"/api/servers/"+itoa(id), &s)
		for _, p := range s.Ports {
			out = append(out, p.NodePort)
		}
		return out
	}
	choose := func(port string, nodePort int) map[string]any {
		return map[string]any{"nodePorts": map[string]int{port: nodePort}}
	}

	hers := create(alice, "hers", 25565, 25575)
	patch(admin, hers, map[string]any{"nodePorts": map[string]int{"25565": 30004, "25575": 30005}}, http.StatusOK, "")
	if got := nodePorts(hers); len(got) != 2 || got[0] != 30004 || got[1] != 30005 {
		t.Fatalf("node ports = %v, want 30004 and 30005", got)
	}
	audit, err := st.ListAuditForServer(hers, 0, 10)
	if err != nil || len(audit) == 0 || !strings.Contains(audit[0].Detail, "25565->30004 25575->30005") {
		t.Errorf("audit = %+v, %v, want the ports chosen", audit, err)
	}
	// The panel shows the activity from the notes: they say it too.
	if len(audit) > 0 && (len(audit[0].Notes) != 1 || !strings.Contains(fmt.Sprint(audit[0].Notes[0].Params["nodePorts"]), "25565->30004")) {
		t.Errorf("notes = %+v, want the ports chosen", audit[0].Notes)
	}

	// Its owner may not, not even the one it has.
	patch(alice, hers, choose("25565", 30006), http.StatusForbidden, "node_ports_admin_only")
	patch(admin, hers, choose("25565", 29999), http.StatusBadRequest, "node_port_out_of_range")
	patch(admin, hers, choose("25565", 30011), http.StatusBadRequest, "node_port_out_of_range")
	patch(admin, hers, choose("1234", 30006), http.StatusBadRequest, "node_port_unknown_port")

	// An administrator of something else is an owner like any other here; the
	// one of the servers chooses, on a server that is not theirs too.
	for name, perm := range map[string]string{"ursula": models.AdminPermUsers, "sam": models.AdminPermServers} {
		role := createRole(t, admin, ts.URL, name+"s", []string{perm, models.AdminPermClusters, models.AdminPermTemplates})
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw1234"})
		id := userID(t, admin, ts.URL, name)
		if r := setUserRole(t, admin, ts.URL, id, &role); r.StatusCode != http.StatusOK {
			t.Fatalf("give %s a role = %d", name, r.StatusCode)
		}
	}
	ursula, sam := loginAs(t, ts.URL, "ursula", "ursulapw1234"), loginAs(t, ts.URL, "sam", "sampw1234")
	ursulas := create(ursula, "ursulas", 7777)
	patch(ursula, ursulas, choose("7777", 30007), http.StatusForbidden, "node_ports_admin_only")
	// Its port was drawn at random: out of the way of those chosen below.
	patch(admin, ursulas, choose("7777", 30007), http.StatusOK, "")
	patch(sam, hers, choose("25575", 30008), http.StatusOK, "")
	patch(sam, hers, choose("25575", 30005), http.StatusOK, "")

	other := create(admin, "other", 27015)
	patch(admin, other, choose("27015", 30004), http.StatusConflict, "node_port_taken")
	patch(admin, other, map[string]any{"expose": map[string]string{"type": "ClusterIP"}, "nodePorts": map[string]int{"27015": 30006}},
		http.StatusBadRequest, "node_ports_unused")

	// None of the refusals moved anything, and the ends of the range are in it.
	if got := nodePorts(hers); got[0] != 30004 || got[1] != 30005 {
		t.Errorf("node ports after the refusals = %v, want 30004 and 30005", got)
	}
	patch(admin, other, choose("27015", 30000), http.StatusOK, "")
	patch(admin, other, choose("27015", 30010), http.StatusOK, "")
	if got := nodePorts(other); got[0] != 30010 {
		t.Errorf("node port = %v, want 30010", got)
	}
}
