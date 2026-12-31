package httpapi

import (
	"context"
	"errors"
	"io"
	"time"

	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type podRoute struct {
	ca.Profile
	client *ca.Client
}
type podRoutes map[string]*podRoute

func (g *Gateway) podRoute(ctx context.Context, routes podRoutes, ns string) (*podRoute, error) {
	if r := routes[ns]; r != nil {
		return r, nil
	}
	r := &podRoute{Profile: ca.Profile{Mode: ca.Relay}}
	if g.clusterAccess != nil {
		cl, err := g.clusterForAgent(ctx, ns)
		if err != nil {
			return nil, err
		}
		if cl != nil {
			route, err := g.accessService.Select(ctx, clusterBinding(cl))
			if err != nil {
				return nil, err
			}
			if route.Unavailable {
				g.observeAccess(ctx, "lookup", route.Profile, "", "", "unavailable")
				log.FromContext(ctx).Info("cluster access lookup unavailable; using relay", "agent_namespace", ns, "reason", "STORE_UNAVAILABLE")
			}
			r.Profile = route.Profile
			if r.Mode == ca.Direct && cl.Spec.EffectiveManagementMode() != v1.ClusterManagementModeClusterAgent {
				return nil, ca.ErrConflict
			}
		}
	}
	routes[ns] = r
	return r, nil
}

func targetFor(p *v1.Pod, container string) ca.Target {
	return ca.Target{Namespace: p.Spec.PodNamespace, Name: p.Spec.PodName, UID: p.Labels[v1.PodLabelLocalPodUID], TaskUID: p.Labels[v1.PodLabelTaskUID], TaskName: p.Spec.TaskName, TaskNamespace: p.Spec.TaskNamespace, Container: container}
}

func validLocation(t ca.Target) bool {
	return len(validation.IsDNS1123Label(t.Namespace)) == 0 && len(validation.IsDNS1123Subdomain(t.Name)) == 0 && len(validation.IsDNS1123Label(t.Container)) == 0
}

func (g *Gateway) verifyRoute(ctx context.Context, r *podRoute, p *v1.Pod, t ca.Target) error {
	if p.UID == "" || p.DeletionTimestamp != nil || p.Namespace != r.Namespace || p.Labels[v1.PodLabelAgentScope] != r.Namespace || p.Name != t.UID || t.TaskUID == "" || t.TaskNamespace != r.Namespace || !validLocation(t) {
		return ca.ErrConflict
	}
	current, err := g.clusterForAgent(ctx, r.Namespace)
	if err != nil {
		return err
	}
	if current == nil || clusterBinding(current) != r.Binding || current.Spec.EffectiveManagementMode() != v1.ClusterManagementModeClusterAgent {
		return ca.ErrConflict
	}
	api := g.kubeClient.RlinfV1alpha1()
	task, err := api.Tasks(t.TaskNamespace).Get(ctx, t.TaskName, meta.GetOptions{})
	if err != nil {
		return err
	}
	if string(task.UID) != t.TaskUID || task.DeletionTimestamp != nil || tenant.IDOf(task) != tenant.IDOf(p) {
		return ca.ErrConflict
	}
	latest, err := api.Pods(p.Namespace).Get(ctx, p.Name, meta.GetOptions{})
	if err != nil {
		return err
	}
	if latest.UID != p.UID || latest.DeletionTimestamp != nil || tenant.IDOf(latest) != tenant.IDOf(p) || targetFor(latest, t.Container) != t {
		return ca.ErrConflict
	}
	profile, err := g.clusterAccess.Lookup(ctx, r.UID)
	if err != nil {
		return err
	}
	if profile != r.Profile {
		return ca.ErrConflict
	}
	return nil
}

// preparePod is the shared authorization-to-transport boundary for logs and
// terminals. A selected Direct route never becomes Relay on preparation errors.
func (g *Gateway) preparePod(ctx context.Context, routes podRoutes, p *v1.Pod, t ca.Target) (*podRoute, error) {
	if !validLocation(t) || p.DeletionTimestamp != nil {
		return nil, ca.ErrConflict
	}
	r, err := g.podRoute(ctx, routes, p.Namespace)
	if err != nil || r.Mode == ca.Relay {
		return r, err
	}
	if err := g.verifyRoute(ctx, r, p, t); err != nil {
		return r, err
	}
	if r.client == nil {
		r.client, err = g.accessService.DirectClient(ctx, r.Profile)
	}
	return r, err
}

const podLogBytes = 4 << 20

func readPodLogs(body io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(body, podLogBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > podLogBytes {
		return "", errors.New("pod log size limit exceeded")
	}
	return string(b), nil
}

func (g *Gateway) routedLogs(parent context.Context, routes podRoutes, agent string, p *v1.Pod, timestamps bool) (logs string, resultErr error) {
	start := time.Now()
	defer func() {
		var profile ca.Profile
		if r := routes[p.Namespace]; r != nil {
			profile = r.Profile
			g.measureAccess("logs", profile.Mode, start)
		}
		result := "success"
		if resultErr != nil {
			result = "failed"
		}
		g.observeAccess(parent, "logs", profile, string(p.UID), tenant.IDOf(p), result)
	}()
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	t := targetFor(p, "main")
	r, err := g.preparePod(ctx, routes, p, t)
	if err != nil {
		return "", err
	}
	if r.Mode == ca.Relay {
		return g.fetchPodLogs(ctx, agent, t.Namespace, t.Name, timestamps)
	}
	stream, err := r.client.LogsWithTimestamps(ctx, t, timestamps)
	if err != nil {
		return "", err
	}
	defer func() { _ = stream.Close() }()
	return readPodLogs(stream)
}
