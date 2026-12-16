package nodeserver

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func prepareTestSocket(t *testing.T, config Config) (net.Listener, *SocketPublication) {
	t.Helper()
	l, p, err := config.ListenPrepared(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = l.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Cleanup(ctx)
	})
	return l, p
}

func TestPrepareFailureCleanup(t *testing.T) {
	for _, failure := range []string{"unusable lock", "invalid stable entry"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			config := DefaultConfig()
			config.UnixSocketAddress = filepath.Join(dir, "nodeserver.sock")
			if failure == "unusable lock" {
				require.NoError(t, os.Mkdir(config.UnixSocketAddress+".lock", 0700))
			} else {
				require.NoError(t, os.WriteFile(config.UnixSocketAddress, []byte("operator-owned"), 0600))
			}
			listener, publication, err := config.ListenPrepared(t.Context())
			require.Error(t, err)
			require.Nil(t, listener)
			require.Nil(t, publication)
			private, err := filepath.Glob(filepath.Join(dir, ".nodeserver-*.sock"))
			require.NoError(t, err)
			require.Empty(t, private)
			if failure == "invalid stable entry" {
				data, err := os.ReadFile(config.UnixSocketAddress)
				require.NoError(t, err)
				require.Equal(t, "operator-owned", string(data))
				require.NoError(t, os.Remove(config.UnixSocketAddress))
			} else {
				require.NoError(t, os.Remove(config.UnixSocketAddress+".lock"))
			}
			// Once the operator resolves the cause, preparation can recover.
			_, recovered := prepareTestSocket(t, config)
			require.NoError(t, recovered.Publish(t.Context()))
		})
	}
}

func TestSocketPublicationRejectsStaleAndRepeatedSwitch(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	_, old := prepareTestSocket(t, config)
	require.NoError(t, old.Publish(t.Context()))
	_, stale := prepareTestSocket(t, config)
	_, next := prepareTestSocket(t, config)
	require.NoError(t, next.Publish(t.Context()))
	info, err := os.Lstat(config.UnixSocketAddress)
	require.NoError(t, err)
	require.NoError(t, next.Publish(t.Context()))
	after, err := os.Lstat(config.UnixSocketAddress)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, after), "idempotent publish changed the link")
	require.ErrorIs(t, stale.Publish(t.Context()), ErrSocketPublicationConflict)
	require.ErrorIs(t, old.Publish(t.Context()), ErrSocketPublicationConflict)
	require.Equal(t, filepath.Base(next.InstanceAddress()), readSocketLink(t, config.UnixSocketAddress))
}

func TestSocketPublicationConcurrentCandidates(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	_, a := prepareTestSocket(t, config)
	_, b := prepareTestSocket(t, config)
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, p := range []*SocketPublication{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results <- p.Publish(t.Context()) }()
	}
	close(start)
	wg.Wait()
	first, second := <-results, <-results
	require.True(t, (first == nil && errors.Is(second, ErrSocketPublicationConflict)) || (second == nil && errors.Is(first, ErrSocketPublicationConflict)))
}

func TestSocketPublicationPredecessorExitAndRestart(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	listener, old := prepareTestSocket(t, config)
	require.NoError(t, old.Publish(t.Context()))
	_, stale := prepareTestSocket(t, config)
	require.NoError(t, listener.Close())
	require.NoError(t, old.Cleanup(t.Context()))
	// The predecessor's disappearance invalidates a ticket prepared while it
	// was present. Restarting prepares fresh evidence; it does not mutate a ticket.
	require.ErrorIs(t, stale.Publish(t.Context()), ErrSocketPublicationConflict)
	_, next := prepareTestSocket(t, config)
	require.NoError(t, next.Publish(t.Context()))
	require.Equal(t, filepath.Base(next.InstanceAddress()), readSocketLink(t, config.UnixSocketAddress))
}

func TestSocketCleanupPreservesReplacement(t *testing.T) {
	for _, kind := range []string{"socket", "file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			config := DefaultConfig()
			config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
			l, p := prepareTestSocket(t, config)
			require.NoError(t, os.Rename(p.instance, p.instance+".original"))
			t.Cleanup(func() { _ = os.Remove(p.instance + ".original"); _ = os.Remove(p.instance) })
			switch kind {
			case "socket":
				replacement, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.instance, Net: "unix"})
				require.NoError(t, err)
				t.Cleanup(func() { _ = replacement.Close() })
			case "file":
				require.NoError(t, os.WriteFile(p.instance, []byte("foreign"), 0600))
			case "symlink":
				require.NoError(t, os.Symlink("foreign", p.instance))
			}
			before, err := os.Lstat(p.instance)
			require.NoError(t, err)
			require.ErrorIs(t, p.Publish(t.Context()), ErrSocketPublicationConflict)
			require.NoError(t, l.Close())
			require.ErrorIs(t, p.Cleanup(t.Context()), ErrSocketPublicationConflict)
			after, err := os.Lstat(p.instance)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
		})
	}
}

func TestSocketPublicationClosedListenerAndCleanupOrder(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	l, p := prepareTestSocket(t, config)
	require.ErrorIs(t, p.Cleanup(t.Context()), ErrSocketPublicationConflict)
	require.NoError(t, l.Close())
	require.ErrorIs(t, p.Publish(t.Context()), ErrSocketPublicationConflict)
	require.NoError(t, p.Cleanup(t.Context()))
	require.NoError(t, p.Cleanup(t.Context()))
}

func TestSocketPublicationPreservesUnknownStableEntries(t *testing.T) {
	for name, target := range map[string]string{"file": "", "foreign": "foreign.sock", "parent": "../.nodeserver-old.sock", "absolute": "/tmp/.nodeserver-old.sock", "nonsocket": ".nodeserver-notsocket.sock"} {
		t.Run(name, func(t *testing.T) {
			config := DefaultConfig()
			dir := t.TempDir()
			config.UnixSocketAddress = filepath.Join(dir, "nodeserver.sock")
			if target == "" {
				require.NoError(t, os.WriteFile(config.UnixSocketAddress, []byte("foreign"), 0600))
			} else {
				require.NoError(t, os.Symlink(target, config.UnixSocketAddress))
				if target == ".nodeserver-notsocket.sock" {
					require.NoError(t, os.WriteFile(filepath.Join(dir, target), nil, 0600))
				}
			}
			before, err := os.Lstat(config.UnixSocketAddress)
			require.NoError(t, err)
			_, _, err = config.ListenPrepared(t.Context())
			require.ErrorIs(t, err, ErrSocketPublicationConflict)
			after, err := os.Lstat(config.UnixSocketAddress)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
			matches, err := filepath.Glob(filepath.Join(dir, ".nodeserver-*.sock"))
			require.NoError(t, err)
			if target == ".nodeserver-notsocket.sock" {
				require.Len(t, matches, 1)
			} else {
				require.Empty(t, matches)
			}
		})
	}
}

func TestSocketPublicationCancellation(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	l, p := prepareTestSocket(t, config)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, p.Publish(ctx), context.Canceled)
	_, err := os.Lstat(config.UnixSocketAddress)
	require.True(t, os.IsNotExist(err))
	require.NoError(t, l.Close())
	require.ErrorIs(t, p.Cleanup(ctx), context.Canceled)
	require.NoError(t, p.Cleanup(t.Context()))
}

func TestSocketReplacementKeepsEstablishedTraffic(t *testing.T) {
	config := DefaultConfig()
	config.UnixSocketAddress = filepath.Join(t.TempDir(), "nodeserver.sock")
	oldListener, old := prepareTestSocket(t, config)
	require.NoError(t, old.Publish(t.Context()))
	accepted := make(chan net.Conn, 1)
	go func() { c, _ := oldListener.Accept(); accepted <- c }()
	client, err := net.DialTimeout("unix", config.UnixSocketAddress, time.Second)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	server := <-accepted
	require.NotNil(t, server)
	defer func() { _ = server.Close() }()
	newListener, next := prepareTestSocket(t, config)
	require.NoError(t, next.Publish(t.Context()))
	require.NoError(t, oldListener.Close())
	require.NoError(t, old.Cleanup(t.Context()))
	transfer := func(source, dest net.Conn, value string) {
		_ = source.SetDeadline(time.Now().Add(time.Second))
		_ = dest.SetDeadline(time.Now().Add(time.Second))
		done := make(chan error, 1)
		go func() { _, err := source.Write([]byte(value)); done <- err }()
		data := make([]byte, len(value))
		_, err := io.ReadFull(dest, data)
		require.NoError(t, err)
		require.NoError(t, <-done)
		require.Equal(t, value, string(data))
	}
	transfer(client, server, "existing request")
	transfer(server, client, "existing response")
	go func() { c, _ := newListener.Accept(); accepted <- c }()
	fresh, err := net.DialTimeout("unix", config.UnixSocketAddress, time.Second)
	require.NoError(t, err)
	defer func() { _ = fresh.Close() }()
	peer := <-accepted
	require.NotNil(t, peer)
	defer func() { _ = peer.Close() }()
	transfer(fresh, peer, "fresh request")
	transfer(peer, fresh, "fresh response")
}
