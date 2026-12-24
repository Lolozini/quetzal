package reconciler

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"

	"github.com/lolozini/quetzal/internal/models"
)

// asKubelet gives a container's variables as the kubelet does: $(NAME) is an
// earlier variable's value and $$ a $ (k8s.io/kubernetes/third_party/forked/golang/expansion).
func asKubelet(env []corev1.EnvVar, secret string) map[string]string {
	out := map[string]string{}
	for _, e := range env {
		if e.ValueFrom != nil {
			out[e.Name] = secret
			continue
		}
		var b strings.Builder
		for v := e.Value; v != ""; {
			end := strings.Index(v, ")")
			switch {
			case strings.HasPrefix(v, "$$"):
				b.WriteByte('$')
				v = v[2:]
			case strings.HasPrefix(v, "$(") && end > 0:
				if known, ok := out[v[2:end]]; ok {
					b.WriteString(known)
				} else {
					b.WriteString(v[:end+1])
				}
				v = v[end+1:]
			default:
				b.WriteByte(v[0])
				v = v[1:]
			}
		}
		out[e.Name] = b.String()
	}
	return out
}

// What a user writes reaches the game and the install as written.
func TestVariablesReachTheContainerAsWritten(t *testing.T) {
	s, tmpl := serverWithHelpers()
	tmpl.Install = &models.InstallScript{Script: "echo $$ $(id)"}
	s.InstallWipe, s.InstallKeep = true, []string{"world", "$(RCON_PASSWORD)"}
	s.Env = map[string]string{"MOTD": "$(RCON_PASSWORD)", "PASS": "a$$b$c", "PLAIN": "x$y", "ZED": "$(PASS)"}
	d := BuildDeployment(s, tmpl, panelV1, []string{"RCON_PASSWORD"})
	spec := d.Spec.Template.Spec
	seen := 0
	for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
		got := asKubelet(c.Env, "the-secret")
		for name, value := range got {
			if name != "RCON_PASSWORD" && strings.Contains(value, "the-secret") {
				t.Errorf("%s: %s holds the secret: %q", c.Name, name, value)
			}
		}
		if _, ok := got["PASS"]; !ok {
			continue
		}
		seen++
		for name, want := range s.Env {
			if got[name] != want {
				t.Errorf("%s: %s = %q, want %q", c.Name, name, got[name], want)
			}
		}
		if c.Name == InstallContainer {
			if keep := got["QUETZAL_INSTALL_KEEP"]; !strings.HasPrefix(keep, "world\n$(RCON_PASSWORD)\n") {
				t.Errorf("paths kept: %q", keep)
			}
			if script := got["QUETZAL_INSTALL_USER_SCRIPT"]; script != tmpl.Install.Script {
				t.Errorf("install script: %q", script)
			}
		}
	}
	if seen != 3 {
		t.Errorf("%d containers have the server's variables, want the install, the config and the game", seen)
	}

	// A running game keeps what an earlier release gave it until it restarts.
	live := d.DeepCopy()
	undo0215(live)
	if v := envValue(live.Spec.Template.Spec.Containers[0].Env, "PASS"); v != "a$$b$c" {
		t.Errorf("as 0.21 gave it, PASS = %q", v)
	}
	keepHelperImage(nil, live, panelV1)
	want := BuildDeployment(s, tmpl, panelV2, []string{"RCON_PASSWORD"})
	if !keepHelperImage(live, want, panelV2) || !equality.Semantic.DeepEqual(want.Spec.Template, live.Spec.Template) {
		t.Error("the upgrade restarts a running server whose variables hold a $$")
	}
}
