//go:build linux || darwin

package nodeserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSocketPublicationLockProcess(t *testing.T) {
	if path := os.Getenv("RLARK_TEST_SOCKET_LOCK"); path != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		file, err := acquireSocketLock(ctx, path)
		if file != nil {
			_ = file.Close()
		}
		require.ErrorIs(t, err, context.DeadlineExceeded)
		return
	}
	path := filepath.Join(t.TempDir(), "nodeserver.sock.lock")
	lock, err := acquireSocketLock(t.Context(), path)
	require.NoError(t, err)
	defer func() { _ = lock.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSocketPublicationLockProcess$")
	cmd.Env = append(os.Environ(), "RLARK_TEST_SOCKET_LOCK="+path)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	require.NoError(t, lock.Close())
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(filepath.Dir(path), "nodeserver.sock")
	_, p := prepareTestSocket(t, config)
	require.NoError(t, p.Publish(t.Context()))
}

func TestSocketPublicationRejectsSymlinkLock(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	require.NoError(t, os.Symlink("foreign", config.UnixSocketAddress+".lock"))
	_, _, err := config.ListenPrepared(t.Context())
	require.Error(t, err)
	target, err := os.Readlink(config.UnixSocketAddress + ".lock")
	require.NoError(t, err)
	require.Equal(t, "foreign", target)
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(config.UnixSocketAddress), ".nodeserver-*.sock"))
	require.NoError(t, err)
	// Reject the lock before creating a socket; preserve the foreign link.
	require.Empty(t, matches)
}
