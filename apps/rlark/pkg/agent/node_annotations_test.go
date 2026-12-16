package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/stretchr/testify/require"
)

func TestLocalNodeAnnotationsPersistenceFailureAndRecovery(t *testing.T) {
	for _, runtime := range []v1alpha1.AgentType{v1alpha1.AgentTypeDocker, v1alpha1.AgentTypeRaw} {
		t.Run(string(runtime), func(t *testing.T) {
			dir := t.TempDir()
			identity := apis.NodeServiceIdentity{ClusterID: "lab", TenantID: "tenant", NodeID: "machine", Runtime: runtime}
			desired := apis.NodeDesired{UID: "object", Generation: 1, NodeAnnotations: map[string]string{"note": "中文\nstructured text"}, NodeLabels: map[string]string{"team": "a"}}
			_, labelsStatus := maintainLocalNodeLabels(dir, identity, desired)
			require.Equal(t, v1alpha1.NodeLabelsApplied, labelsStatus.State)
			labelsBefore, err := os.ReadFile(filepath.Join(dir, "node-labels.json"))
			require.NoError(t, err)
			apply := func() (map[string]string, *v1alpha1.NodeAnnotationsStatus) {
				return maintainLocalNodeAnnotationsAt(dir, identity, desired, time.Now())
			}
			observed, status := apply()
			require.Equal(t, desired.NodeAnnotations, observed)
			require.Equal(t, v1alpha1.NodeAnnotationsApplied, status.State)
			path := filepath.Join(dir, "node-annotations.json")
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			observed, status = apply() // Restart/repeated pass reads authoritative file.
			require.Equal(t, v1alpha1.NodeAnnotationsApplied, status.State)
			require.Equal(t, desired.NodeAnnotations, observed)
			for _, invalid := range []map[string]string{{"bad key": "text"}, {"rlark.io/city": "text"}, {"huge": strings.Repeat("x", v1alpha1.NodeAnnotationsBudget)}} {
				desired.NodeAnnotations = invalid
				observed, status = apply()
				require.Equal(t, v1alpha1.NodeAnnotationsConflict, status.State)
				require.Equal(t, "InvalidNodeAnnotations", status.Reason)
				require.Equal(t, "中文\nstructured text", observed["note"])
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, before, after)
			}
			desired.Generation++
			desired.NodeAnnotations = map[string]string{"note": "updated"}
			observed, status = apply()
			require.Equal(t, v1alpha1.NodeAnnotationsApplied, status.State)
			require.Equal(t, "updated", observed["note"])
			// An unsafe file must not be overwritten; repairing permissions resumes.
			require.NoError(t, os.Chmod(path, 0644))
			_, status = apply()
			require.Equal(t, "LocalStatePermissionsInvalid", status.Reason)
			require.NoError(t, os.Chmod(path, 0600))
			desired.NodeAnnotations = nil
			observed, status = apply()
			require.Equal(t, v1alpha1.NodeAnnotationsApplied, status.State)
			require.NotNil(t, observed)
			require.Empty(t, observed)
			labelsAfter, err := os.ReadFile(filepath.Join(dir, "node-labels.json"))
			require.NoError(t, err)
			require.Equal(t, labelsBefore, labelsAfter)
			desired.UID = "replacement"
			_, status = apply()
			require.Equal(t, v1alpha1.NodeAnnotationsConflict, status.State)
			desired.UID = "object"
			identity.TenantID = "other"
			_, status = apply()
			require.Equal(t, v1alpha1.NodeAnnotationsConflict, status.State)
			require.NoError(t, os.WriteFile(path, []byte("broken"), 0600))
			_, status = apply()
			require.Equal(t, v1alpha1.NodeAnnotationsConflict, status.State)
		})
	}
}

func TestLocalNodeAnnotationsUnavailableDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	observed, status := maintainLocalNodeAnnotationsAt(dir, apis.NodeServiceIdentity{}, apis.NodeDesired{UID: "object", NodeAnnotations: map[string]string{"note": "text"}}, time.Now())
	require.Nil(t, observed)
	require.Equal(t, v1alpha1.NodeAnnotationsFailed, status.State)
}
