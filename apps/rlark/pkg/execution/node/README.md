# Node execution

## Scope

This package reconciles Server-authorized UniversalPods on one node. It never
reads or compiles Task Spec. `Runner` owns resource scanning; `docker.Driver`
owns local Engine observation and effects. Agent owns startup, cancellation,
session renewal and the private node-state lock.

## Package map

- `runner.go`: scoped resource scanning and observation publication.
- `docker/`: bounded local Engine client and container-group reconciliation.

## Interactions and contracts

`Access` lists and re-reads only this node's targets and publishes observations;
it is not a management CRUD client. Server validates certificate identity,
current session, tenant, Cluster/Node incarnation and compiled target ownership.
Execution requires the explicit Agent startup option
`--docker-execution-enabled=true` and `--docker-endpoint=unix:///path`.
The assembled Driver re-reads authorization before each Engine mutation.
This check is not an atomic transaction with the local Engine: an already
accepted effect can complete while authorization changes. Reconciliation must
recover such effects from persistent ownership rather than response delivery.

## Key mechanisms

Container names derive from UniversalPod UID, execution ID and member name.
Ownership labels incorporate a secret token persisted in the private node state
directory. The local state lock excludes concurrent Agent processes sharing that
directory. Docker administrators and processes using a different state directory
are not fenced by a distributed lock; do not supervise multiple executors for
the same node identity.

The initial Driver subset uses preloaded images, command, args, literal env and
working directory. `restartPolicy` is empty or `Never`; `Always` image pulling,
volumes, ports, probes, security contexts and resource requests are rejected.
Placement fields are checked by the control plane and are not Engine settings.
Containers are a group for identity and observation, not a shared network or
filesystem sandbox. No image download, Logs, Exec, Environment or Ray is provided.

## Failure and recovery

Exited containers preserve terminal evidence and are not restarted by a new
Driver. Stopped intent removes all containers bearing the proven run owner,
including members removed from the latest template. A second complete inventory
must show absence before publication. Missing targets, unavailable inventory,
foreign names, lost owner state and disconnected sessions do not authorize
cleanup. Agent shutdown cancels and joins execution without deleting workloads.
Engine requests have context cancellation and a bounded client timeout.

Runtime errors publish an unavailable observation, never terminal or absence
evidence; previously terminal evidence is not refreshed by a failed read.
Heartbeat maintenance runs independently of the serial execution worker.

## Dependency direction

Shared node execution depends on typed API contracts and UniversalPod validation,
not Agent or Server implementation packages. Agent injects `Access` and Driver.

## Adding or changing an implementation

Run `go test ./pkg/execution/node/... ./pkg/server ./pkg/agent -short` from
`apps/rlark`. Real Engine acceptance is opt-in with
`RLARK_TEST_DOCKER_ENDPOINT=unix:///var/run/docker.sock` and
`RLARK_TEST_DOCKER_IMAGE=<locally-available-image>` when running
`go test ./pkg/execution/node/docker -run TestEngineLifecycle -v`.
That check covers the local Driver, not Task/Job end-to-end management acceptance.
The opt-in Server real-API acceptance combines Task/Job controllers, scoped mTLS
access, Runner, Engine, stop/new-run/delete and real API resourceVersion checks;
run `go test ./pkg/server -run TestUniversalPodDockerAgainstAPIServer -v` with the
same Engine variables and configured envtest assets. It does not exercise the
deployed Agent binary, Gateway or UI.
