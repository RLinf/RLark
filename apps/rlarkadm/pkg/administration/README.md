# Administration implementation

## Scope

This package selects and assembles install, uninstall, and deployment-upgrade operations.
Component definitions, environment-specific effects, and result summaries live in sibling packages. Shared DeployConfig data
and validation belong to [core deployment](../../../rlark/pkg/deployment/README.md).

## Package map

| Part | Responsibility |
| --- | --- |
| `administration/` | Install, uninstall, and upgrade operation selection |
| [`component/`](../component/README.md) | Component definitions, constants, and callback types |
| [`deployment/`](../deployment/README.md) | Environment-specific effects, upgrade application, and results |
| `health/` | Component readiness checks |
| `certificate/` | Certificate preparation |
| [`upgradeexecutor/`](../upgradeexecutor/README.md) | Upgrade-worker verification and rollback |
| `servercli/` | Operator-only Server access |

## Interactions and contracts

Commands in `cmd/rlarkadm/` select operations. The [CLI reference](../../../rlark/docs/reference/cli.md)
and [configuration reference](../../../rlark/docs/reference/configuration.md) own flags and configuration fields.
The [upgrade executor](../upgradeexecutor/README.md) adds health verification and rollback around administration operations.
`rlarkctl` is an operator-only Server client, not a platform-user interface; revocation is not implemented server-side.
Deployment scaffolding for Docker and Raw does not provide workload runtime support.

## Dependency direction

Administration depends on `api/`, shared core contracts, and environment clients; it must not import Gateway.
Core packages must not import administration. Lower-level packages do not import this operation assembly;
the upgrade executor calls it to apply the selected upgrade or rollback. Configuration aliases retain the single shared schema.

## Adding or changing an implementation

Keep execution out of shared configuration and preserve error chains. Verify image selection per component,
strict loading, alias/wire compatibility, installation failures, and uninstall ownership safeguards.
Run `go test ./apps/rlarkadm/... -short -count=1` and `make -C apps/rlarkadm lint` from the repository root.
For deployment procedures see [Deployment](../../../rlark/docs/deployment.md); build and packaging are documented
in [Local Development](../../../rlark/docs/developer-guide/local-development.md).
