package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/remotedialer"
	"github.com/rlinf/rlark/apps/rlark/pkg/server/reverseproxy"
	"github.com/stretchr/testify/require"
)

func connectTestAgentTunnel(t *testing.T, tunnels *httptest.Server, factory *reverseproxy.DialerFactory, key string, local remotedialer.Dialer) {
	t.Helper()
	ctx := t.Context()
	headers := make(http.Header)
	headers.Set(reverseproxy.ClientKeyHeader, key)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(tunnels.URL, "http"), headers)
	require.NoError(t, err)
	session := remotedialer.NewClientSessionWithDialer(func(string, string) bool { return true }, ws, local)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = session.Serve(ctx) }()
	t.Cleanup(func() { session.Close(); <-done })
	require.Eventually(t, func() bool {
		_, err := factory.GetDialer(ctx, key)
		return err == nil
	}, time.Second, time.Millisecond)
}

func openTestWebTerminal(t *testing.T, factory *reverseproxy.DialerFactory, ctx context.Context) *websocket.Conn {
	t.Helper()
	s := Server{dialerFactory: factory}
	router := gin.New()
	router.GET("/terminal/:target/:namespace/:pod", func(c *gin.Context) {
		c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAgentProxy: "cluster"})
		c.Request = c.Request.WithContext(ctx)
		s.handleTerminalProxy(c)
	})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	browser, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/terminal/cluster/ns-default/worker", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })
	return browser
}

func TestWebTerminalUnavailableAtCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	browser := openTestWebTerminal(t, reverseproxy.NewDialerFactory(), ctx)
	require.NoError(t, browser.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, _, err := browser.ReadMessage()
	require.True(t, websocket.IsCloseError(err, websocket.CloseTryAgainLater), "unexpected error: %v", err)
}

func TestWebTerminalWaitsForClusterAgentDuringReconnect(t *testing.T) {
	factory := reverseproxy.NewDialerFactory()
	tunnels := httptest.NewServer(factory)
	defer tunnels.Close()

	nodeAttempts := make(chan struct{}, 1)
	connectTestAgentTunnel(t, tunnels, factory, "cluster:node-agent:a", func(context.Context, string, string) (net.Conn, error) {
		nodeAttempts <- struct{}{}
		return nil, net.ErrClosed
	})

	browser := openTestWebTerminal(t, factory, t.Context())
	// The Cluster Agent can wait six seconds before it even starts reconnecting.
	select {
	case <-nodeAttempts:
		t.Fatal("terminal used a Node Agent instead of waiting for the Cluster Agent")
	case <-time.After(6 * time.Second):
	}

	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/terminal/ns-default/worker" {
			http.NotFound(w, r)
			return
		}
		ws, err := wsTerminalUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		_ = ws.WriteMessage(websocket.TextMessage, []byte("worker shell ready"))
	}))
	defer agent.Close()
	connectTestAgentTunnel(t, tunnels, factory, "cluster", func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != agentLocalAPI {
			return nil, net.ErrClosed
		}
		return (&net.Dialer{}).DialContext(ctx, network, agent.Listener.Addr().String())
	})
	require.NoError(t, browser.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, msg, err := browser.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, "worker shell ready", string(msg))
}
