package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/remotedialer"
	"github.com/rlinf/rlark/apps/rlark/pkg/server/reverseproxy"
)

func TestNodeAndWorkerReadsRequireClusterTunnel(t *testing.T) {
	s := NewServer(Config{})
	endpoint := httptest.NewServer(s.dialerFactory)
	t.Cleanup(endpoint.Close)
	register := func(key string, status int) *atomic.Int32 {
		t.Helper()
		var requests atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.WriteHeader(status)
		}))
		t.Cleanup(upstream.Close)
		headers := make(http.Header)
		headers.Set(reverseproxy.ClientKeyHeader, key)
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(endpoint.URL, "http"), headers)
		require.NoError(t, err)
		sess := remotedialer.NewClientSessionWithDialer(func(string, string) bool { return true }, ws, func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		})
		done := make(chan struct{})
		go func() { defer close(done); _, _ = sess.Serve(t.Context()) }()
		t.Cleanup(func() { sess.Close(); _ = ws.Close(); <-done })
		require.Eventually(t, func() bool {
			_, err := s.dialerFactory.GetDialer(t.Context(), key)
			return err == nil
		}, 2*time.Second, time.Millisecond)
		return &requests
	}
	request := func(method, path string) int {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		c.Request = httptest.NewRequestWithContext(ctx, method, "/api/proxy/cluster"+path, nil)
		c.Params = gin.Params{{Key: "target", Value: "cluster"}, {Key: "path", Value: path}}
		c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"})
		s.handleProxy(c)
		c.Writer.WriteHeaderNow()
		return w.Code
	}
	const nodes = "/api/kubernetes/api/v1/nodes"
	const ns = "/api/kubernetes/api/v1/namespaces/ns-te-aaaaaaaaaaaaaaaa"
	const worker = ns + "/pods/example-worker-0"
	reads := []string{worker + "/log", worker, ns + "/events", nodes, nodes + "/worker"}
	node := register("cluster:node-agent:worker", http.StatusForbidden)
	// Warm the shared HTTP connection pool before the cluster Agent registers.
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, "/api/proxy/other"))
	for _, path := range reads {
		require.Equal(t, http.StatusBadGateway, request(http.MethodGet, path), path)
	}
	require.Equal(t, http.StatusBadGateway, request(http.MethodPatch, nodes+"/worker"))
	cluster := register("cluster", http.StatusOK)
	for _, path := range reads {
		require.Equal(t, http.StatusOK, request(http.MethodGet, path), path)
	}
	require.Equal(t, http.StatusOK, request(http.MethodPatch, nodes+"/worker"))
	// Reads outside the Worker routes still use the original transport.
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, worker+"/status"))
	require.EqualValues(t, 2, node.Load())
	require.EqualValues(t, len(reads)+1, cluster.Load())
}
