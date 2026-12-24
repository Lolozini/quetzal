package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// maxNodePortMoves bounds how many times one pass draws another node port for
// a Service the cluster keeps refusing: a range crowded with other Services
// is better reported than walked through.
const maxNodePortMoves = 5

// nodePortField is the field the apiserver names when it refuses a node port.
var nodePortField = regexp.MustCompile(`^spec\.ports\[(\d+)\]\.nodePort$`)

// takenNodePorts reads, from the apiserver's refusal of svc, the node ports it
// has already given to another Service ("spec.ports[0].nodePort: Invalid
// value: 30100: provided port is already allocated").
func takenNodePorts(err error, svc *corev1.Service) []int32 {
	if err == nil || !apierrors.IsInvalid(err) {
		return nil
	}
	var status apierrors.APIStatus
	if !errors.As(err, &status) || status.Status().Details == nil {
		return nil
	}
	var out []int32
	seen := map[int32]bool{}
	for _, c := range status.Status().Details.Causes {
		m := nodePortField.FindStringSubmatch(c.Field)
		if m == nil || !strings.Contains(c.Message, "already allocated") {
			continue
		}
		i, err := strconv.Atoi(m[1])
		if err != nil || i >= len(svc.Spec.Ports) {
			continue
		}
		if np := svc.Spec.Ports[i].NodePort; np != 0 && !seen[np] {
			seen[np] = true
			out = append(out, np)
		}
	}
	return out
}

// applyNodePortService applies a Service whose node ports come from the pool.
// The pool only knows Quetzal's own allocations, and the range it draws from
// is by default the cluster's whole range, which Traefik's LoadBalancer
// Service or any other NodePort Service draws from too: the cluster then
// refuses the Service, on every pass, for a port it already gave away. move
// gives the Service another port for each of those, and build makes the
// Service again with it (see drawAnotherPort).
func (r *Reconciler) applyNodePortService(ctx context.Context, build func() *corev1.Service, move func(taken int32) error) error {
	for moves := 0; ; moves++ {
		svc := build()
		err := r.apply(ctx, svc)
		taken := takenNodePorts(err, svc)
		if len(taken) == 0 || moves == maxNodePortMoves {
			return err
		}
		for _, p := range taken {
			if mErr := move(p); mErr != nil {
				return fmt.Errorf("%w (and no other node port could be drawn: %v)", err, mErr)
			}
		}
	}
}

// drawAnotherPort gives the server's port named key another node port than the
// one the cluster refused, which goes back to the pool when one of Quetzal's
// own Services holds it and is set aside for good when another does.
func (r *Reconciler) drawAnotherPort(ctx context.Context, s *models.Server, key string, taken int32) (int32, error) {
	ours, err := r.holdsNodePort(ctx, taken)
	if err != nil {
		return 0, err
	}
	if ours {
		log.Printf("server %s: node port %d is still held by the Service of another server", s.Slug, taken)
		return r.Store.RedrawNodePort(s.ID, key, taken, r.NodePortMin, r.NodePortMax)
	}
	log.Printf("server %s: node port %d belongs to a Service outside Quetzal", s.Slug, taken)
	return r.Store.SetAsideNodePort(s.ID, key, taken, r.NodePortMin, r.NodePortMax)
}

// holdsNodePort reports whether a Service in one of Quetzal's namespaces holds
// a node port. One being deleted, whose Services may no longer be readable, is
// taken to hold it: what it held is about to be free.
func (r *Reconciler) holdsNodePort(ctx context.Context, port int32) (bool, error) {
	var nss corev1.NamespaceList
	if err := r.Client.List(ctx, &nss, client.MatchingLabels{managedByLabel: managedByValue}); err != nil {
		return false, err
	}
	for i := range nss.Items {
		ns := &nss.Items[i]
		if r.checkNamespaceOwner(ns, nil) != nil {
			continue
		}
		var svcs corev1.ServiceList
		if err := r.Client.List(ctx, &svcs, client.InNamespace(ns.Name)); err != nil {
			if ns.DeletionTimestamp != nil {
				return true, nil
			}
			return false, err
		}
		for _, svc := range svcs.Items {
			for _, p := range svc.Spec.Ports {
				if p.NodePort == port {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// moveGamePort gives the server's ports published on node port taken another
// node port, and says so: the address players were given, on the port the
// cluster refused, never reached this server.
func (r *Reconciler) moveGamePort(ctx context.Context, s *models.Server, taken int32) error {
	var number int32
	for _, p := range s.Ports {
		if p.NodePort == taken {
			number = p.Port
			break
		}
	}
	if number == 0 {
		return fmt.Errorf("no port of the server is on node port %d", taken)
	}
	np, err := r.drawAnotherPort(ctx, s, store.NodePortKey(number), taken)
	if err != nil {
		return err
	}
	if err := r.Store.RepointServerNodePort(s.ID, taken, np); err != nil {
		return err
	}
	for i := range s.Ports {
		if s.Ports[i].NodePort == taken {
			s.Ports[i].NodePort = np
		}
	}
	log.Printf("server %s: port %d moves from node port %d to %d", s.Slug, number, taken, np)
	r.emitEvent(s, models.EventServerPortMoved, note.Newf("port_moved",
		note.Params{"port": number, "nodePort": np, "taken": taken},
		"port %d is published on node port %d: the cluster had already given node port %d to another Service", number, np, taken))
	return nil
}

// moveSFTPPort does the same for the SFTP Service, whose node port is read
// from the pool on every pass.
func (r *Reconciler) moveSFTPPort(ctx context.Context, s *models.Server, taken int32) (int32, error) {
	np, err := r.drawAnotherPort(ctx, s, SFTPPortName, taken)
	if err != nil {
		return 0, err
	}
	log.Printf("server %s: SFTP moves from node port %d to %d", s.Slug, taken, np)
	r.emitEvent(s, models.EventServerPortMoved, note.Newf("sftp_port_moved",
		note.Params{"nodePort": np, "taken": taken},
		"SFTP is published on node port %d: the cluster had already given node port %d to another Service", np, taken))
	return np, nil
}
