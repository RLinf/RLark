package controllermanager

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

// TestMetricsEndpointReturns200 verifies that the merged /metrics handler
// used by Controller Manager and Cluster Agent returns HTTP 200 with the
// standard Go runtime + Process collector series (supplied by
// ctrlmetrics.Registry's init) and, critically, produces NO duplicate-family
// errors.
//
// Regression context: controller-runtime v0.24+ registers GoCollector +
// ProcessCollector on ctrlmetrics.Registry (its internal/controller/metrics
// init()), while prometheus.DefaultGatherer also ships the same collectors by
// default. Merging the two gatherers directly produced 38 "collected before"
// errors that failed the entire scrape. The fix routes RLark business
// metrics through rlarkmetrics.Registry (which deliberately omits the Go/
// Process collectors) and merges ctrlmetrics.Registry + rlarkmetrics.Registry
// instead. This test locks in that contract.
//
// Note: workqueue and controller_runtime_* metrics only appear after
// ctrl.NewManager() starts — they are NOT asserted here because this unit
// test does not construct a manager. Those series are exercised by the
// integration / e2e suites that actually start the controller manager binary.
func TestMetricsEndpointReturns200(t *testing.T) {
	handler := promhttp.HandlerFor(
		prometheus.Gatherers{ctrlmetrics.Registry, rlarkmetrics.Registry},
		promhttp.HandlerOpts{},
	)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d; body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	// Standard Go runtime + Process series must be present (they come from
	// ctrlmetrics.Registry's GoCollector + ProcessCollector, registered by
	// controller-runtime's internal/controller/metrics init()).
	for _, want := range []string{"go_goroutines", "go_memstats_alloc_bytes", "process_resident_memory_bytes"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q, but it did not", want)
		}
	}

	// The critical assertion — no duplicate-family error text. If we
	// accidentally reintroduce the DefaultGatherer merge, promhttp's error
	// handler surfaces these phrases.
	if strings.Contains(body, "collected before") {
		t.Error("duplicate metric family detected in /metrics response — Gatherers merge is broken")
	}
	if strings.Contains(body, "error(s) occurred") {
		t.Error("prometheus collect errors surfaced in /metrics response")
	}
}

// TestStandaloneMetricsEndpoint validates the merge used by Server / Gateway /
// Sidecar / Node Agent: DefaultGatherer (Go + Process collectors) +
// rlarkmetrics.Registry (RLark business series). No controller-runtime is
// linked in these binaries so ctrlmetrics.Registry is not present.
func TestStandaloneMetricsEndpoint(t *testing.T) {
	handler := promhttp.HandlerFor(
		prometheus.Gatherers{prometheus.DefaultGatherer, rlarkmetrics.Registry},
		promhttp.HandlerOpts{},
	)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d; body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	for _, want := range []string{"go_goroutines", "process_resident_memory_bytes"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q, but it did not", want)
		}
	}

	if strings.Contains(body, "collected before") {
		t.Error("duplicate metric family detected")
	}
	if strings.Contains(body, "error(s) occurred") {
		t.Error("prometheus collect errors surfaced")
	}
}
