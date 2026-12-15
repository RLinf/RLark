// Package proxy owns data-plane HTTP forwarding and response rewriting.
package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

// KubernetesRequest forwards an agent Kubernetes API request through Server.
// It auto-propagates the request correlation id (X-Request-Id) from ctx so
// the trace joins gateway → server → agent logs. Callers that need to override
// or augment headers use extraHeaders; a matching key there wins over the
// context-derived value.
func KubernetesRequest(ctx context.Context, transport http.RoundTripper, serverAddress, method, agentID, kubePath string, body []byte, extraHeaders map[string]string) (*http.Response, error) {
	httpClient := &http.Client{Transport: transport}
	url := fmt.Sprintf("%s/api/proxy/%s/api/kubernetes/%s",
		strings.TrimSuffix(serverAddress, "/"),
		agentID,
		strings.TrimPrefix(kubePath, "/"),
	)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	// Propagate W3C trace context so gateway → server → agent calls stay
	// linked even when those hops are otherwise instrumented independently.
	telemetry.InjectTraceContext(ctx, req)

	// Stamp the correlation id from context so downstream hops can join the
	// trace. extraHeaders may override it when present.
	if id := log.RequestIDFromContext(ctx); id != "" {
		req.Header.Set(log.RequestIDHeader, id)
	}

	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return httpClient.Do(req)
}
