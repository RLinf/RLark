# Shared deployment configuration

## Scope

This package owns the single DeployConfig definition used by Gateway deployment defaults and administration.
It loads configuration files, validates install or upgrade inputs, and resolves SSH addresses and image pull policy.
It does not register components or perform deployment effects.

## Interactions and contracts

The [configuration reference](../../docs/reference/configuration.md) owns user-facing fields and examples.
Administration aliases these types rather than maintaining another schema. Gateway validates its data-plane
defaults against the shared contract without invoking administration. Component callbacks and result summaries
belong to the [administration package](../../../rlarkadm/pkg/administration/README.md).

## Key mechanisms

File loading uses strict YAML decoding and preserves read/decode error chains. Loading does not validate;
callers select install validation or upgrade validation explicitly. Upgrade validation omits certificate requirements.
Validation requires exactly one environment and rejects unsupported image pull policy values.
Docker and Raw configuration forms do not imply implemented workload runtimes.
Control-plane validation requires Kubernetes automation and PostgreSQL configurations for two databases and four
distinct application users. An optional fifth user reads the scheduling view in the Gateway database. Migration/runtime pairs must target the same database and TLS mode. Installer-owned
PostgreSQL is explicit; a connection configuration alone never requests a local database instance. The
[configuration reference](../../docs/reference/configuration.md#managed-control-plane-storage) owns the field contract.

## Dependency direction

This package depends on standard libraries, YAML decoding, and Kubernetes core types, not application execution.

## Adding or changing an implementation

Update the authoritative configuration reference and its Chinese counterpart for contract changes.
Run `go test ./apps/rlark/pkg/deployment ./apps/rlarkadm/pkg/component/types -count=1` from the repository root
to check validation, strict loading, wire round trips, and alias compatibility.
