package sharedcontrolshim

import (
	"context"
	"fmt"
	"strings"

	rlarkv1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ControlSource adapts the actual Task Host to the shared explicit scheduling
// shell. Namespaces are an assembly-selected placement boundary, not tenant
// identity. Host eligibility, claim admission and current Task identity remain
// authoritative on every pass.
type ControlSource struct {
	tasks      client.Client
	host       *host.Host
	namespaces []string
}

func NewControlRunner(tasks client.Client, h *host.Host, namespaces []string, options distributed.RunnerOptions) (*distributed.Runner, error) {
	if tasks == nil || h == nil || len(namespaces) == 0 {
		return nil, fmt.Errorf("control runner requires Task client, Host and explicit namespaces")
	}
	if err := h.Validate(); err != nil {
		return nil, err
	}
	for _, namespace := range namespaces {
		if namespace == "" || strings.Contains(namespace, "/") {
			return nil, fmt.Errorf("control runner requires nonempty namespace names")
		}
	}
	return distributed.NewWorkRunner(&ControlSource{tasks: tasks, host: h, namespaces: append([]string(nil), namespaces...)}, options)
}

func (s *ControlSource) ListKeys(ctx context.Context) ([]string, error) {
	var keys []string
	seen := make(map[string]bool)
	for _, namespace := range s.namespaces {
		list := &rlarkv1.TaskList{}
		if err := s.tasks.List(ctx, list, client.InNamespace(namespace)); err != nil {
			return nil, fmt.Errorf("scan control Tasks: %w", err)
		}
		for i := range list.Items {
			task := &list.Items[i]
			if !s.host.ShouldReconcile(task) {
				continue
			}
			key := task.Namespace + "/" + task.Name
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	return keys, nil
}

func (s *ControlSource) ReconcilePass(ctx context.Context, key string) (distributed.PassResult, error) {
	parts := strings.Split(key, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return distributed.PassResult{}, fault.New(fault.InvalidArgument, "invalid Task queue key")
	}
	allowed := false
	for _, namespace := range s.namespaces {
		if parts[0] == namespace {
			allowed = true
		}
	}
	if !allowed {
		return distributed.PassResult{}, fault.New(fault.PermissionDenied, "Task queue key outside control scope")
	}
	result, err := s.host.Reconcile(ctx, client.ObjectKey{Namespace: parts[0], Name: parts[1]})
	return distributed.PassResult{Outcome: result.Outcome, Retry: result.Retry, Reason: result.Reason}, err
}
