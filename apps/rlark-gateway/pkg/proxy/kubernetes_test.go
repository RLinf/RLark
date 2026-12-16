package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestKubernetesRequestRetainsHeadersContextAndErrorChain(t *testing.T) {
	type requestKey struct{}
	ctx := context.WithValue(context.Background(), requestKey{}, "request")
	failure := errors.New("server unavailable")
	requestErr := failure
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Context() != ctx || req.Method != http.MethodPatch || req.URL.String() != "https://server/api/proxy/agent/api/kubernetes/api/v1/pods/pod" {
			t.Fatalf("forwarded request changed: %s %s", req.Method, req.URL)
		}
		if req.Header.Get("Content-Type") != "application/strategic-merge-patch+json" {
			t.Fatal("content type override lost")
		}
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != "{}" {
			t.Fatalf("forwarded body: %q, %v", body, err)
		}
		if requestErr != nil {
			return nil, requestErr
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
	})
	send := func() (*http.Response, error) {
		return KubernetesRequest(ctx, transport, "https://server/", http.MethodPatch, "agent", "/api/v1/pods/pod", []byte("{}"), map[string]string{"Content-Type": "application/strategic-merge-patch+json"})
	}
	if _, err := send(); !errors.Is(err, failure) {
		t.Fatalf("lost transport error: %v", err)
	}
	requestErr = nil
	resp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recovered response: %d", resp.StatusCode)
	}
}
