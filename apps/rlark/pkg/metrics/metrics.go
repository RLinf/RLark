package metrics

import "github.com/prometheus/client_golang/prometheus"

// Namespace is the shared Prometheus namespace for all RLark business metrics.
const Namespace = "rlark"

// Registry is the shared Prometheus registry for all RLark business metrics
// (agent, server, nodeserver, sshdialer, sidecar, controller reconcilers,
// etc.). It deliberately does NOT register Go runtime or process collectors,
// because those are already supplied by the component-side registry:
//
//   - Components that embed controller-runtime (Controller Manager, Cluster
//     Agent) merge this Registry with ctrlmetrics.Registry, whose init() has
//     already registered GoCollector + ProcessCollector.
//   - Standalone components (Server, Gateway, Sidecar, Node Agent) merge this
//     Registry with prometheus.DefaultGatherer, which provides the same two
//     collectors by default.
//
// This single-source layout avoids the "collected before" duplicate-family
// errors that prometheus.Gatherers produces when two merged gatherers each
// expose the same Go/process collectors.
var Registry = prometheus.NewRegistry()
