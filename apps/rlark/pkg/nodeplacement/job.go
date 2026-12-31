package nodeplacement

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// JobPlacementError describes a current-state placement rejection, not an API outage.
//
// The selector-based zero-match reasons carry more than a bare "no match" so a
// caller can tell an unjudgeable Node apart from a real mismatch:
//
//   - "unreported": the selector asks for a native label and Nodes in Nodes have
//     no status.observedNodeLabels, usually an outdated Node CRD or an Agent
//     that has not reported yet.
//   - "nomatch": Selector matched 0 of Candidates tenant-local Nodes.
//   - "excluded": Selector matched Matched Nodes, but all of them (listed in
//     Nodes) were rejected by native Pod constraints.
type JobPlacementError struct {
	Reason, Node, Cluster, Task string
	Message                     capabilityMessage

	Candidates int
	Matched    int
	Selector   map[string]string
	Nodes      []string
}

func (e *JobPlacementError) Error() string {
	switch e.Reason {
	case "ambiguousDockerNode":
		return fmt.Sprintf("Docker task template %q matches %d eligible nodes in the target namespace; narrow the selector to one node", e.Task, e.Matched)
	case "nomatch":
		return fmt.Sprintf("no Node matches the nodeSelector %s of task template %q: 0 of %d candidate Nodes in this tenant matched; verify nodeSelector against the node labels", formatSelector(e.Selector), e.Task, e.Candidates)
	case "unreported":
		return fmt.Sprintf("placement of task template %q cannot be evaluated: %d Nodes in this tenant (%s) have not reported status.observedNodeLabels, which usually means the Node CRD is outdated or the Agent has not reported yet; run \"rlarkadm upgrade\" to upgrade the CRD and retry", e.Task, len(e.Nodes), strings.Join(e.Nodes, ", "))
	case "excluded":
		return fmt.Sprintf("the nodeSelector %s of task template %q matched %d Nodes (%s), but all were excluded by native Pod constraints (nodeName, host labels, resources, GPU, or affinity); check the Pod template resources and affinity", formatSelector(e.Selector), e.Task, e.Matched, strings.Join(e.Nodes, ", "))
	case "nocluster":
		return fmt.Sprintf("node %s used by the job does not belong to an available cluster", e.Node)
	case "unschedulable":
		return fmt.Sprintf("node %s used by the job is currently unschedulable", e.Node)
	case "unsupported":
		msg := fmt.Sprintf("task template %q cannot run on node %s", e.Task, e.Node)
		if e.Message.EN != "" {
			msg += ": " + e.Message.EN
		}
		return msg
	default:
		return fmt.Sprintf("the cluster %s of node %s used by the job is unavailable or delisted", e.Cluster, e.Node)
	}
}

// ErrReadPlacementState means the preflight could not read the management API,
// not that the submitted placement was rejected.
var ErrReadPlacementState = errors.New("cannot read placement state")

// ValidateJob checks selector-based placement against current management state.
// It is a preflight check, not a reservation or a guarantee of later scheduling.
func ValidateJob(ctx context.Context, client versioned.Interface, job *api.Job) error {
	return ValidateJobWithGrants(ctx, client, job, nil)
}

// ValidateJobWithGrants uses only unambiguous grants when supplied. A nil
// map selects legacy ownership checks. An empty map grants no Nodes.
func ValidateJobWithGrants(ctx context.Context, client versioned.Interface, job *api.Job, grants map[string]bool) error {
	clusters, err := client.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("%w: list Clusters for Job %q: %w", ErrReadPlacementState, job.Name, err)
	}
	byNamespace := map[string]*api.Cluster{}
	for i := range clusters.Items {
		cluster := &clusters.Items[i]
		if _, exists := byNamespace[cluster.Spec.AgentNamespace]; exists {
			byNamespace[cluster.Spec.AgentNamespace] = nil
		} else {
			byNamespace[cluster.Spec.AgentNamespace] = cluster
		}
	}
	for i := range job.Spec.Tasks {
		task := &job.Spec.Tasks[i]
		if err := nodemetadata.ValidateSelector(task.Placement.NodeSelector); err != nil {
			return err
		}
		docker := IsUniversalPod(task)
		if !docker && len(task.Placement.NodeSelector) == 0 {
			continue
		}
		nodes, err := client.RlinfV1alpha1().Nodes(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("%w: list Nodes for Job %q: %w", ErrReadPlacementState, job.Name, err)
		}
		var blocked *JobPlacementError
		available := false
		var dockerNodes []api.Node
		now := time.Now()
		// A zero-match outcome is ambiguous: MatchesSelector folds "field never
		// reported" and "value does not match" into the same false, and a Node can
		// also match the selector yet be rejected by native Pod constraints.
		// Track each cause so the caller can explain the real one.
		candidates := 0
		selectorMatches := 0
		var unreportedNodes []string
		var excludedNodes []string
		// Description-based selectors can be satisfied from administrator
		// annotations alone, so a Node without observedNodeLabels is only
		// unjudgeable when the selector also asks for a native label.
		needsObservedLabels := selectorNeedsObservedLabels(task.Placement.NodeSelector)
		counts := make(map[string]int, len(nodes.Items))
		for j := range nodes.Items {
			counts[nodes.Items[j].Name]++
		}
		for j := range nodes.Items {
			node := &nodes.Items[j]
			// A placement grant cannot change the tenant of a Docker node session.
			if docker && tenant.IDOf(node) != tenant.IDOf(job) {
				continue
			}
			if grants != nil {
				if !grants[node.Name] || counts[node.Name] != 1 {
					continue
				}
			} else if tenant.IDOf(node) != tenant.IDOf(job) {
				continue
			}
			candidates++
			matched, err := nodemetadata.MatchesSelector(node, task.Placement.NodeSelector)
			if err != nil {
				return fmt.Errorf("node %s/%s: %w", node.Namespace, node.Name, err)
			}
			if !matched {
				// A Node that never reported observedNodeLabels cannot satisfy a
				// native-label selector; report that separately from a real mismatch.
				if needsObservedLabels && node.Status.ObservedNodeLabels == nil {
					unreportedNodes = append(unreportedNodes, node.Name)
				}
				continue
			}
			selectorMatches++
			if task.Workload.Template != nil {
				matched, err = MatchesPod(ObservedNative(node), &task.Workload.Template.Spec)
				if err != nil {
					return err
				}
				if !matched {
					excludedNodes = append(excludedNodes, node.Name)
					continue
				}
			}
			cluster := byNamespace[node.Namespace]
			rejection := &JobPlacementError{Node: node.Name, Task: task.Name}
			switch {
			case cluster == nil:
				rejection.Reason = "nocluster"
			case docker && UniversalPodEligible(node, cluster, now) != nil:
				rejection.Reason = "unavailable"
				rejection.Cluster = cluster.Name
			case docker:
				dockerNodes = append(dockerNodes, *node)
				continue
			case !ClusterAcceptsWorkloads(cluster) || nodemetadata.ValidateKubernetesScope(node, cluster) != nil:
				rejection.Reason = "unavailable"
				rejection.Cluster = cluster.Name
			case !Ready(node.Status.Conditions):
				rejection.Reason = "unschedulable"
			case !supportsTask(node, task, rejection):
				rejection.Reason = "unsupported"
			default:
				available = true
			}
			if available {
				break
			}
			if blocked == nil {
				blocked = rejection
			}
		}
		if len(dockerNodes) > 0 {
			if _, err := SelectDockerNode(task.Name, "", dockerNodes); err != nil {
				return err
			}
			continue
		}
		if available {
			continue
		}
		if blocked != nil {
			return blocked
		}
		sort.Strings(unreportedNodes)
		sort.Strings(excludedNodes)
		mismatch := &JobPlacementError{
			Task:       task.Name,
			Candidates: candidates,
			Matched:    selectorMatches,
			Selector:   task.Placement.NodeSelector,
		}
		switch {
		case len(unreportedNodes) != 0:
			mismatch.Reason = "unreported"
			mismatch.Nodes = unreportedNodes
		case selectorMatches == 0:
			mismatch.Reason = "nomatch"
		default:
			mismatch.Reason = "excluded"
			mismatch.Nodes = excludedNodes
		}
		return mismatch
	}
	return nil
}

// formatSelector renders a nodeSelector as a stable, sorted key=value list so
// placement errors read the same regardless of map iteration order.
func formatSelector(selector map[string]string) string {
	parts := make([]string, 0, len(selector))
	for key, value := range selector {
		parts = append(parts, key+"="+value)
	}
	sort.Strings(parts)
	return "{" + strings.Join(parts, ", ") + "}"
}

// selectorNeedsObservedLabels reports whether a selector contains a key that can
// only be resolved from status.observedNodeLabels. Description keys fall back to
// administrator annotations, so they stay judgeable on a Node that has not
// reported yet.
func selectorNeedsObservedLabels(selector map[string]string) bool {
	for key := range selector {
		if !nodemetadata.IsDescription(key) {
			return true
		}
	}
	return false
}
