//go:build linux

package agent

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
)

func TestDockerBackendProbeIsOptionalReadOnlyAndDoesNotFollowRedirects(t *testing.T) {
	config := DefaultConfig()
	config.AgentType = string(v1alpha1.AgentTypeDocker)
	a := &Agent{config: config}
	require.Equal(t, "NotConfigured", a.probeNodeBackend(context.Background()).State)
	path := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", path)
	require.NoError(t, err)
	var mode, requests atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/version" {
			t.Errorf("unexpected Docker operation: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch mode.Load() {
		case 0:
			_, _ = w.Write([]byte(`{"Version":"27.0"}`))
		case 1:
			http.Redirect(w, r, "/containers/json", http.StatusFound)
		default:
			_, _ = w.Write([]byte(`not-json`))
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		require.ErrorIs(t, <-done, http.ErrServerClosed)
	})
	a.config.DockerEndpoint = "unix://" + path
	result := a.probeNodeBackend(context.Background())
	require.Equal(t, "Available", result.State)
	require.Equal(t, "27.0", result.Version)
	mode.Store(1)
	require.Equal(t, "Unavailable", a.probeNodeBackend(context.Background()).State)
	require.Equal(t, int32(2), requests.Load())
	mode.Store(2)
	require.Equal(t, "Unavailable", a.probeNodeBackend(context.Background()).State)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Equal(t, "Unavailable", a.probeNodeBackend(ctx).State)
}
