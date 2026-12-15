# Addon Catalog

## Scope

This directory is the built-in Addon catalog. Each addon is a subdirectory containing an `addon.yaml` metadata file and a `manifests/` directory of Go-template YAML files. `pkg/addons/catalog.go` discovers and registers every `catalog/*/addon.yaml` through `//go:embed`; adding an addon requires no Go code change.

## Package map

```
catalog/
└── my-addon/
    ├── addon.yaml          # addon metadata and parameter definitions
    └── manifests/          # Go-template YAML files
        ├── deployment.yaml
        └── service.yaml
```

## Interactions and contracts

### addon.yaml fields

| Field | Description |
|------|------|
| `name` | Unique identifier (must match the directory name) |
| `displayName` | Name shown in the UI |
| `category` | One of `storage` \| `monitoring` \| `device-plugin` \| `network` \| `other` |
| `version` | Version string |
| `description` | Feature description |
| `icon` | Icon identifier for the UI (for example `database`/`cpu`/`monitor`/`package`) |
| `parameters` | Optional list of configurable parameters |

### parameter fields

| Field | Description |
|------|------|
| `name` | Parameter key, referenced in templates as `.Values.<name>` |
| `displayName` | Name shown in the UI |
| `description` | Parameter description |
| `type` | `string` \| `text` \| `enum` \| `bool` \| `int` |
| `default` | Default value |
| `options` | Allowed values for `enum` |
| `required` | Whether the parameter is mandatory |

### Template variables

YAML files under `manifests/` use Go template syntax with these variables:

| Variable | Description |
|------|------|
| `.Values.<param>` | Parameter value defined in `addon.yaml` |
| `.Namespace` | Namespace of the Addon CR (the cluster ID) |
| `.AddonName` | Name of the Addon CR |
| `.AddonUID` | UID of the Addon CR |
| `.AddonLabels` | Label map to inject (rarely needed manually) |

The Agent owns the identification labels: it automatically injects `rlark.io/addon-name` and `rlark.io/addon-uid` into every rendered top-level resource; templates do not add them manually.

### Custom template functions

| Function | Description |
|------|------|
| `splitList sep s` | Split a string into a list by separator |
| `indent n s` | Indent every line by n spaces |

## Dependency direction

Catalog content is data only. `pkg/addons/catalog.go` embeds and parses it; nothing in this directory imports Go packages.

## Adding or changing an implementation

1. Create a new directory under `catalog/` named after the addon.
2. Write `addon.yaml`.
3. Write Go-template YAML files under `manifests/`.
4. Rebuild; the addon is discovered automatically.

Validate from `apps/rlark`:

```bash
go test ./pkg/addons/...
```
