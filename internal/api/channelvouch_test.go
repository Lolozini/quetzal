package api_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// A server's channel is served as long as whoever chose where it sends may
// change the server's settings, and again once someone who may has saved it.
func TestAChannelFollowsTheRightsOfWhoSetItUp(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	rig := newChannelRig(t, ts.URL, admin)
	on := map[string]any{"serverId": rig.server.ID}
	_, _, bobs := rig.create(t, rig.bob, on)
	_, _, alices := rig.create(t, rig.alice, on)
	_, _, admins := rig.create(t, rig.admin, on)
	check := func(when string, want map[uint]bool) {
		t.Helper()
		for id, w := range want {
			c, err := st.GetChannel(id)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := st.ChannelStillVouchedFor(c); err != nil || got != w {
				t.Errorf("%s: channel %d served = %v (%v), want %v", when, id, got, err, w)
			}
		}
	}
	patch := func(c *http.Client, id uint, body map[string]any) {
		t.Helper()
		r := doPatch(t, c, fmt.Sprintf("%s/%d", rig.url, id), body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("update = %d", r.StatusCode)
		}
	}
	access := func(perms ...string) {
		t.Helper()
		if r := post(t, rig.alice, ts.URL+"/api/servers/"+itoa(rig.server.ID)+"/access", map[string]any{"username": "bob", "permissions": perms}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("access = %d", r.StatusCode)
		}
	}
	check("at first", map[uint]bool{bobs: true, alices: true, admins: true})

	// Renamed by the owner, or saved from the panel's form, which sends every
	// setting but the masked ones, it still sends where bob chose.
	patch(rig.alice, bobs, map[string]any{"name": "renamed"})
	patch(rig.alice, bobs, map[string]any{"name": "renamed", "config": map[string]string{}})
	patch(rig.alice, bobs, map[string]any{"config": map[string]string{"secret": "s"}})
	access(models.PermView)
	check("bob has lost the settings", map[uint]bool{bobs: false, alices: true, admins: true})
	access(models.PermSettings)
	check("bob has them again", map[uint]bool{bobs: true})

	bob, err := st.GetUserByUsername("bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeAccess(rig.server.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	check("bob is out", map[uint]bool{bobs: false})
	patch(rig.alice, bobs, map[string]any{"name": "renamed again"})
	check("alice renamed it", map[uint]bool{bobs: false})
	patch(rig.alice, bobs, map[string]any{"enabled": true})
	check("alice took it over", map[uint]bool{bobs: true})

	// Whoever sends it elsewhere answers for it from then on.
	access(models.PermSettings)
	patch(rig.bob, alices, map[string]any{"config": map[string]string{"url": "https://hooks.example.com/bob"}})
	access(models.PermView)
	check("bob moved alice's, and lost the settings", map[uint]bool{alices: false, bobs: true})

	// One from before the author was recorded is left as it is.
	if err := st.DB().Model(&models.NotificationChannel{}).Where("id = ?", bobs).Update("set_by_id", 0).Error; err != nil {
		t.Fatal(err)
	}
	check("no author", map[uint]bool{bobs: true})
}

// An update is judged once its body is there, however long that takes: by the
// rights and over the channel of that moment.
func TestAChannelUpdateIsJudgedWhenItIsWhole(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	rig := newChannelRig(t, ts.URL, admin)
	_, _, id := rig.create(t, rig.bob, map[string]any{"serverId": rig.server.ID})

	body, w := io.Pipe()
	req, _ := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/%d", rig.url, id), body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", ts.URL)
	status := make(chan int, 1)
	go func() {
		r, err := rig.bob.Do(req)
		if err != nil {
			t.Error(err)
			status <- 0
			return
		}
		r.Body.Close()
		status <- r.StatusCode
	}()
	if _, err := io.WriteString(w, `{"config": {"url": "https://hooks.example.com/q", `); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // the handler is waiting for the rest
	bob, err := st.GetUserByUsername("bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeAccess(rig.server.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, `"secret": "s"}}`)
	w.Close()
	if got := <-status; got != http.StatusNotFound {
		t.Errorf("an update finished after the access was withdrawn = %d, want 404", got)
	}
}

// Settings are written over the ones they were worked out from.
func TestAChannelsSettingsAreNotWrittenOverOthers(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	rig := newChannelRig(t, ts.URL, admin)
	_, _, id := rig.create(t, rig.alice, map[string]any{"serverId": rig.server.ID})
	first, err := st.GetChannel(id)
	if err != nil {
		t.Fatal(err)
	}
	second := *first
	if err := st.UpdateChannel(first, map[string]string{"url": "https://hooks.example.com/1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateChannel(&second, map[string]string{"url": "https://hooks.example.com/2"}); !errors.Is(err, store.ErrChannelChanged) {
		t.Errorf("a second update from the same reading = %v, want ErrChannelChanged", err)
	}
	if err := st.UpdateChannel(&second, nil); !errors.Is(err, store.ErrChannelChanged) {
		t.Errorf("answering for settings read before they changed = %v, want ErrChannelChanged", err)
	}
	second.SetByID = 0
	if err := st.UpdateChannel(&second, nil); err != nil {
		t.Errorf("an update that leaves the settings = %v", err)
	}
	c, _ := st.GetChannel(id)
	if cfg, _ := st.ChannelConfig(c); cfg["url"] != "https://hooks.example.com/1" {
		t.Errorf("the settings are %v, want the first update's", cfg)
	}
}
