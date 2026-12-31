package httpapi

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestClusterInfoLogicalClientIdentity(t *testing.T) {
	tests := []struct {
		name      string
		cluster   rlarkv1alpha1.Cluster
		wantID    string
		wantAlias string
	}{
		{
			name: "canonical namespace derives logical client id",
			cluster: rlarkv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab"},
				Spec:       rlarkv1alpha1.ClusterSpec{AgentNamespace: "rlark-lab"},
			},
			wantID:    "rlark-lab",
			wantAlias: "lab",
		},
		{
			name: "conflict omits identity",
			cluster: rlarkv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab"},
				Spec:       rlarkv1alpha1.ClusterSpec{AgentNamespace: "rlark-lab"},
				Status: rlarkv1alpha1.ClusterStatus{Conditions: []metav1.Condition{{
					Type:   rlarkv1alpha1.ConditionTypeValidated,
					Status: metav1.ConditionFalse,
					Reason: "AgentNamespaceConflict",
				}}},
			},
			wantID: "rlark-lab",
		},
		{
			name: "non canonical namespace omits identity",
			cluster: rlarkv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab"},
				Spec:       rlarkv1alpha1.ClusterSpec{AgentNamespace: "clusters"},
			},
			wantID: "rlark-lab",
		},
		{
			name: "invalid dns suffix omits identity",
			cluster: rlarkv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "rlark-Bad"},
				Spec:       rlarkv1alpha1.ClusterSpec{AgentNamespace: "rlark-Bad"},
			},
			wantID: "rlark-Bad",
		},
		{
			name: "missing namespace omits identity",
			cluster: rlarkv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab"},
			},
			wantID: "rlark-lab",
		},
		{
			name: "suffix over 57 characters omits identity",
			cluster: rlarkv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "rlark-long"},
				Spec: rlarkv1alpha1.ClusterSpec{
					AgentNamespace: "rlark-" + strings.Repeat("a", 58),
				},
			},
			wantID: "rlark-long",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := buildClusterInfo(tt.cluster, nil, 0)
			if info.ID != tt.wantID {
				t.Fatalf("id = %q, want %q", info.ID, tt.wantID)
			}
			if info.ClientID != tt.wantAlias {
				t.Fatalf("clientId = %q, want %q", info.ClientID, tt.wantAlias)
			}
		})
	}
}
