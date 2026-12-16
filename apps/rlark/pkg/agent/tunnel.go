package agent

import (
	"context"
	"errors"
	"math/rand"
	"net"
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/remotedialer"
)

func (a *Agent) runTunnel(ctx context.Context, role string) error {
	return a.runRegistrationTunnel(ctx, role, nil)
}

func (a *Agent) runRegistrationTunnel(ctx context.Context, role string, registered func()) error {
	logger := log.FromContext(ctx)
	m.incTunnelActive(role)
	defer m.decTunnelActive(role)

	auth := func(proto, address string) bool {
		return true
	}
	netDialer := func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		if addr == "0.0.0.0:1" { // 约定的 local server 地址
			return a.localDialer(ctx)
		}
		return d.DialContext(ctx, network, addr)
	}
	header := make(http.Header)
	if role != "" {
		header.Set(apis.RemoteDialerRoleHeader, role)
	}
	connect := func() error {
		startedAt := time.Now()
		ws, _, err := a.serverClient.DialWebsocket(ctx, header)
		elapsed := time.Since(startedAt).Seconds()
		if err != nil {
			status := "error"
			m.incTunnelConnect(role, status, elapsed)
			return err
		}
		m.incTunnelConnect(role, "success", elapsed)
		defer func() { _ = ws.Close() }()
		// Serve can block in mux.AcceptStream, and session construction can
		// block in the control handshake. Context cancellation alone cannot
		// interrupt either transport read: actively close the WebSocket.
		connectionCtx, stopConnection := context.WithCancel(ctx)
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			<-connectionCtx.Done()
			_ = ws.Close()
		}()
		defer func() { stopConnection(); <-closed }()
		// Server completes registration before accepting the WebSocket upgrade.
		if registered != nil {
			registered()
		}

		sessCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		session := remotedialer.NewClientSessionWithDialer(auth, ws, netDialer)
		defer session.Close()

		_, err = session.Serve(sessCtx)
		stage, duration := session.Diagnostics()
		logger.Info("tunnel session ended", "role", role, "duration", duration, "stage", stage)
		return err
	}

	for {
		err := connect()
		if err != nil {
			m.incTunnelReconnect(role, classifyTunnelError(err, ctx))
			logger.Error(err, "tunnel connection error")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(4_000+rand.Intn(2_001)) * time.Millisecond):
		}
	}
}

// classifyTunnelError maps a tunnel reconnect error to a closed-set reason label.
func classifyTunnelError(err error, ctx context.Context) string {
	if ctx.Err() != nil {
		return ReasonContextCanceled
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ReasonContextCanceled
	}
	return ReasonSessionClosed
}
