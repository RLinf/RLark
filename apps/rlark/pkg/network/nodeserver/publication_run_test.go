package nodeserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRunSocketConflictDoesNotBecomeReady(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	require.NoError(t, os.WriteFile(config.UnixSocketAddress, []byte("foreign"), 0600))
	s := NewNodeServer[testPodCred](config, nil, nil, nil, nil, nil)
	lifecycle := &testLifecycle{ready: make(chan bool, 4)}
	require.ErrorIs(t, s.Run(t.Context(), lifecycle), ErrSocketPublicationConflict)
	select {
	case ready := <-lifecycle.ready:
		require.False(t, ready)
	default:
	}
	data, err := os.ReadFile(config.UnixSocketAddress)
	require.NoError(t, err)
	require.Equal(t, "foreign", string(data))
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(config.UnixSocketAddress), ".nodeserver-*.sock"))
	require.NoError(t, err)
	require.Empty(t, matches)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err = s.localServiceDialer(ctx)
	require.Error(t, err, "failed startup kept private HTTP accepting")
}
