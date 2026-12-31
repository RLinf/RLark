package apis

import api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"

// UniversalPodTargets is a complete, node-scoped Server snapshot. Nodes must
// reauthorize an individual target before effects, and must not infer cleanup
// from an object omitted from this list.
type UniversalPodTargets struct {
	Node  api.UniversalPodNodeReference `json:"node"`
	Items []api.UniversalPod            `json:"items"`
}
