package clusteraccess

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestDirectPodLogTimestamps(t *testing.T) {
	target := Target{Namespace: "ns-default", Name: "worker", UID: "pod-uid", TaskUID: "task-uid", TaskName: "train", TaskNamespace: "rlark-cluster", Container: "main"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/ns-default/pods/worker":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"metadata":{"uid":"pod-uid","annotations":{"rlark.io/management-task-uid":"task-uid","rlark.io/management-task-name":"train","rlark.io/management-task-namespace":"rlark-cluster"}},"spec":{"containers":[{"name":"main"}]}}`)
		case "/api/v1/namespaces/ns-default/pods/worker/log":
			q := r.URL.Query()
			if q.Get("timestamps") != "true" || q.Get("container") != "main" || q.Get("tailLines") != "1000" {
				t.Errorf("unexpected log parameters: %v", q)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{api: kubernetes.NewForConfigOrDie(&rest.Config{Host: server.URL})}
	stream, err := client.LogsWithTimestamps(t.Context(), target, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	target.UID = "stale"
	if _, err := client.LogsWithTimestamps(t.Context(), target, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale target: %v", err)
	}
}

func TestPermissionReviewOutcomes(t *testing.T) {
	for _, tc := range []struct {
		status  int
		allowed bool
		want    error
	}{
		{403, false, ErrPermission}, {200, false, ErrPermission}, {503, false, ErrTargetUnavailable}, {200, true, nil},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			if tc.allowed {
				_, _ = w.Write([]byte(`{"status":{"allowed":true}}`))
			} else {
				_, _ = w.Write([]byte(`{"status":{"allowed":false}}`))
			}
		}))
		client := Client{api: kubernetes.NewForConfigOrDie(&rest.Config{Host: server.URL})}
		err := client.Test(t.Context(), "default")
		server.Close()
		if !errors.Is(err, tc.want) {
			t.Errorf("status=%d allowed=%t: %v, want %v", tc.status, tc.allowed, err, tc.want)
		}
	}
}

type testStore struct {
	Store
	p   Profile
	err error
}

func (s testStore) Lookup(context.Context, string) (Profile, error) { return s.p, s.err }

func TestResolve(t *testing.T) {
	b := Binding{Name: "alpha", UID: "id", Namespace: "agent-a"}
	p := Profile{Binding: b, ID: "profile", Revision: 1, Mode: Direct}
	s := testStore{p: p, err: context.DeadlineExceeded}
	r, err := Resolve(t.Context(), s, b)
	if err != nil || !r.Unavailable || r.Mode != Relay {
		t.Fatal(r, err)
	}
	s.err = nil
	r, err = Resolve(t.Context(), s, b)
	if err != nil || r.Profile != p {
		t.Fatal(r, err)
	}
	b.Namespace = "agent-b"
	if _, err = Resolve(t.Context(), s, b); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = Resolve(ctx, s, b); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInvalidPinsRejectedBeforeDNS(t *testing.T) {
	lookups := 0
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return nil, errors.New("resolver offline")
	}
	const rule = "api.example.test:6443="
	for _, ip := range []string{"0.0.0.0", "::", "::ffff:127.0.0.1", "169.254.1.1", "ff02::1"} {
		_, err := resolveEndpoint(t.Context(), "api.example.test", "6443", []string{rule + ip}, lookup)
		if !errors.Is(err, ErrInvalid) || lookups != 0 {
			t.Fatalf("pin %s: err=%v, lookups=%d", ip, err, lookups)
		}
	}
	_, err := resolveEndpoint(t.Context(), "api.example.test", "6443", []string{rule + "0.0.0.0", rule + "192.0.2.5"}, lookup)
	if !errors.Is(err, ErrTargetUnavailable) || lookups != 1 {
		t.Fatalf("valid pin: err=%v, lookups=%d", err, lookups)
	}
}

func TestKubeconfigBoundary(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	doc := `apiVersion: v1
kind: Config
current-context: test
contexts:
- name: test
  context: {cluster: target, user: scoped}
clusters:
- name: target
  cluster: {server: 'https://192.0.2.1:6443', certificate-authority-data: ` + ca + `}
users:
- name: scoped
  user: {token: test-only}
`
	allowed := []string{"192.0.2.1:6443=192.0.2.1"}
	c, err := NewClient(t.Context(), []byte(doc), allowed)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	insecure := strings.Replace(doc, "certificate-authority-data: "+ca, "insecure-skip-tls-verify: true", 1)
	for _, tc := range []struct {
		data   string
		policy []string
		skip   bool
	}{
		{doc, []string{"*"}, false},
		{insecure, allowed, true},
		{strings.Replace(insecure, "192.0.2.1:6443", "10.0.0.1:35775", 1), []string{"*"}, true},
	} {
		client, err := NewClient(t.Context(), []byte(tc.data), tc.policy)
		if err != nil {
			t.Fatal(err)
		}
		client.Close()
		if client.cfg.Insecure != tc.skip || (len(client.cfg.CAData) > 0) == tc.skip {
			t.Fatal("unexpected client TLS settings")
		}
	}
	for _, bad := range []string{
		strings.Replace(insecure, "true", "false", 1),
		strings.Replace(doc, "certificate-authority-data:", "insecure-skip-tls-verify: true, certificate-authority-data:", 1),
		strings.Replace(insecure, "https:", "http:", 1),
		strings.Replace(insecure, "192.0.2.1", "127.0.0.1", 1),
		strings.Replace(insecure, "192.0.2.1", "169.254.1.1", 1),
		strings.Replace(insecure, "6443", "65536", 1),
	} {
		if _, err := NewClient(t.Context(), []byte(bad), []string{"*"}); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted unsupported wildcard configuration")
		}
	}
	if _, err := NewClient(t.Context(), []byte(insecure), []string{"192.0.2.1:6443=192.0.2.2"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted mismatched IP pin")
	}
	for _, bad := range []string{doc + "---\n{}", doc + "kind: Config", strings.Replace(doc, "token: test-only", "exec: {}", 1), strings.Replace(doc, "https:", "http:", 1), strings.Replace(doc, "6443'", "6443/path'", 1)} {
		if _, err := NewClient(t.Context(), []byte(bad), allowed); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid configuration")
		}
	}
	if _, err := NewClient(t.Context(), []byte(doc), nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted unapproved endpoint")
	}
}
