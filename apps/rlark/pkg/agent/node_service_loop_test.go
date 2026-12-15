package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/stretchr/testify/require"
)

func TestNodeServiceLoopRecoversLostRegistrationAndExpiredSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registrations, heartbeats, reports, waits, instances := 0, 0, 0, 0, 0
	var ids []string
	var ready []bool
	desired := apis.NodeDesired{UID: "node", Generation: 1}
	err := runNodeServiceLoop(ctx, nodeServiceDependencies{
		newInstance: func() (string, error) { instances++; return strings.Repeat(string(rune('a'+instances)), 64), nil },
		ready:       func(value bool) { ready = append(ready, value) }, jitter: func() float64 { return .5 },
		labels: func(apis.NodeDesired) (map[string]string, *v1alpha1.NodeLabelsStatus) {
			return map[string]string{}, nil
		},
		annotations: func(apis.NodeDesired) (map[string]string, *v1alpha1.NodeAnnotationsStatus) {
			return map[string]string{"note": "hello\nworld"}, nil
		},
		backend: func(context.Context) v1alpha1.NodeBackendObservation {
			return v1alpha1.NodeBackendObservation{State: "NotConfigured"}
		},
		wait: func(_ context.Context, delay time.Duration) error {
			waits++
			if waits == 1 {
				require.Equal(t, 2*time.Second, delay)
			}
			return nil
		},
		request: func(_ context.Context, method, route, session string, body, into any) error {
			switch route {
			case "/session":
				if method == http.MethodDelete {
					require.NotEmpty(t, session)
					return nil
				}
				registrations++
				ids = append(ids, body.(apis.NodeSessionRequest).InstanceID)
				if registrations == 1 {
					return errors.New("lost registration response")
				}
				*into.(*apis.NodeSessionResponse) = apis.NodeSessionResponse{Session: ids[len(ids)-1], Desired: desired}
			case "/heartbeat":
				heartbeats++
				if heartbeats == 1 {
					return &nodeServiceHTTPError{Code: http.StatusUnauthorized, Reason: "NodeSessionExpired"}
				}
			case "/desired":
				*into.(*apis.NodeDesired) = desired
			case "/observation":
				reports++
				require.Equal(t, "hello\nworld", body.(apis.NodeObservation).Annotations["note"])
				require.Equal(t, int64(1), body.(apis.NodeObservation).Sequence)
				if reports == 2 {
					cancel()
				}
			default:
				t.Fatalf("unexpected route %s", route)
			}
			return nil
		},
	})
	require.NoError(t, err)
	require.Equal(t, 3, registrations)
	require.Equal(t, ids[0], ids[1])
	require.NotEqual(t, ids[1], ids[2])
	require.Equal(t, 2, instances)
	require.False(t, ready[len(ready)-1])
}

func TestNodeServiceLoopStopsOnRevokedCredential(t *testing.T) {
	err := runNodeServiceLoop(context.Background(), nodeServiceDependencies{
		newInstance: func() (string, error) { return strings.Repeat("a", 64), nil }, ready: func(bool) {},
		request: func(context.Context, string, string, string, any, any) error {
			return &nodeServiceHTTPError{Code: http.StatusUnauthorized, Reason: "NodeCredentialDenied"}
		},
	})
	require.ErrorContains(t, err, "expired or revoked")
}

func TestNodeServiceRetryBudgetAndCancellation(t *testing.T) {
	for failures := 1; failures < 100; failures++ {
		require.Greater(t, nodeServiceDelay(failures, 0), time.Duration(0))
		require.LessOrEqual(t, nodeServiceDelay(failures, 1), 30*time.Second)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, waitNodeService(ctx, time.Hour), context.Canceled)
}

func TestNodeOnlyHealthHasNoDrainOrDebugControls(t *testing.T) {
	a := &Agent{}
	for _, path := range []string{"/drain", "/debug/pprof/", "/api/kubernetes"} {
		w := httptest.NewRecorder()
		a.nodeServiceHealthRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusNotFound, w.Code)
	}
	w := httptest.NewRecorder()
	a.nodeServiceHealthRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	a.ready.Store(true)
	w = httptest.NewRecorder()
	a.nodeServiceHealthRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusOK, w.Code)
}
