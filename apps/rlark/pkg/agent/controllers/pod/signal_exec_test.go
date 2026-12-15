package pod

import (
	"context"
	"errors"
	"io"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

type fakeSignalExecutor struct {
	stream func(context.Context, remotecommand.StreamOptions) error
}

func (e fakeSignalExecutor) Stream(options remotecommand.StreamOptions) error {
	return e.stream(context.Background(), options)
}
func (e fakeSignalExecutor) StreamWithContext(ctx context.Context, options remotecommand.StreamOptions) error {
	return e.stream(ctx, options)
}

func TestExecContainerSignal(t *testing.T) {
	failure := errors.New("exec failed")
	for _, tt := range []struct {
		name      string
		streamErr error
	}{{"success", nil}, {"failure", failure}} {
		t.Run(tt.name, func(t *testing.T) {
			config := &rest.Config{Host: "https://kubernetes.example"}
			ctx, cancel := context.WithTimeout(context.Background(), containerSignalTimeout)
			defer cancel()
			err := execContainerSignal(ctx, config, signalPod(), "custom-helper", func(got *rest.Config, method string, endpoint *url.URL) (remotecommand.Executor, error) {
				if got != config || method != "POST" || endpoint.Path != "/api/v1/namespaces/work/pods/job-pod/exec" {
					t.Fatalf("request=%s %s", method, endpoint)
				}
				query := endpoint.Query()
				if query.Get("container") != "custom-helper" || !reflect.DeepEqual(query["command"], []string{"sh", "-c", "kill -TERM 1"}) {
					t.Fatalf("query=%v", query)
				}
				if query.Get("stdin") != "false" || query.Get("stdout") != "false" || query.Get("stderr") != "true" || query.Get("tty") != "false" {
					t.Fatalf("streams=%v", query)
				}
				return fakeSignalExecutor{stream: func(streamCtx context.Context, options remotecommand.StreamOptions) error {
					if streamCtx != ctx || options.Stdin != nil || options.Tty {
						t.Fatal("wrong stream options/context")
					}
					_, _ = io.WriteString(options.Stderr, "kill missing")
					return tt.streamErr
				}}, nil
			})
			if !errors.Is(err, tt.streamErr) {
				t.Fatalf("err=%v, want %v", err, tt.streamErr)
			}
			if err != nil && !strings.Contains(err.Error(), "kill missing") {
				t.Fatalf("missing stderr: %v", err)
			}
		})
	}
}

func TestExecContainerSignalErrors(t *testing.T) {
	if err := execContainerSignal(context.Background(), nil, signalPod(), "network", nil); err == nil {
		t.Fatal("missing config must fail")
	}
	failure := errors.New("executor unavailable")
	err := execContainerSignal(context.Background(), &rest.Config{Host: "https://kubernetes.example"}, signalPod(), "network", func(*rest.Config, string, *url.URL) (remotecommand.Executor, error) { return nil, failure })
	if !errors.Is(err, failure) {
		t.Fatalf("err=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = execContainerSignal(ctx, &rest.Config{Host: "https://kubernetes.example"}, signalPod(), "network", func(*rest.Config, string, *url.URL) (remotecommand.Executor, error) {
		return fakeSignalExecutor{stream: func(ctx context.Context, _ remotecommand.StreamOptions) error { return ctx.Err() }}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestExecContainerSignalPreservesStderr(t *testing.T) {
	failure := errors.New("exec failed")
	stderr := strings.Repeat("x", 8192) + "diagnostic tail"
	err := execContainerSignal(context.Background(), &rest.Config{Host: "https://kubernetes.example"}, signalPod(), "network", func(*rest.Config, string, *url.URL) (remotecommand.Executor, error) {
		return fakeSignalExecutor{stream: func(_ context.Context, options remotecommand.StreamOptions) error {
			if _, err := io.Copy(options.Stderr, strings.NewReader(stderr)); err != nil {
				t.Fatal(err)
			}
			return failure
		}}, nil
	})
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), stderr) {
		t.Fatal("exec error must preserve the complete stderr and error chain")
	}
}
