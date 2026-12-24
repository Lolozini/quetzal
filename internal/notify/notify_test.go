package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// fakeStore implements notify.Store in memory.
type fakeStore struct {
	mu       sync.Mutex
	events   []models.Event
	channels []models.NotificationChannel
	settings map[string]string
	servers  map[uint][2]string // id -> {displayName, slug}
	results  []deliveryResult
	smtp     map[string]string // the panel's email settings
	members  map[uint][]string // server id -> its owner's and subusers' addresses
	owners   map[uint]uint     // server id -> its owner's account
	disowned map[uint]bool     // channels whose author lost the server's settings
	lease    struct {
		holder string
		until  time.Time
	}
	acquires int // calls to AcquireLease: what the lease costs the database
}

// AcquireLease and ReleaseLease give the fake the same semantics as the store's:
// free when expired or already the holder's.
func (f *fakeStore) AcquireLease(_ string, holder string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires++
	if f.lease.holder != holder && time.Now().Before(f.lease.until) {
		return false, nil
	}
	f.lease.holder, f.lease.until = holder, time.Now().Add(ttl)
	return true, nil
}

func (f *fakeStore) ReleaseLease(_ string, holder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lease.holder == holder {
		f.lease.until = time.Time{}
	}
	return nil
}

func (f *fakeStore) GetSMTPConfig() (map[string]string, error) { return f.smtp, nil }
func (f *fakeStore) ServerMemberEmails(id uint) ([]string, error) {
	return f.members[id], nil
}
func (f *fakeStore) ServerOwner(id uint) (uint, error) { return f.owners[id], nil }

type deliveryResult struct {
	channel uint
	errMsg  string
}

func (f *fakeStore) RecordChannelResult(id, eventID uint, _ time.Time, errMsg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.channels {
		if f.channels[i].ID == id && eventID != 0 {
			f.channels[i].LastEventID = eventID
		}
	}
	f.results = append(f.results, deliveryResult{id, errMsg})
	return nil
}

func (f *fakeStore) ServerIdentity(id uint) (string, string, error) {
	if s, ok := f.servers[id]; ok {
		return s[0], s[1], nil
	}
	return "", "", nil
}

func (f *fakeStore) EnabledChannels() ([]models.NotificationChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.NotificationChannel
	for _, c := range f.channels {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeStore) GetChannel(id uint) (*models.NotificationChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.channels {
		if c.ID == id {
			return &c, nil
		}
	}
	return nil, errors.New("not found")
}
func (f *fakeStore) ChannelConfig(c *models.NotificationChannel) (map[string]string, error) {
	return map[string]string{"url": c.ConfigEnc, "secret": "s3cr3t"}, nil
}
func (f *fakeStore) ChannelStillVouchedFor(c *models.NotificationChannel) (bool, error) {
	return !f.disowned[c.ID], nil
}
func (f *fakeStore) EventsAfter(after uint, limit int) ([]models.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Event
	for _, e := range f.events {
		if e.ID > after {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeStore) LatestEventID() (uint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var max uint
	for _, e := range f.events {
		if e.ID > max {
			max = e.ID
		}
	}
	return max, nil
}
func (f *fakeStore) GetSetting(k string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings[k], nil
}
func (f *fakeStore) SetSetting(k, v string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settings == nil {
		f.settings = map[string]string{}
	}
	f.settings[k] = v
	return nil
}

// drain delivers what is in the outbox and waits until it is done, as Run's
// passes do over time.
func (d *Dispatcher) drain(ctx context.Context) {
	for {
		d.pass(ctx)
		d.running.Wait()
		select {
		case <-d.nudge: // a lane, or the pass, has more to do
			if ctx.Err() == nil && d.holds() {
				continue
			}
		default:
		}
		return
	}
}

func TestDispatcherMatchesAndAdvances(t *testing.T) {
	var got []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer srv.Close()

	st := &fakeStore{
		events: []models.Event{
			{ID: 1, Type: models.EventServerCrashed, ServerID: 7, Message: "boom"},
			{ID: 2, Type: models.EventServerPower, ServerID: 9, Message: "ignored"},
			{ID: 3, Type: models.EventUserCreate, Message: "panel"},
		},
		channels: []models.NotificationChannel{
			// Scoped to server 7, only crashes -> matches event 1 only.
			{ID: 1, Type: models.ChannelDiscord, Enabled: true, ServerID: 7,
				Events: []string{models.EventServerCrashed}, ConfigEnc: srv.URL},
			// Disabled -> never fires.
			{ID: 2, Type: models.ChannelDiscord, Enabled: false, ConfigEnc: srv.URL},
		},
		settings: map[string]string{CursorSetting: "0"}, // explicit cursor: no seeding skip
	}
	d := New(st)
	d.Client = srv.Client() // permissive: this test targets a loopback receiver
	d.drain(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("expected 1 delivery, got %d: %v", len(got), got)
	}
	if !strings.Contains(got[0], "boom") {
		t.Errorf("payload missing message: %s", got[0])
	}
	if cur := st.settings[CursorSetting]; cur != "3" {
		t.Errorf("cursor = %q, want 3 (advances past all events)", cur)
	}
}

// Replicas of the apiserver share one outbox and one cursor. Two of them draining
// at once used to read the same cursor and deliver every event twice; only the one
// holding the lease may deliver.
func TestOnlyTheLeaseHolderDelivers(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		time.Sleep(150 * time.Millisecond) // long enough for both to have read the cursor
		w.WriteHeader(204)
	}))
	defer srv.Close()

	st := &fakeStore{
		events:   []models.Event{{ID: 1, Type: models.EventServerCrashed, ServerID: 7, Message: "boom"}},
		channels: []models.NotificationChannel{{ID: 1, Type: models.ChannelDiscord, Enabled: true, ConfigEnc: srv.URL}},
		settings: map[string]string{CursorSetting: "0"},
	}
	d1, d2 := New(st), New(st)
	d1.Client, d2.Client = srv.Client(), srv.Client()

	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, d := range []*Dispatcher{d1, d2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			d.drain(context.Background())
		}()
	}
	close(start)
	wg.Wait()

	if n := hits.Load(); n != 1 {
		t.Fatalf("event delivered %d times by two replicas, want once", n)
	}
	if cur := st.settings[CursorSetting]; cur != "1" {
		t.Errorf("cursor = %q, want 1", cur)
	}
}

// A replica that stops gives the lease back, so the next one delivers on its
// next pass instead of after the lease's time has run out.
// While it holds the lease, a dispatcher has nothing to ask the database for: a
// write per pass and per event would be most of its traffic when idle, and the
// tests that stop it by cancelling a context would still be writing as the
// directory under them is removed.
func TestLeaseIsRewrittenOnlyWhenHalfOfItIsLeft(t *testing.T) {
	st := &fakeStore{}
	d := New(st)
	d.LeaseTTL = 60 * time.Second
	now := time.Date(2026, 11, 11, 23, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return now }

	for i := 0; i < 50; i++ {
		if !d.holds() {
			t.Fatal("the dispatcher does not hold a lease nobody else wants")
		}
	}
	if st.acquires != 1 {
		t.Fatalf("%d lease writes for 50 checks within one second, want 1", st.acquires)
	}
	now = now.Add(29 * time.Second) // 31 s left of 60: more than half
	d.holds()
	if st.acquires != 1 {
		t.Fatalf("the lease was written again with more than half of it left (%d writes)", st.acquires)
	}
	now = now.Add(2 * time.Second) // 29 s left: less than half
	d.holds()
	if st.acquires != 2 {
		t.Fatalf("the lease was not renewed with less than half of it left (%d writes)", st.acquires)
	}
}

func TestLeaseIsGivenBackWhenRunStops(t *testing.T) {
	st := &fakeStore{settings: map[string]string{CursorSetting: "0"}}
	d1, d2 := New(st), New(st)
	d1.Interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d1.Run(ctx); close(done) }()

	heldByD1 := func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.lease.holder == d1.holder && time.Now().Before(st.lease.until)
	}
	for deadline := time.Now().Add(2 * time.Second); !heldByD1(); {
		if time.Now().After(deadline) {
			t.Fatal("the first replica never took the lease")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if d2.holds() {
		t.Fatal("a second replica took the lease while the first holds it")
	}
	cancel()
	<-done
	if !d2.holds() {
		t.Fatal("the lease was not given back when Run stopped")
	}
}

func TestDispatcherSeedsCursorOnFirstRun(t *testing.T) {
	st := &fakeStore{
		events:   []models.Event{{ID: 5, Type: models.EventServerPower}},
		settings: map[string]string{}, // no cursor yet
	}
	d := New(st)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	// Give Run a moment to seed, then stop.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if v, _ := st.GetSetting(CursorSetting); v != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if v, _ := st.GetSetting(CursorSetting); v != "5" {
		t.Errorf("first-run cursor = %q, want 5 (no replay of history)", v)
	}
}

// TestDispatcherClientBlocksSSRF locks in that the dispatcher's default client
// refuses webhook delivery to an internal/loopback address (SSRF guard), so a
// user-supplied channel URL can't reach in-cluster or metadata endpoints.
func TestDispatcherClientBlocksSSRF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(204)
	}))
	defer srv.Close()

	d := New(&fakeStore{}) // default (guarded) client, not srv.Client()
	c := &models.NotificationChannel{Type: models.ChannelWebhook}
	err := d.DeliverTo(context.Background(), c, map[string]string{"url": srv.URL}, models.Event{ID: 1})
	if err == nil {
		t.Fatal("expected delivery to a loopback address to be refused")
	}
	if !strings.Contains(err.Error(), "non-public") {
		t.Errorf("error = %v, want SSRF guard refusal", err)
	}
}

func TestWebhookSignsAndSetsHeaders(t *testing.T) {
	const secret = "s3cr3t"
	var gotSig, gotEvent string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		gotSig = r.Header.Get("X-Quetzal-Signature")
		gotEvent = r.Header.Get("X-Quetzal-Event")
		w.WriteHeader(200)
	}))
	defer srv.Close()

	e := models.Event{ID: 42, Type: models.EventServerCrashed, ServerID: 3, Message: "down"}
	err := deliverWebhook(context.Background(), srv.Client(), map[string]string{"url": srv.URL, "secret": secret}, e, "Prod Box", "prod-box")
	if err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if gotEvent != models.EventServerCrashed {
		t.Errorf("X-Quetzal-Event = %q", gotEvent)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != want {
		t.Errorf("signature = %q, want %q", gotSig, want)
	}
	var p webhookPayload
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("payload not JSON: %v", err)
	}
	if p.ID != 42 || p.ServerID != 3 || p.Message != "down" {
		t.Errorf("payload mismatch: %+v", p)
	}
	if p.ServerName != "Prod Box" || p.ServerSlug != "prod-box" {
		t.Errorf("server identity missing: name=%q slug=%q", p.ServerName, p.ServerSlug)
	}
}

func TestWebhookNoSecretNoSignature(t *testing.T) {
	var hasSig bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasSig = r.Header["X-Quetzal-Signature"]
		w.WriteHeader(200)
	}))
	defer srv.Close()
	if err := deliverWebhook(context.Background(), srv.Client(), map[string]string{"url": srv.URL}, models.Event{ID: 1}, "", ""); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if hasSig {
		t.Error("unsigned webhook must not set a signature header")
	}
}

func TestDiscordSendsContent(t *testing.T) {
	var payload struct {
		Embeds []struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			Color       int    `json:"color"`
			Footer      struct {
				Text string `json:"text"`
			} `json:"footer"`
			Fields []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"fields"`
		} `json:"embeds"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &payload)
		w.WriteHeader(204)
	}))
	defer srv.Close()
	e := models.Event{Type: models.EventServerRunning, Message: "srv: is up"}
	if err := deliverDiscord(context.Background(), srv.Client(), map[string]string{"url": srv.URL}, e, "My Server", "srv"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(payload.Embeds) != 1 {
		t.Fatalf("want one embed, got %+v", payload)
	}
	em := payload.Embeds[0]
	// A title people read, with the type itself below for whoever filters on it.
	if em.Title != "Server is up" || em.Footer.Text != models.EventServerRunning {
		t.Errorf("embed title %q, footer %q; want \"Server is up\" and %q", em.Title, em.Footer.Text, models.EventServerRunning)
	}
	// The slug prefix is stripped from the body since the server is its own field.
	if em.Description != "is up" {
		t.Errorf("embed description = %q, want %q", em.Description, "is up")
	}
	fields := map[string]string{}
	for _, f := range em.Fields {
		fields[f.Name] = f.Value
	}
	if fields["Server"] != "My Server" {
		t.Errorf("Server field = %q, want the display name", fields["Server"])
	}
	// A controller event has no actor, so the User field falls back to "system".
	if fields["User"] != "system" {
		t.Errorf("User field = %q, want system", fields["User"])
	}
}

func TestNon2xxIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()
	if err := deliverDiscord(context.Background(), srv.Client(), map[string]string{"url": srv.URL}, models.Event{}, "", ""); err == nil {
		t.Error("expected error on 500")
	}
}

func TestEmailValidatesAndBuildsMessage(t *testing.T) {
	// Missing required fields -> error, no dial attempted.
	if err := deliverEmail(context.Background(), map[string]string{"host": "mail"}, false, models.Event{}, "", ""); err == nil {
		t.Error("expected error when from/to missing")
	}
	msg := string(buildMessage("a@x.test", []string{"b@y.test", "c@y.test"}, "Subj", "Body"))
	for _, want := range []string{"From: a@x.test", "To: b@y.test, c@y.test", "Subject: Subj", "\r\n\r\nBody"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q in:\n%s", want, msg)
		}
	}
}

func TestSplitList(t *testing.T) {
	got := splitList(" a@x , b@x; c@x\n")
	if len(got) != 3 || got[0] != "a@x" || got[2] != "c@x" {
		t.Errorf("splitList = %v", got)
	}
}

// parseMail parses a built message the way an MTA would, so assertions are made
// on real header structure rather than on substrings.
func parseMail(t *testing.T, raw []byte) (*mail.Message, string) {
	t.Helper()
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("message does not parse: %v\n%q", err, raw)
	}
	body, err := io.ReadAll(m.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return m, string(body)
}

func TestBuildMessageRejectsHeaderInjection(t *testing.T) {
	// A server display name is a free label, so it can carry CRLF. It must not be
	// able to add a header or open the body.
	evil := "Survival\r\nBcc: attacker@evil.test\r\n\r\nowned"
	m, body := parseMail(t, buildMessage("a@x.test", []string{"b@y.test"}, "[Quetzal] "+evil+" — server.crashed", "Body"))

	if got := m.Header.Get("Bcc"); got != "" {
		t.Errorf("injected Bcc header materialised: %q", got)
	}
	if strings.TrimSpace(body) != "Body" {
		t.Errorf("body = %q, want just the real body", body)
	}
	if len(m.Header["Subject"]) != 1 {
		t.Errorf("want exactly 1 Subject header, got %d", len(m.Header["Subject"]))
	}
	// The hostile text survives harmlessly as subject *text* (line breaks folded
	// to spaces), which is what neutralising it means.
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("decode subject: %v", err)
	}
	if strings.ContainsAny(subject, "\r\n") {
		t.Errorf("subject still contains a line break: %q", subject)
	}
	if !strings.Contains(subject, "attacker@evil.test") {
		t.Errorf("subject lost the (now inert) text: %q", subject)
	}
}

func TestBuildMessageEncodesNonASCIISubject(t *testing.T) {
	m, _ := parseMail(t, buildMessage("a@x.test", []string{"b@y.test"}, "[Quetzal] Serveur Créatif — server.running", "Body"))
	raw := m.Header.Get("Subject")
	// net/smtp never negotiates SMTPUTF8, so the wire header must stay 7-bit.
	for i := 0; i < len(raw); i++ {
		if raw[i] > 127 {
			t.Fatalf("subject has raw 8-bit bytes: %q", raw)
		}
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(raw)
	if err != nil {
		t.Fatalf("decode subject: %v", err)
	}
	if decoded != "[Quetzal] Serveur Créatif — server.running" {
		t.Errorf("subject round-trip = %q", decoded)
	}
	// A pure-ASCII subject stays readable (no needless encoding).
	plain, _ := parseMail(t, buildMessage("a@x.test", []string{"b@y.test"}, "[Quetzal] server.running", "Body"))
	if got := plain.Header.Get("Subject"); got != "[Quetzal] server.running" {
		t.Errorf("ASCII subject = %q, want it verbatim", got)
	}
}

func TestStripSlugDropsBareSlugMessage(t *testing.T) {
	// An action with no detail records the slug alone; once the server is its own
	// field that carries nothing, so it must not surface as a message.
	if got := stripSlug("survival-a1b2", "survival-a1b2"); got != "" {
		t.Errorf("bare slug = %q, want empty", got)
	}
	if got := stripSlug("survival-a1b2: crashed", "survival-a1b2"); got != "crashed" {
		t.Errorf("prefixed = %q, want the detail", got)
	}
	// Unrelated text, and a message that merely starts with the slug, are kept.
	if got := stripSlug("panel-wide thing", "survival-a1b2"); got != "panel-wide thing" {
		t.Errorf("unrelated message altered: %q", got)
	}
	if got := stripSlug("survival-a1b2x", "survival-a1b2"); got != "survival-a1b2x" {
		t.Errorf("near-match altered: %q", got)
	}
}

func TestDispatchResolvesServerOncePerEvent(t *testing.T) {
	var hits int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer srv.Close()

	st := &countingStore{fakeStore: fakeStore{
		events: []models.Event{{ID: 1, Type: models.EventServerCrashed, ServerID: 7, Message: "boom"}},
		channels: []models.NotificationChannel{
			{ID: 1, Type: models.ChannelDiscord, Enabled: true, ServerID: 7, ConfigEnc: srv.URL},
			{ID: 2, Type: models.ChannelWebhook, Enabled: true, ServerID: 7, ConfigEnc: srv.URL},
			{ID: 3, Type: models.ChannelDiscord, Enabled: true, ServerID: 7, ConfigEnc: srv.URL},
		},
		settings: map[string]string{CursorSetting: "0"},
		servers:  map[uint][2]string{7: {"Prod Box", "prod-box"}},
	}}
	d := New(st)
	d.Client = srv.Client()
	d.drain(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if hits != 3 {
		t.Fatalf("deliveries = %d, want 3", hits)
	}
	if st.identityCalls != 1 {
		t.Errorf("ServerIdentity called %d times for one event, want 1", st.identityCalls)
	}
}

// countingStore counts server-identity lookups.
type countingStore struct {
	fakeStore
	identityCalls int
}

func (c *countingStore) ServerIdentity(id uint) (string, string, error) {
	c.identityCalls++
	return c.fakeStore.ServerIdentity(id)
}

// An event to several channels that stop answering takes longer than the lease:
// two dead channels cost three tries of ten seconds each and the waits between
// them, over a minute. The lease used to be renewed only between events, so a
// second replica took it mid-event, read the cursor that was still behind the
// event, and delivered it to the healthy channel a second time.
//
// Durations are production's divided by a hundred: lease 600 ms, 100 ms a try,
// waits of 20 then 40 ms, a pass every 150 ms.
func TestSlowDeliveryDoesNotLetASecondReplicaDeliverTheSameEvent(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select { // never answers: the client gives up at its timeout
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer dead.Close()
	var hits atomic.Int32
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(204)
	}))
	defer healthy.Close()

	st := &fakeStore{
		events: []models.Event{{ID: 1, Type: models.EventServerCrashed, ServerID: 7, Message: "boom"}},
		channels: []models.NotificationChannel{
			{ID: 1, Type: models.ChannelWebhook, Enabled: true, ConfigEnc: dead.URL},
			{ID: 2, Type: models.ChannelWebhook, Enabled: true, ConfigEnc: dead.URL},
			{ID: 3, Type: models.ChannelWebhook, Enabled: true, ConfigEnc: healthy.URL},
		},
		settings: map[string]string{CursorSetting: "0"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		d := New(st)
		d.Client = &http.Client{Timeout: 100 * time.Millisecond}
		d.Timeout = 100 * time.Millisecond
		d.Backoff = 20 * time.Millisecond
		d.LeaseTTL = 600 * time.Millisecond
		d.Interval = 150 * time.Millisecond
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.Run(ctx)
		}()
	}
	time.Sleep(2500 * time.Millisecond)
	cancel()
	wg.Wait()

	if n := hits.Load(); n != 1 {
		t.Fatalf("the healthy channel got the event %d times, want once: the lease ran out mid-event and the second replica delivered it again", n)
	}
}

// A dispatcher that finds the lease gone mid-event stops where it is and leaves
// the cursor alone: the replica that holds it now delivers from there.
func TestLostLeaseStopsTheEventAndLeavesTheCursor(t *testing.T) {
	var second atomic.Int32
	st := &fakeStore{settings: map[string]string{CursorSetting: "0"}}
	d := New(st)
	now := time.Date(2026, 11, 12, 14, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return now }
	d.LeaseTTL = time.Minute

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// While this channel is being served, a minute and more goes by and another
		// replica takes the lease.
		now = now.Add(2 * time.Minute)
		st.mu.Lock()
		st.lease.holder, st.lease.until = "another-replica", time.Now().Add(time.Hour)
		st.mu.Unlock()
		w.WriteHeader(204)
	}))
	defer first.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		second.Add(1)
		w.WriteHeader(204)
	}))
	defer other.Close()
	st.events = []models.Event{{ID: 1, Type: models.EventServerCrashed, ServerID: 7, Message: "boom"}}
	st.channels = []models.NotificationChannel{
		{ID: 1, Type: models.ChannelWebhook, Enabled: true, ServerID: 7, ConfigEnc: first.URL},
		{ID: 2, Type: models.ChannelWebhook, Enabled: true, ServerID: 7, ConfigEnc: other.URL},
	}
	d.Client = first.Client()

	d.drain(context.Background())

	if second.Load() != 0 {
		t.Error("the event went on to the next channel after the lease was lost")
	}
	if cur, _ := st.GetSetting(CursorSetting); cur != "0" {
		t.Errorf("cursor = %q, want 0: it is the new holder's to move", cur)
	}
}
