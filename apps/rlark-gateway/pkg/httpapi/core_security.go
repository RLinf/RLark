package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

// forwardCoreSecurity uses only the configured Server mTLS transport. Security
// errors never fall back to direct database access or legacy Secret mutation.
func (g *Gateway) forwardCoreSecurity(c *gin.Context, path string, body any) {
	data, status, err := g.callCoreSecurity(c.Request.Context(), c.Request.Method, path, nil, body)
	if err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "core security service unavailable")
		return
	}
	if status >= 200 && status < 300 {
		c.Data(status, "application/json", data)
		return
	}
	g.coreSecurityError(c, status)
}
func (g *Gateway) callCoreSecurity(ctx context.Context, method, path string, query url.Values, body any) ([]byte, int, error) {
	return g.callVersionedCoreSecurity(ctx, method, path, query, body, "")
}

func (g *Gateway) callVersionedCoreSecurity(ctx context.Context, method, path string, query url.Values, body any, version string) ([]byte, int, error) {
	if g.serverTransport == nil {
		return nil, 0, fmt.Errorf("core transport unavailable")
	}
	base, err := url.Parse(g.config.ServerAddress)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, 0, fmt.Errorf("core address unavailable")
	}
	base.Path = path
	base.RawQuery = query.Encode()
	var payload []byte
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, base.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	if version != "" {
		req.Header.Set("If-Match", version)
	}
	req.Header.Set("Content-Type", "application/json")
	telemetry.InjectTraceContext(ctx, req)
	client := http.Client{Transport: g.serverTransport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }() // No reusable application resource is held after a response.
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil || len(data) > 4*1024*1024 {
		return nil, 0, fmt.Errorf("invalid core response")
	}
	if resp.StatusCode != http.StatusNoContent && !json.Valid(data) {
		return nil, 0, fmt.Errorf("invalid core response")
	}
	return data, resp.StatusCode, nil
}
func (g *Gateway) coreSecurityError(c *gin.Context, status int) {
	switch status {
	case http.StatusBadRequest:
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid security request")
	case http.StatusConflict:
		respondError(c, http.StatusConflict, CodeResourceAlreadyExists, "SSH key already exists or conflicts")
	case http.StatusNotFound:
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "security resource not found")
	case http.StatusForbidden:
		respondError(c, http.StatusForbidden, CodeForbidden, "core security permission denied")
	default:
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "core security service unavailable")
	}
}
