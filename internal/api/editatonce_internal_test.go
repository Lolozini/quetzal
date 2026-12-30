package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A request that changes several things at once and is refused for one of them
// changes none, whichever it is.
func TestARefusedEditChangesNothing(t *testing.T) {
	h, c := newUploadHarness(t)
	if err := h.st.DB().Exec("UPDATE users SET max_memory_mb = 1024, max_cpu_milli = 4000 WHERE username = 'alice'").Error; err != nil {
		t.Fatal(err)
	}
	about := strings.TrimSuffix(h.url, "/uploads")
	state := func() string {
		srv, err := h.st.GetServer(h.srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal([]any{srv.DisplayName, srv.Hibernation, srv.SFTP, srv.EULAAccepted, srv.Reaches, srv.Env, srv.Resources, srv.Image, srv.Startup, srv.Expose, srv.Ports})
		return string(b)
	}
	before := state()
	const good = `"name":"renamed","eulaAccepted":true,"sftp":{"enabled":true},"hibernation":{"enabled":true,"idleMinutes":30}`
	for name, bad := range map[string]string{
		"image":     `"image":"nobody/offers-this:1"`,
		"startup":   `"startup":"sleep 1"`,
		"links":     `"reaches":["unknown"]`,
		"ports":     `"ports":[{"name":"game","port":0}]`,
		"node port": `"nodePorts":{"25565":30001}`,
		"memory":    `"resources":{"memory":"lots"}`,
		"quota":     `"resources":{"memory":"64Gi","cpu":"1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			status, out := send(t, c, http.MethodPatch, about, []byte("{"+good+","+bad+"}"), "application/json")
			if status < 400 || status >= 500 {
				t.Fatalf("not refused: %d %v", status, out)
			}
			if now := state(); now != before {
				t.Errorf("refused (%v), and yet changed:\n%s\nwas\n%s", out["code"], now, before)
			}
		})
	}
	status, out := send(t, c, http.MethodPatch, about, []byte("{"+good+`,"resources":{"memory":"512Mi","cpu":"1"}}`), "application/json")
	srv, err := h.st.GetServer(h.srv.ID)
	if status != http.StatusOK || err != nil || srv.DisplayName != "renamed" || !srv.EULAAccepted || !srv.SFTP.Enabled || srv.Hibernation != (models.Hibernation{Enabled: true, IdleMinutes: 30}) || srv.Resources.Memory != "512Mi" {
		t.Errorf("a request that is accepted: %d %v, %v, %+v", status, out, err, srv)
	}
}

// A node port someone else took is only seen as the ports are saved: the limits
// of the same request then stay as they were too.
func TestATakenNodePortLeavesTheLimits(t *testing.T) {
	h, c := newUploadHarness(t)
	if err := h.st.DB().Exec("UPDATE users SET is_admin = ? WHERE username = 'alice'", true).Error; err != nil {
		t.Fatal(err)
	}
	other := &models.Server{TemplateID: h.srv.TemplateID, Slug: "other", Namespace: "quetzal-srv-other", OwnerID: h.srv.OwnerID, Image: h.srv.Image, DesiredState: models.StateStopped, Storage: h.srv.Storage}
	if err := h.st.CreateServer(other); err != nil {
		t.Fatal(err)
	}
	ports := []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP"}}
	if _, err := h.s.setServerNetworking(h.st, other.ID, models.Expose{Type: models.ExposeNodePort}, ports, map[int32]int32{25565: 30005}); err != nil {
		t.Fatal(err)
	}
	about := strings.TrimSuffix(h.url, "/uploads")
	edit := func(nodePort string) (int, any, *models.Server) {
		t.Helper()
		status, out := send(t, c, http.MethodPatch, about, []byte(`{"name":"renamed","resources":{"memory":"512Mi","cpu":"1"},"expose":{"type":"NodePort"},"ports":[{"name":"game","port":25565,"protocol":"TCP"}],"nodePorts":{"25565":`+nodePort+`}}`), "application/json")
		srv, err := h.st.GetServer(h.srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		return status, out["code"], srv
	}
	status, code, srv := edit("30005")
	if status != http.StatusConflict || code != "node_port_taken" {
		t.Fatalf("a node port already taken: %d %v", status, code)
	}
	if srv.Resources != h.srv.Resources || srv.DisplayName != h.srv.DisplayName || srv.Expose.Type != h.srv.Expose.Type {
		t.Errorf("refused, and yet changed: %+v %q %+v", srv.Resources, srv.DisplayName, srv.Expose)
	}
	status, code, srv = edit("30006")
	if status != http.StatusOK || srv.Resources.Memory != "512Mi" || srv.DisplayName != "renamed" || len(srv.Ports) != 1 || srv.Ports[0].NodePort != 30006 {
		t.Errorf("a free one: %d %v %+v %q %+v", status, code, srv.Resources, srv.DisplayName, srv.Ports)
	}
}
