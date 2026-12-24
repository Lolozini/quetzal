package reconciler

import (
	"encoding/json"
	"os"
	"sort"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"

	"github.com/lolozini/quetzal/internal/models"
)

// released0215 holds the pods of releasedServers as the code tagged v0.21.5
// renders them, stamped as it stamps them when it applies them.
//
// The tests beside renderingChanges build an earlier release's pod from this
// release's own, by undoing what changed: they hold as long as the undoing is
// right. This file is what that release wrote, so a change of rendering that
// nothing undoes, or that is undone wrongly, shows here.
//
// To write it again for another release, copy this test into a checkout of
// that release's tag and run it there with QUETZAL_WRITE_RELEASED set to the
// file's path. releasedServers uses nothing a release since 0.21.5 lacks.
const released0215 = "testdata/rendered/v0.21.5.json"

const (
	panelReleased = "ghcr.io/lolozini/quetzal:0.21.5"
	panelNext     = "ghcr.io/lolozini/quetzal:next"
)

type releasedServer struct {
	name      string
	server    *models.Server
	template  *models.Template
	secrets   []string
	activator bool // runs behind a proxy activator, which players go through
}

// releasedServers are servers of the kinds people run: what their eggs put in a
// startup command, an install script and variables.
func releasedServers() []releasedServer {
	base := func(slug, image string, ports ...models.PortSpec) (*models.Server, *models.Template) {
		t := &models.Template{
			Slug: slug, Name: slug, DataPath: "/home/container",
			Console: models.ConsoleConfig{Type: models.ConsoleAttach},
			Ports:   ports,
		}
		s := &models.Server{
			Slug: slug + "-ab12", Image: image, Namespace: "quetzal-srv-" + slug + "-ab12",
			DesiredState: models.StateRunning,
			Storage:      models.Storage{Type: models.StoragePVC, Size: "30Gi"},
			Ports:        ports,
		}
		return s, t
	}
	var out []releasedServer

	// A modded Minecraft server from an egg: a substitution in the startup, an
	// install script, a rendered config file, SFTP.
	s, t := base("modded", "ghcr.io/pelican-eggs/yolks:java_21",
		models.PortSpec{Name: "game", Port: 25565, Protocol: "TCP", Primary: true})
	t.Startup = `java -Xms128M -XX:MaxRAMPercentage=95.0 -Dterminal.jline=false -Dterminal.ansi=true $( [[  ! -f unix_args.txt ]] && printf %s "-jar {{SERVER_JARFILE}}" || printf %s "@unix_args.txt" )`
	t.Install = &models.InstallScript{Image: "ghcr.io/pelican-eggs/installers:debian", Entrypoint: "bash",
		Script: "#!/bin/bash\ncd /mnt/server\nJSON=$(curl -sSL \"https://example.invalid/${PROJECT_ID}\")\necho \"pid $$, ${JSON}\"\n"}
	t.ConfigFiles = []models.ConfigFile{{Path: "server.properties", Parser: models.ParserProperties,
		Find: map[string]string{"server-port": "{{server.build.default.port}}", "motd": "{{server.build.env.MOTD}}"}}}
	s.Resources = models.Resources{Memory: "14Gi", CPU: "4"}
	s.Env = map[string]string{"SERVER_JARFILE": "server.jar", "PROJECT_ID": "925200", "VERSION_ID": "8094893",
		"MOTD": "Prize: 5$ for $(whoami)", "JVM_EXTRA": "-Dkey=a$$b"}
	s.SFTP.Enabled = true
	s.EULAAccepted = true
	out = append(out, releasedServer{name: "modded minecraft", server: s, template: t})

	// A SteamCMD game: UDP, a secret variable, an option the startup adds itself,
	// asleep and woken through a proxy.
	s, t = base("steam", "ghcr.io/pterodactyl/steamcmd:debian",
		models.PortSpec{Name: "game", Port: 8211, Protocol: "UDP", Primary: true},
		models.PortSpec{Name: "rcon", Port: 25575, Protocol: "TCP"})
	t.Startup = `/home/container/Pal/Binaries/Linux/PalServer-Linux-Shipping Pal -port={{SERVER_PORT}} -players={{MAX_PLAYERS}} -publicip={{PUBLIC_IP}} $( [ "$RCON_ENABLE" == "true" ] && printf %s "-rcon" ) -servername="{{SERVER_NAME}}" -adminpassword="{{ADMIN_PASSWORD}}"`
	t.Install = &models.InstallScript{Image: "ghcr.io/pterodactyl/installers:debian", Entrypoint: "bash",
		Script: "cd /tmp\nmkdir -p /mnt/server/steamcmd\n./steamcmd.sh +force_install_dir /mnt/server +login anonymous +app_update ${SRCDS_APPID} validate +quit\n"}
	t.Variables = []models.TemplateVariable{{Name: "Admin password", EnvVariable: "ADMIN_PASSWORD", Secret: true}}
	s.Resources = models.Resources{Memory: "12Gi", CPU: "6"}
	s.Env = map[string]string{"SRCDS_APPID": "2394010", "MAX_PLAYERS": "16", "PUBLIC_IP": "", "RCON_ENABLE": "true",
		"SERVER_NAME": "Pals & co $(hostname)"}
	s.Hibernation = models.Hibernation{Enabled: true, IdleMinutes: 30, Proxy: true}
	out = append(out, releasedServer{name: "steamcmd game behind a proxy", server: s, template: t,
		secrets: []string{"ADMIN_PASSWORD"}, activator: true})

	// A voice server: small, two protocols, a startup of plain words.
	s, t = base("voice", "ghcr.io/pelican-eggs/yolks:debian",
		models.PortSpec{Name: "voice", Port: 9987, Protocol: "UDP", Primary: true},
		models.PortSpec{Name: "files", Port: 30033, Protocol: "TCP"})
	t.Startup = `./ts3server default_voice_port={{SERVER_PORT}} query_port={{QUERY_PORT}} filetransfer_port={{FILE_TRANSFER}} license_accepted=1`
	s.Resources = models.Resources{Memory: "512Mi"}
	s.Env = map[string]string{"QUERY_PORT": "10011", "FILE_TRANSFER": "30033"}
	out = append(out, releasedServer{name: "voice server", server: s, template: t})

	// An image that starts itself: no startup, no limits, the admin's own command
	// on another.
	s, t = base("entrypoint", "itzg/minecraft-server:latest",
		models.PortSpec{Name: "game", Port: 25565, Protocol: "TCP", Primary: true})
	t.DataPath = "/data"
	s.Env = map[string]string{"EULA": "TRUE", "TYPE": "PAPER", "RCON_PASSWORD": "p$$w$rd"}
	out = append(out, releasedServer{name: "image with its own entrypoint", server: s, template: t})

	s, t = base("custom", "ghcr.io/pterodactyl/steamcmd:debian",
		models.PortSpec{Name: "game", Port: 7777, Protocol: "TCP", Primary: true},
		models.PortSpec{Name: "game-udp", Port: 7777, Protocol: "UDP"},
		models.PortSpec{Name: "reliable", Port: 8888, Protocol: "TCP"})
	t.Startup = `./Engine/Binaries/Linux/FactoryServer-Linux-Shipping FactoryGame -Port={{SERVER_PORT}}`
	s.Startup = `echo "started by $$ at $(date)"; ./Engine/Binaries/Linux/FactoryServer-Linux-Shipping FactoryGame -Port={{SERVER_PORT}} -ReliablePort={{RELIABLE_PORT}}`
	s.Resources = models.Resources{Memory: "8Gi", CPU: "4"}
	s.Env = map[string]string{"RELIABLE_PORT": "8888"}
	s.Hibernation = models.Hibernation{Enabled: true, WakeOnConnect: true}
	out = append(out, releasedServer{name: "administrator's startup", server: s, template: t})
	return out
}

// releasedPods are the Deployments of a server whose pods players go through.
// The data manager is left out: an upgrade replaces it.
func releasedPods(c releasedServer, panel string) map[string]*appsv1.Deployment {
	out := map[string]*appsv1.Deployment{"game": BuildDeployment(c.server, c.template, panel, c.secrets)}
	if c.activator {
		out["activator"] = BuildActivatorDeployment(c.server, c.template, ActivatorParams{
			Image: panel, WakeURL: "http://quetzal.quetzal.svc:8080/api/internal/wake",
			ActiveURL: "http://quetzal.quetzal.svc:8080/api/internal/active", Token: "token", Proxy: true,
		})
	}
	return out
}

// A server that runs under 0.21.5 and that nobody changes goes on running, pod
// and players, when the panel is upgraded: the pod this release would render
// for it waits for its next start.
func TestAnUpgradeFrom0215RestartsNoGame(t *testing.T) {
	if path := os.Getenv("QUETZAL_WRITE_RELEASED"); path != "" {
		out := map[string]map[string]*appsv1.Deployment{}
		for _, c := range releasedServers() {
			out[c.name] = releasedPods(c, panelReleased)
			for _, d := range out[c.name] {
				keepHelperImage(nil, d, panelReleased) // as first applied
			}
		}
		b, err := json.MarshalIndent(out, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(released0215)
	if err != nil {
		t.Fatal(err)
	}
	released := map[string]map[string]*appsv1.Deployment{}
	if err := json.Unmarshal(b, &released); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, c := range releasedServers() {
		for kind, want := range releasedPods(c, panelNext) {
			live := released[c.name][kind]
			if live == nil {
				t.Errorf("%s, %s: not in %s", c.name, kind, released0215)
				continue
			}
			seen++
			live.Status.ReadyReplicas = 1 // it runs
			if live.Annotations[podSpecAnnotation] == "" {
				t.Fatalf("%s, %s: the released pod carries no %s", c.name, kind, podSpecAnnotation)
			}
			kept := keepHelperImage(live, want, panelNext)
			if rolls(live, want) {
				t.Errorf("%s, %s: the upgrade restarts it", c.name, kind)
			}
			if !kept || !equality.Semantic.DeepEqual(want.Spec.Template, live.Spec.Template) {
				t.Errorf("%s, %s: the upgrade changes the pod of a running server%s", c.name, kind, podDifference(live, want))
			}
		}
	}
	if seen < len(releasedServers()) {
		t.Errorf("%d pods compared", seen)
	}
}

// podDifference names what differs between two pods' containers, for a failure
// to say where to look.
func podDifference(live, want *appsv1.Deployment) string {
	containers := func(d *appsv1.Deployment) map[string]corev1.Container {
		out := map[string]corev1.Container{}
		spec := d.Spec.Template.Spec
		for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
			out[c.Name] = c
		}
		return out
	}
	was, is := containers(live), containers(want)
	var diff []string
	for name, c := range is {
		old, ok := was[name]
		if !ok {
			diff = append(diff, name+" (new)")
			continue
		}
		if !equality.Semantic.DeepEqual(c.Resources, old.Resources) {
			diff = append(diff, name+": resources")
		}
		if !equality.Semantic.DeepEqual(c.Env, old.Env) {
			diff = append(diff, name+": env")
		}
		if !equality.Semantic.DeepEqual(c.Command, old.Command) || !equality.Semantic.DeepEqual(c.Args, old.Args) {
			diff = append(diff, name+": command")
		}
	}
	if len(diff) == 0 {
		return ""
	}
	sort.Strings(diff)
	out := ":"
	for _, d := range diff {
		out += " " + d + ";"
	}
	return out
}
