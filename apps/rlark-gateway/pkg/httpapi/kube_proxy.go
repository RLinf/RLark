package httpapi

import (
	"context"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/proxy"
)

// proxyKubeRequest sends a request to an agent Kubernetes API through the
// rlark-server proxy. kubePath is the Kubernetes API path.
func (g *Gateway) proxyKubeRequest(ctx context.Context, method, agentID, kubePath string, body []byte) (*http.Response, error) {
	return g.proxyKubeRequestWithHeaders(ctx, method, agentID, kubePath, body, nil)
}

// proxyKubeRequestWithHeaders is like proxyKubeRequest but allows the caller
// to override headers (e.g. Content-Type for strategic merge patches).
func (g *Gateway) proxyKubeRequestWithHeaders(ctx context.Context, method, agentID, kubePath string, body []byte, extraHeaders map[string]string) (*http.Response, error) {
	return proxy.KubernetesRequest(ctx, g.serverTransport, g.config.ServerAddress, method, agentID, kubePath, body, extraHeaders)
}
