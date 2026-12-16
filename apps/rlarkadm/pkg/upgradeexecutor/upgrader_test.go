package upgradeexecutor

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDeepHealthVerificationOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		unhealthy bool
		cancel    bool
		want      string
	}{
		{name: "sustained passing checks"},
		{name: "three consecutive failures", unhealthy: true, want: "too many consecutive failures: 3"},
		{name: "cancellation", cancel: true, want: "health check cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			phase := corev1.PodRunning
			if tc.unhealthy {
				phase = corev1.PodFailed
			}
			_, err := client.CoreV1().Pods("rlark-system").Create(context.Background(), &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Labels: map[string]string{"app": "rlark-agent"}},
				Status:     corev1.PodStatus{Phase: phase},
			}, metav1.CreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			client.ClearActions()
			u := &Upgrader{
				config:        &Config{HealthCheckTimeout: time.Second, HealthCheckInterval: time.Millisecond},
				logger:        logr.Discard(),
				healthChecker: &HealthChecker{client: client, namespace: "rlark-system", threshold: DefaultHealthThreshold()},
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			err = u.deepHealthCheck(ctx)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if count := len(client.Actions()); count != 24 {
					t.Fatalf("health API calls = %d, want 24 for three full passing checks", count)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
		})
	}
}
