# Core and application boundaries

## Scope

The core module owns Server, Controller Manager, Agent, networking, shared resource identity,
tenant scoping, authentication primitives, persistence, distribution, logging, metrics, and version contracts.
Gateway and administration are separate application modules, not runtime plugins.

## Package map

| Owner | Responsibility |
| --- | --- |
| `apps/rlark/pkg/` | Core implementations and shared contracts |
| [deployment](deployment/README.md) | Shared DeployConfig schema, loading, validation, and defaults |
| [nodemetadata](nodemetadata/README.md) | Existing Node metadata ownership, compatibility reads and validation |
| [nodeplacement](nodeplacement/README.md) | Native candidate restrictions, affinity composition and matching |
| [Gateway](../../rlark-gateway/pkg/gateway/README.md) | HTTP routing, request handling, storage access, and restore orchestration |
| [Administration](../../rlarkadm/pkg/administration/README.md) | Deployment assembly and install/uninstall/upgrade effects |
| [Upgrade executor](../../rlarkadm/pkg/upgradeexecutor/README.md) | Upgrade health checks, rollback, and terminal outcomes |

## Interactions and contracts

CRD types and generated clients belong to `api/`. Both applications consume these and core contracts.
Shared deployment configuration contains data and validation, not component callbacks or execution.
Application-specific routing, command assembly, and deployment effects belong to their application.
HTTP contracts remain in the [API reference](../docs/api/reference.md), deployment fields in the
[configuration reference](../docs/reference/configuration.md), and CLI flags in the [CLI reference](../docs/reference/cli.md).

## Dependency direction

Core must not import Gateway or administration. Gateway and administration must not import each other.
Applications depend on core and `api/`; command entry points assemble application dependencies.

## Adding or changing an implementation

Keep shared packages free of application registration and constructor side effects.
Run `go test ./apps/rlark/pkg/testutil -count=1` from the repository root for application and image boundaries,
then `make lint-go` and `make test-go`. Build/image/release procedures are documented in
[Local Development](../docs/developer-guide/local-development.md); deployment image selection is in
[Deployment](../docs/deployment.md).
