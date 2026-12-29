package reconciler

import (
	"context"
	"testing"

	applyconfigurations "k8s.io/client-go/applyconfigurations"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lolozini/quetzal/internal/models"
)

// Whatever variables an egg declares, the API server takes the Deployment.
func TestATemplateMayDeclareAGlobalVariable(t *testing.T) {
	for _, name := range []string{"PLAIN", "TZ", "HOME", "SERVER_PORT", "SERVER_MEMORY", "SERVER_IP", "STARTUP"} {
		s := &models.Server{Slug: "x", Namespace: "quetzal-srv-x", Image: "alpine:3.24",
			Resources: models.Resources{Memory: "1Gi"},
			Env:       map[string]string{name: "v"}, Ports: []models.PortSpec{{Name: "game", Port: 1234, Protocol: "TCP", Primary: true}}}
		tm := &models.Template{Startup: "true", DataPath: "/data"}
		cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).
			WithTypeConverters(applyconfigurations.NewTypeConverter(clientgoscheme.Scheme)).Build()
		d := BuildDeployment(s, tm, "sys:1", nil)
		if err := cl.Patch(context.Background(), d, client.Apply, client.FieldOwner("q"), client.ForceOwnership); err != nil {
			t.Errorf("variable %s: %v", name, err)
		}
		// The server's own zone goes before the panel's; the other globals say
		// what the server really has.
		for _, e := range gameEnv(s, tm, nil) {
			if e.Name == "TZ" && name == "TZ" && e.Value != "v" {
				t.Errorf("TZ = %q, want the server's", e.Value)
			}
		}
	}
}
