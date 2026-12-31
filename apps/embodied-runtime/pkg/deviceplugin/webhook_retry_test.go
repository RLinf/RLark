package deviceplugin

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	admissionv1 "k8s.io/api/admission/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"
)

func webhookRetryPlugin(t *testing.T) *Plugin {
	t.Helper()
	original := devinitBinaryExists
	devinitBinaryExists = func() bool { return true }
	t.Cleanup(func() { devinitBinaryExists = original })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	p := pluginForWebhookTest(t, WebhookConfig{Enabled: true, Addr: addr, MutatingWebhookConfigName: "wh", ServiceName: "svc", Namespace: "ns", DevinitImage: "img:v1"}, true)
	p.cfg.HostMacvlans = nil
	return p
}

func startWebhookWorker(t *testing.T, p *Plugin) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewServer(p, "").runWebhook(ctx, 10*time.Millisecond)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("webhook worker did not stop")
		}
	})
}

func waitWebhookAdmission(t *testing.T, p *Plugin) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		wh, err := p.clientset.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(context.Background(), "wh", metav1.GetOptions{})
		if err != nil || len(wh.Webhooks[0].ClientConfig.CABundle) == 0 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM(wh.Webhooks[0].ClientConfig.CABundle)
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "svc.ns.svc", MinVersion: tls.VersionTLS12}}
		client := &http.Client{Transport: transport, Timeout: 200 * time.Millisecond}
		review := &admissionv1.AdmissionReview{Request: &admissionv1.AdmissionRequest{UID: "retry", Kind: metav1.GroupVersionKind{Kind: "Pod"}, Operation: admissionv1.Create, Object: runtime.RawExtension{Raw: rawJSON(t, podWithResource(p.ResourceName()))}}}
		resp, err := client.Post("https://"+p.webhookCfg.Addr+"/mutate", "application/json", bytes.NewReader(rawJSON(t, review)))
		if err != nil {
			lastErr = err
			transport.CloseIdleConnections()
			time.Sleep(10 * time.Millisecond)
			continue
		}
		var result admissionv1.AdmissionReview
		err = json.NewDecoder(resp.Body).Decode(&result)
		_ = resp.Body.Close()
		transport.CloseIdleConnections()
		if err != nil || result.Response == nil || !result.Response.Allowed || result.Response.UID != "retry" || len(result.Response.Patch) == 0 {
			t.Fatalf("invalid admission: err=%v response=%+v", err, result.Response)
		}
		return
	}
	t.Fatalf("webhook did not recover: %v", lastErr)
}

func TestWebhookRetriesTemporaryDependencies(t *testing.T) {
	for _, tc := range []struct{ name, verb, resource string }{
		{"forbidden", "get", "mutatingwebhookconfigurations"},
		{"not-found", "get", "mutatingwebhookconfigurations"},
		{"patch", "patch", "mutatingwebhookconfigurations"},
		{"secret-forbidden", "get", "secrets"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := webhookRetryPlugin(t)
			if tc.resource == "secrets" {
				p.webhookCfg.CASecretName, p.webhookCfg.CASecretNamespace = "ca", "ns"
			}
			var attempts atomic.Int32
			first := make(chan struct{})
			cs := p.clientset.(interface {
				PrependReactor(string, string, clienttesting.ReactionFunc)
			})
			cs.PrependReactor(tc.verb, tc.resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				if attempts.Add(1) != 1 {
					return false, nil, nil
				}
				close(first)
				if tc.name == "not-found" {
					return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: tc.resource}, "wh")
				}
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: tc.resource}, "wh", fmt.Errorf("dependency not ready"))
			})
			startWebhookWorker(t, p)
			select {
			case <-first:
			case <-time.After(3 * time.Second):
				t.Fatal("worker did not attempt initialization")
			}
			waitWebhookAdmission(t, p)
			if attempts.Load() < 2 {
				t.Fatal("expected retry after initial failure")
			}
		})
	}
}

func TestWebhookRetriesListenWithSameCA(t *testing.T) {
	p := webhookRetryPlugin(t)
	ln, err := net.Listen("tcp", p.webhookCfg.Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	startWebhookWorker(t, p)
	var ca []byte
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		wh, err := p.clientset.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(context.Background(), "wh", metav1.GetOptions{})
		if err == nil && len(wh.Webhooks[0].ClientConfig.CABundle) > 0 {
			ca = append([]byte(nil), wh.Webhooks[0].ClientConfig.CABundle...)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(ca) == 0 {
		t.Fatal("CA was not published")
	}
	_ = ln.Close()
	waitWebhookAdmission(t, p)
	wh, err := p.clientset.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(context.Background(), "wh", metav1.GetOptions{})
	if err != nil || !bytes.Equal(ca, wh.Webhooks[0].ClientConfig.CABundle) {
		t.Fatal("listener retries must preserve the CA")
	}
}

func TestWebhookRetryDisabledAndRateLimited(t *testing.T) {
	p := webhookRetryPlugin(t)
	p.webhookCfg.Enabled = false
	NewServer(p, "").runWebhook(context.Background(), time.Millisecond)
	cs := p.clientset.(interface{ Actions() []clienttesting.Action })
	if len(cs.Actions()) != 0 {
		t.Fatal("disabled webhook must not call API")
	}
	p.webhookCfg.Enabled = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var times []time.Time
	p.clientset.(interface {
		PrependReactor(string, string, clienttesting.ReactionFunc)
	}).PrependReactor("get", "mutatingwebhookconfigurations", func(clienttesting.Action) (bool, runtime.Object, error) {
		times = append(times, time.Now())
		if len(times) == 3 {
			cancel()
		}
		return true, nil, fmt.Errorf("unavailable")
	})
	NewServer(p, "").runWebhook(ctx, 20*time.Millisecond)
	if len(times) != 3 || times[1].Sub(times[0]) < 15*time.Millisecond || times[2].Sub(times[1]) < 15*time.Millisecond {
		t.Fatalf("retry was not rate limited: %v", times)
	}
}

func TestWebhookStopCancelsInitialization(t *testing.T) {
	p := webhookRetryPlugin(t)
	entered := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer api.Close()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	p.clientset = cs
	dir, err := os.MkdirTemp("", "webhook-stop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := NewServer(p, filepath.Join(dir, "plugin.sock"))
	t.Cleanup(s.Stop)
	done := make(chan error, 1)
	go func() { done <- s.Start() }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("plugin exited before initialization: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("initialization did not start")
	}
	stopped := make(chan struct{})
	go func() { s.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not cancel initialization")
	}
	select {
	case err := <-done:
		if err != nil && err != grpc.ErrServerStopped {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("plugin did not stop")
	}
	if ln, err := net.Listen("tcp", p.webhookCfg.Addr); err != nil {
		t.Fatal("stopped initialization left a listener")
	} else {
		_ = ln.Close()
	}
}

func TestWebhookStopBeforeStart(t *testing.T) {
	p := webhookRetryPlugin(t)
	s := NewServer(p, filepath.Join(t.TempDir(), "plugin.sock"))
	s.Stop()
	s.Stop()
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookRetriesMissingBinary(t *testing.T) {
	p := webhookRetryPlugin(t)
	var present atomic.Bool
	checked := make(chan struct{}, 1)
	devinitBinaryExists = func() bool {
		if !present.Load() {
			select {
			case checked <- struct{}{}:
			default:
			}
			return false
		}
		return true
	}
	startWebhookWorker(t, p)
	select {
	case <-checked:
	case <-time.After(3 * time.Second):
		t.Fatal("binary was not checked")
	}
	present.Store(true)
	waitWebhookAdmission(t, p)
}

func TestWebhookConcurrentStartStop(t *testing.T) {
	p := webhookRetryPlugin(t)
	for i := 0; i < 20; i++ {
		dir, err := os.MkdirTemp("", "webhook-race-")
		if err != nil {
			t.Fatal(err)
		}
		s := NewServer(p, filepath.Join(dir, "plugin.sock"))
		done := make(chan error, 1)
		go func() { done <- s.Start() }()
		s.Stop()
		select {
		case err := <-done:
			if err != nil && err != grpc.ErrServerStopped {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("start/stop did not complete")
		}
		_ = os.RemoveAll(dir)
	}
}
