package agent

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type localNodeAnnotationState struct {
	Version     int               `json:"version"`
	ClusterID   string            `json:"clusterID"`
	TenantID    string            `json:"tenantID"`
	NodeID      string            `json:"nodeID"`
	UID         string            `json:"uid"`
	Annotations map[string]string `json:"annotations"`
}

func maintainLocalNodeAnnotationsAt(dir string, identity apis.NodeServiceIdentity, desired apis.NodeDesired, now time.Time) (map[string]string, *v1alpha1.NodeAnnotationsStatus) {
	status := &v1alpha1.NodeAnnotationsStatus{ObservedGeneration: desired.Generation, DesiredRevision: v1alpha1.NodeAnnotationsRevision(desired.NodeAnnotations), ObservedAt: metav1.NewTime(now), State: v1alpha1.NodeAnnotationsFailed, Reason: "LocalStateUnavailable"}
	path := filepath.Join(dir, "node-annotations.json")
	if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Mode().Perm() != 0600) {
		status.Reason = "LocalStatePermissionsInvalid"
		return nil, status
	}
	state := localNodeAnnotationState{}
	data, err := readNodeState(path)
	if err == nil {
		if json.Unmarshal(data, &state) != nil || state.Version != 1 || state.ClusterID != identity.ClusterID || state.TenantID != identity.TenantID || state.NodeID != identity.NodeID || state.UID != desired.UID || state.Annotations == nil || v1alpha1.ValidateNodeAnnotations(state.Annotations) != nil {
			status.State, status.Reason = v1alpha1.NodeAnnotationsConflict, "LocalStateIdentityConflict"
			return nil, status
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, status
	}
	if err := v1alpha1.ValidateNodeAnnotations(desired.NodeAnnotations); err != nil {
		status.State, status.Reason = v1alpha1.NodeAnnotationsConflict, "InvalidNodeAnnotations"
		return maps.Clone(state.Annotations), status
	}
	annotations := maps.Clone(desired.NodeAnnotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	next := localNodeAnnotationState{Version: 1, ClusterID: identity.ClusterID, TenantID: identity.TenantID, NodeID: identity.NodeID, UID: desired.UID, Annotations: annotations}
	if state.UID != desired.UID || !maps.Equal(state.Annotations, annotations) {
		data, err = json.Marshal(next)
		if err == nil {
			err = writeNodeState(dir, path, data)
		}
		if err != nil {
			return maps.Clone(state.Annotations), status
		}
	}
	status.State, status.Reason, status.AppliedRevision = v1alpha1.NodeAnnotationsApplied, "AnnotationsApplied", status.DesiredRevision
	return annotations, status
}
