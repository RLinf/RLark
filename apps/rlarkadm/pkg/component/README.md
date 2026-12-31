# Deployment components

## Scope

This package defines deployment components, images, commands, and dependency ordering. Configuration and
validation remain in [core deployment](../../../rlark/pkg/deployment/README.md).

## Package map

| Part | Responsibility |
| --- | --- |
| `component.go`, `crd.go`, `kcp.go` | Component manifests and callbacks |
| `types/` | Shared configuration aliases and component callback contracts |
| `constants/` | Component identifiers |

## Interactions and contracts

Environment execution in [deployment](../deployment/README.md) consumes component definitions; readiness
callbacks use `health`. Callback types live below both packages to avoid an import cycle. Existing callbacks
retrieve Kubernetes clients and kubeconfig from `deployment/context`; this context contract remains in use,
not an explicit constructor dependency model. Certificate generation consumes the shared configuration aliases.

## Key mechanisms

Core and Gateway serving manifests mount separate runtime database Secrets and use `--storage-managed`.
They also mount only their own owner Secret for startup initialization; owner connections close before serving.
Gateway uses Recreate to terminate its old Pods before replacement Pods start.
Server follows the optional installer-owned PostgreSQL component. Gateway and Controller Manager follow Server.
With a scheduling reader, Controller Manager also depends on Gateway and mounts a separate read-only Secret.
For installer-owned PostgreSQL, Gateway receives the reader role name to grant view access during initialization.
PostgreSQL has one replica independent of application replicas, a Recreate strategy, and a TCP readiness check
that excludes the temporary bootstrap server. Its default storage is a 30Gi PVC unless overridden.
`PostgreSQLBootstrapSQL` defines fresh-instance roles/databases and default DML grants; it does not migrate an
existing data directory. Credentials occur in Secrets, not application environment variables or ConfigMaps.

## Dependency direction

Component definitions depend on core configuration, leaf constants/types, health checks, and the deployment
context helper, not administration operation assembly or upgrade-worker execution.

## Adding or changing an implementation

Run `go test ./apps/rlarkadm/... ./apps/rlark/pkg/testutil -short -count=1` and
`make -C apps/rlarkadm lint`. Keep component/image selection, deployment example, and configuration alias tests.
