package api

import (
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

func testTemplate() *models.Template {
	return &models.Template{
		Variables: []models.TemplateVariable{
			{EnvVariable: "VERSION", Type: models.VarEnum, Options: []string{"1.20", "1.21", "1.22"}, Default: "1.20", Editable: true},
			{EnvVariable: "RCON_PASS", Default: "", Editable: true, Secret: true},
			{EnvVariable: "EULA", Default: "false", Required: true, Editable: true},
			{EnvVariable: "BUILD", Default: "latest", Editable: false},
		},
	}
}

func TestSanitizePorts(t *testing.T) {
	// Defaults: blank protocol -> TCP, generated name, first becomes primary.
	out, err := sanitizePorts([]models.PortSpec{{Port: 25565}, {Port: 25575, Protocol: "udp"}})
	if err != nil {
		t.Fatalf("sanitizePorts: %v", err)
	}
	if len(out) != 2 || out[0].Protocol != "TCP" || out[1].Protocol != "UDP" {
		t.Fatalf("protocols = %+v", out)
	}
	if !out[0].Primary || out[1].Primary {
		t.Errorf("first port should default to primary: %+v", out)
	}
	if out[0].Name == "" {
		t.Error("blank name should be generated")
	}
	// Rejections.
	bad := [][]models.PortSpec{
		{{Port: 0}},                       // out of range
		{{Port: 70000}},                   // out of range
		{{Port: 25565, Protocol: "sctp"}}, // bad protocol
		{{Port: 25565}, {Port: 25565}},    // duplicate
		{{Port: 25565, Primary: true}, {Port: 25575, Primary: true}}, // two primaries
	}
	for i, in := range bad {
		if _, err := sanitizePorts(in); err == nil {
			t.Errorf("case %d: expected error for %+v", i, in)
		}
	}
}

func TestSanitizePortsSharedPortDualProtocol(t *testing.T) {
	// The same port number on TCP and UDP (e.g. Minecraft game + query) is valid
	// and gets protocol-suffixed names so the Kubernetes Service stays valid.
	out, err := sanitizePorts([]models.PortSpec{
		{Port: 25565, Protocol: "TCP"},
		{Port: 25565, Protocol: "UDP"},
	})
	if err != nil {
		t.Fatalf("dual-protocol same port rejected: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("want 2 ports, got %d", len(out))
	}
	if out[0].Name == out[1].Name {
		t.Fatalf("names must be unique, both %q", out[0].Name)
	}
	if out[0].Name != "p25565-tcp" || out[1].Name != "p25565-udp" {
		t.Fatalf("unexpected names: %q, %q", out[0].Name, out[1].Name)
	}

	// A single-protocol port keeps the bare name (no needless rename that would
	// reallocate an existing server's node port).
	single, err := sanitizePorts([]models.PortSpec{{Port: 25565, Protocol: "TCP"}})
	if err != nil {
		t.Fatalf("single port: %v", err)
	}
	if single[0].Name != "p25565" {
		t.Fatalf("single-protocol name = %q, want p25565", single[0].Name)
	}

	// Explicit duplicate names are rejected rather than producing an invalid Service.
	if _, err := sanitizePorts([]models.PortSpec{
		{Port: 25565, Protocol: "TCP", Name: "dup"},
		{Port: 25575, Protocol: "UDP", Name: "dup"},
	}); err == nil {
		t.Fatal("expected error for duplicate explicit port names")
	}

	// The same name on the TCP and UDP entries of one port is the likely way
	// to write "port 27015 on both" through the API: the error says how.
	_, err = sanitizePorts([]models.PortSpec{
		{Port: 27015, Protocol: "TCP", Name: "game"},
		{Port: 27015, Protocol: "UDP", Name: "game"},
	})
	if err == nil || !strings.Contains(err.Error(), "p27015-tcp and p27015-udp") {
		t.Fatalf("one name on both protocols of a port: %v, want an error saying to name them apart or not at all", err)
	}
}

func TestValidateResources(t *testing.T) {
	ok := []models.Resources{
		{},                          // blank = unlimited
		{Memory: "4Gi"},             // proper unit
		{Memory: "512Mi", CPU: "1"}, // 1 core
		{Memory: "4Mi"},             // exactly the floor
		{CPU: "500m"},
	}
	for _, r := range ok {
		if err := validateResources(r); err != nil {
			t.Errorf("validateResources(%+v) = %v, want nil", r, err)
		}
	}
	bad := []models.Resources{
		{Memory: "4"},   // 4 bytes — the forgotten-unit footgun
		{Memory: "512"}, // 512 bytes
		{Memory: "abc"}, // unparseable
		{CPU: "-1"},     // negative
		{Memory: "1Mi"}, // under the 4Mi floor
	}
	for _, r := range bad {
		if err := validateResources(r); err == nil {
			t.Errorf("validateResources(%+v) = nil, want error", r)
		}
	}
}

// A limit too large for an int64 must count as using the quota up, not wrap to
// a negative total that leaves the owner room for more; nor may totals that
// each fit an int64 wrap once added up.
func TestResourceQuotaHugeLimits(t *testing.T) {
	u := &models.User{MaxServers: 2, MaxMemoryMB: 4096, MaxCPUMilli: 2000}
	for _, huge := range []string{"12345678901234567890e0", "12345678901234567890", "1e30", "100E", "100Ei"} {
		for _, rsc := range []models.Resources{{Memory: huge, CPU: "500m"}, {Memory: "1Gi", CPU: huge}} {
			if mb, milli := resourceTotals(rsc); mb < 0 || milli < 0 {
				t.Errorf("resourceTotals(%+v) = (%d, %d), want no negative total", rsc, mb, milli)
			}
			if err := withinResourceQuota(u, []models.Server{{Resources: rsc}}, "1Gi", "500m"); err == nil {
				t.Errorf("a server limited to %+v left room in a 4096 MB / 2000m quota", rsc)
			}
			if err := withinResourceQuota(u, nil, rsc.Memory, rsc.CPU); err == nil {
				t.Errorf("limits %+v fit a 4096 MB / 2000m quota", rsc)
			}
		}
	}

	owned := []models.Server{{Resources: models.Resources{Memory: "1Gi", CPU: "500m"}}}
	if err := withinResourceQuota(u, owned, "1Gi", "9223372036854775807m"); err == nil {
		t.Error("math.MaxInt64 millicores fit the quota once added to another server's 500m")
	}
	if err := withinResourceQuota(u, owned, "3Gi", "1500m"); err != nil {
		t.Errorf("4096 MB / 2000m in all: %v, want nil", err)
	}
	if err := withinResourceQuota(u, owned, "3Gi", "1501m"); err == nil {
		t.Error("2001m fit a 2000m quota")
	}
}

func TestResolveEnvToleratesNonEditableAtDefault(t *testing.T) {
	tmpl := testTemplate()
	// A client (e.g. the create form) that echoes a non-editable variable back
	// at its template default must not be rejected — it's a no-op.
	got, err := resolveEnv(tmpl, map[string]string{"EULA": "true", "BUILD": "latest"})
	if err != nil {
		t.Fatalf("non-editable var at its default should be accepted: %v", err)
	}
	if got["BUILD"] != "latest" {
		t.Errorf("BUILD = %q, want latest", got["BUILD"])
	}
	// But an actual attempt to change a non-editable variable is still rejected.
	if _, err := resolveEnv(tmpl, map[string]string{"EULA": "true", "BUILD": "999"}); err == nil {
		t.Error("changing a non-editable var should error")
	}
}

func TestResolveEnvUpdatePreservesSecretsAndCurrent(t *testing.T) {
	tmpl := testTemplate()
	current := map[string]string{"VERSION": "1.21", "RCON_PASS": "oldsecret", "EULA": "true", "BUILD": "123"}

	// Change VERSION, leave RCON_PASS blank (must keep old), don't mention EULA.
	got, err := resolveEnvUpdate(tmpl, current, map[string]string{"VERSION": "1.22", "RCON_PASS": ""})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got["VERSION"] != "1.22" {
		t.Errorf("VERSION = %q, want 1.22", got["VERSION"])
	}
	if got["RCON_PASS"] != "oldsecret" {
		t.Errorf("blank secret should be preserved, got %q", got["RCON_PASS"])
	}
	if got["EULA"] != "true" {
		t.Errorf("unspecified var should keep current, EULA = %q", got["EULA"])
	}
	if got["BUILD"] != "123" {
		t.Errorf("non-editable keeps current value, BUILD = %q", got["BUILD"])
	}
}

func TestResolveEnvUpdateRejectsBadInput(t *testing.T) {
	tmpl := testTemplate()
	cur := map[string]string{"EULA": "true"}
	cases := map[string]map[string]string{
		"unknown variable": {"LD_PRELOAD": "/evil.so"},
		"non-editable":     {"BUILD": "999"},
		"bad enum":         {"VERSION": "9.99"},
	}
	for name, req := range cases {
		if _, err := resolveEnvUpdate(tmpl, cur, req); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
	// A required variable cleared to empty is rejected.
	if _, err := resolveEnvUpdate(tmpl, map[string]string{}, map[string]string{"EULA": ""}); err == nil {
		t.Error("required empty EULA should error")
	}
}

// A value the egg's rules refuse is refused when it is given, as Pterodactyl
// does, rather than accepted and failing the server at its next start
// (recette of 0.10.0, R-04). A switch to a template whose rules refuse a
// carried value resets it to the new default instead.
func TestResolveEnvAppliesTheEggRules(t *testing.T) {
	tmpl := &models.Template{Variables: []models.TemplateVariable{
		{EnvVariable: "SERVER_JARFILE", Default: "server.jar", Editable: true, Required: true,
			Rules: `required|regex:/^([\w\d._-]+)(\.jar)$/`},
		{EnvVariable: "MINECRAFT_VERSION", Default: "latest", Editable: true, Rules: "nullable|string|max:20"},
	}}
	if _, err := resolveEnv(tmpl, map[string]string{"SERVER_JARFILE": "foo bar; echo pwned"}); err == nil {
		t.Error("create: a jar name the egg's pattern refuses was accepted")
	}
	if _, err := resolveEnvUpdate(tmpl, map[string]string{}, map[string]string{"MINECRAFT_VERSION": "not a version at all !!"}); err == nil {
		t.Error("edit: a version longer than the egg's max was accepted")
	}
	if _, err := resolveEnvUpdate(tmpl, map[string]string{}, map[string]string{"SERVER_JARFILE": "paper-1.21.jar"}); err != nil {
		t.Errorf("edit: a valid jar name was refused: %v", err)
	}
	env, reset, err := resolveEnvSwitch(tmpl, map[string]string{"SERVER_JARFILE": "my server.jar"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if env["SERVER_JARFILE"] != "server.jar" || len(reset) != 1 || reset[0] != "SERVER_JARFILE" {
		t.Errorf("switch: env %v, reset %v; want the refused value back at the default, and said", env, reset)
	}
}
