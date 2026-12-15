package apis

import (
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
)

func TestNodeServiceIdentityRejectsInvalidScope(t *testing.T) {
	valid := map[string]string{MetaCertRole: NodeServiceRole, MetaAgentID: "lab", MetaNodeID: "machine", MetaNodeRuntime: "Raw", MetaNodeTenantID: tenant.DefaultID}
	_, err := NodeIdentityFromMetadata(valid)
	require.NoError(t, err)
	for _, tc := range []struct{ key, value string }{{MetaAgentID, "lab.example"}, {MetaAgentID, strings.Repeat("a", 60)}, {MetaNodeTenantID, ""}, {MetaNodeTenantID, "bad tenant"}, {MetaCertRole, "agent"}, {MetaNodeID, ""}} {
		t.Run(tc.key+tc.value, func(t *testing.T) {
			meta := make(map[string]string, len(valid))
			for key, value := range valid {
				meta[key] = value
			}
			meta[tc.key] = tc.value
			_, err := NodeIdentityFromMetadata(meta)
			require.Error(t, err)
		})
	}
}
