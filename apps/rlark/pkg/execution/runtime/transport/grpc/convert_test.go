package grpc

import (
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"testing"
)

func TestTaskIdentityTransportsTenantPlacement(t *testing.T) {
	for _, tenantID := range []string{"", "default", "te-1234567890abcdef"} {
		task := agentruntime.TaskIdentity{Logical: agentruntime.LogicalTaskID{Namespace: "cluster", Name: "task"}, TenantID: tenantID, ObjectUID: "uid", Generation: 2}
		got, err := fromWireTask(toWireTask(task))
		if err != nil || got != task {
			t.Fatalf("round-trip tenant %q: got %+v, error %v", tenantID, got, err)
		}
	}
}
