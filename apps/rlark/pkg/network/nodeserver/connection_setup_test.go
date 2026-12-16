package nodeserver

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	"github.com/stretchr/testify/require"
)

func startSetupTest(t *testing.T, s *NodeServer[testPodCred], ctx context.Context, header string) (net.Conn, <-chan struct{}) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	conn := utils.NewWrapConn(server)
	s.trackConnection(conn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer s.untrackConnection(conn)
		s.handleConnection(ctx, conn, testPodCred{})
	}()
	if header != "" {
		require.NoError(t, client.SetWriteDeadline(time.Now().Add(time.Second)))
		_, err := io.WriteString(client, header)
		require.NoError(t, err)
		require.NoError(t, client.SetWriteDeadline(time.Time{}))
	}
	return client, done
}

func waitSetupDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("connection worker did not exit")
	}
}

func TestConnectionSetupCancellation(t *testing.T) {
	for _, phase := range []string{"header", "route", "dial", "forward"} {
		t.Run(phase, func(t *testing.T) {
			s := newTestNodeServer(time.Second)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered := make(chan struct{})
			var target net.Conn
			if phase == "forward" {
				var peer net.Conn
				target, peer = net.Pipe()
				t.Cleanup(func() { _ = peer.Close(); _ = target.Close() })
			}
			s.getDial = func(ctx context.Context, _ testPodCred, _ string, _ url.Values) (utils.Dial, error) {
				if phase == "route" {
					close(entered)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return func(ctx context.Context) (net.Conn, error) {
					close(entered)
					if phase == "dial" {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return target, nil
				}, nil
			}
			header := "tcp://example:80\n"
			if phase == "header" {
				header = ""
			}
			_, done := startSetupTest(t, s, ctx, header)
			if phase != "header" {
				select {
				case <-entered:
				case <-time.After(time.Second):
					t.Fatal("setup did not enter phase")
				}
			}
			cancel()
			waitSetupDone(t, done)
		})
	}
}

func TestConnectionDrainClosesLateTarget(t *testing.T) {
	s := newTestNodeServer(10 * time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	s.stopConnections = cancel
	defer cancel()
	target, peer := net.Pipe()
	defer func() { _ = peer.Close(); _ = target.Close() }()
	entered := make(chan struct{})
	s.getDial = func(ctx context.Context, _ testPodCred, _ string, _ url.Values) (utils.Dial, error) {
		return func(ctx context.Context) (net.Conn, error) {
			close(entered)
			<-ctx.Done()
			// Simulate a dial returning a successful target concurrently with stop.
			return target, nil
		}, nil
	}
	_, done := startSetupTest(t, s, ctx, "tcp://example:80\n")
	<-entered
	require.NoError(t, s.drainConnections(logr.Discard()))
	waitSetupDone(t, done)
	_, err := peer.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

func TestConnectionSetupDeadlineBoundsRoute(t *testing.T) {
	s := newTestNodeServer(time.Second)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	s.getDial = func(ctx context.Context, _ testPodCred, _ string, _ url.Values) (utils.Dial, error) {
		if _, ok := ctx.Deadline(); !ok {
			return nil, context.Canceled
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	_, done := startSetupTest(t, s, ctx, "tcp://example:80\n")
	waitSetupDone(t, done)
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
}

func TestConnectionDrainCancelsForwardWrite(t *testing.T) {
	s := newTestNodeServer(10 * time.Millisecond)
	target, peer := net.Pipe()
	defer func() { _ = peer.Close(); _ = target.Close() }()
	s.getDial = func(context.Context, testPodCred, string, url.Values) (utils.Dial, error) {
		return func(context.Context) (net.Conn, error) { return target, nil }, nil
	}
	_, done := startSetupTest(t, s, t.Context(), "tcp://example:80\n")
	require.NoError(t, s.drainConnections(logr.Discard()))
	waitSetupDone(t, done)
}

func TestSuccessfulSetupTransfersToDrainableRelay(t *testing.T) {
	s := newTestNodeServer(time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	target, peer := net.Pipe()
	defer func() { _ = peer.Close(); _ = target.Close() }()
	s.getDial = func(context.Context, testPodCred, string, url.Values) (utils.Dial, error) {
		return func(context.Context) (net.Conn, error) { return target, nil }, nil
	}
	client, done := startSetupTest(t, s, ctx, "tcp://example:80?token=private\n")
	require.NoError(t, peer.SetDeadline(time.Now().Add(time.Second)))
	header, err := bufio.NewReader(peer).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "tcp://example:80?token=private\n", header)
	for _, pair := range [][2]net.Conn{{client, peer}, {peer, client}} {
		writeDone := make(chan error, 1)
		go func() { _, err := io.WriteString(pair[0], "payload"); writeDone <- err }()
		data := make([]byte, 7)
		_, err := io.ReadFull(pair[1], data)
		require.NoError(t, err)
		require.Equal(t, "payload", string(data))
		require.NoError(t, <-writeDone)
		// Once relay traffic has begun, setup cancellation must not close it.
		cancel()
	}
	s.closeConnections()
	waitSetupDone(t, done)
}
