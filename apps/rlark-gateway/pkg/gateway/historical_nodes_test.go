package gateway

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func checkHistoricalNodeImport(t *testing.T, first *Gateway) {
	t.Helper()
	ctx := t.Context()
	old := metav1.NewTime(time.Now().Add(-time.Hour))
	inventory := rlarkfake.NewSimpleClientset(
		&api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "registered", CreationTimestamp: old}, Spec: api.ClusterSpec{AgentNamespace: "rlark-first"}},
		&api.Node{ObjectMeta: metav1.ObjectMeta{Name: "legacy", Namespace: "rlark-first", CreationTimestamp: old}},
	)
	require.NoError(t, first.importLegacyNodeGrants(ctx, inventory))
	var assigned string
	require.NoError(t, first.applicationDB.DB().QueryRowContext(ctx,
		"SELECT tenant_id FROM resource_usage_bindings WHERE resource_kind = 'Node' AND resource_name = 'legacy'").Scan(&assigned))
	require.Equal(t, "default", assigned)
}
