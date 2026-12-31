# Addon Catalog

## Scope

Most Addons keep Go-template YAML under `manifests/`. Addons that reuse a Helm chart declare `renderer` and parameter-to-values mappings in `addon.yaml`, using the chart’s own `values.yaml` defaults. The shared `pkg/addons/helm.go` renderer handles parsing, merging, schema validation, and offline rendering; no per-Addon Go adapter is needed. It does not run Helm commands, create releases, or download charts.

Embodied Runtime selects the single chart in `apps/embodied-runtime/charts/embodied-runtime`. `apps/embodied-runtime/charts` is a separate standard-library-only Go resource module; its `all:` embed includes `_helpers.tpl`. The catalog has no second values file: model, images, controller switches, and resource names come from chart defaults unless the user supplies an override through individual parameters or advanced Chart values. Device-specific behavior stays in the chart: it normalizes node-level `robots`/`macvlans` shorthand into `ros` and derives plugin hostPID from host macvlans and renders the webhook only when `webhook.enabled` is also true.

The Agent only consumes rendered YAML, independent of the Addon name or renderer. It injects ownership labels, applies resources, checks ordinary workload readiness, and prunes removed resources using the same cleanup path as uninstall. Each reconcile submits desired YAML through Server-Side Apply with the fixed `rlark-addon` field manager and no force. Only desired YAML fields are submitted; runtime-owned fields such as Service allocations and certificate data are omitted from templates. The API server merges fields according to its resource schema, without a Kind/field preservation whitelist. Ownership labels and resource-version preconditions fence updates; a concurrent create is rejected rather than adopted. Update ownership recorded under `rlark-addon` is transferred using the Kubernetes migration helper; unrelated managers are not migrated. A differing field owned by a legacy or external manager produces a conflict that must be resolved explicitly, not silently overwritten. Before local writes, the Agent persists rendered GVKs in the Addon annotation `rlark.io/addon-resource-kinds`, retaining historical kinds across chart upgrades. Cleanup lists those kinds as unstructured resources and filters by Addon name and UID; new chart kinds need no Go cleanup registration. Missing or empty inventory skips deletion; the controller does not infer historical types or use a fixed fallback list. Namespace scope comes from API discovery, not a Kind whitelist. New APIs must exist and be discoverable; ordinary readiness still covers Deployment, DaemonSet, and StatefulSet rather than interpreting arbitrary custom-resource status.

Changes to templates and chart defaults flow through the shared renderer without new Go adapters. User parameter values override chart defaults; the built-in Embodied Runtime entry declares only the four UI switch defaults (false), leaving other defaults to the chart; a changed values path or a new UI input requires updating catalog YAML mappings. Chart updates require rebuilding the Agent; Gateway also embeds this catalog for parameter discovery. Other Addons retain the ordinary metadata-plus-manifests registration path.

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
| `renderer` | Optional Helm renderer configuration; omitted for Go-template manifests |

### parameter fields

| Field | Description |
|------|------|
| `name` | Parameter key, referenced in templates as `.Values.<name>` |
| `displayName` | Name shown in the UI |
| `description` | Parameter description |
| `type` | UI input type: `string` \| `text` \| `enum` \| `bool` \| `int` |
| `default` | Default value |
| `options` | Allowed values for `enum` |
| `required` | Whether the parameter is mandatory |
| `valueType` | Helm parsing type: `string` (default), `int`, `bool`, `yaml` (single document), or `selector` (`label=value`) |
| `valuesPaths` | Helm values destination paths; one or more per parameter, except the renderer’s `valuesParameter` |

### Helm renderer

```yaml
renderer:
  type: helm
  chart: embodied-runtime
  releaseName: embodied-runtime
  namespacePath: namespace
  valuesParameter: chartValues
parameters:
  - name: image
    type: string
    valueType: string
    valuesPaths: [devicePlugin.image, webhook.devinitImage]
    required: false
  - name: chartValues
    type: text
    valueType: yaml
    required: false
```

`chart` selects assets registered in `helm.go`. `releaseName` is optional (defaults to the Addon CR name), and `namespacePath` optionally writes the render namespace into chart values. `valuesParameter` optionally names a YAML parameter merged as a native values mapping before individual parameters. These renderer and mapping fields are internal and do not change the UI metadata payload.

Effective values are chart defaults, advanced Chart values, individual parameter values (or their declared defaults), then `namespacePath`. Advanced values require a single YAML mapping; maps merge recursively, lists replace in full, and explicit nulls follow Helm semantics. Embodied Runtime leaves other parameter defaults unset. Optional ROS, Camera, ROS2, and Webhook switches use an enum with only `true` and `false`, default to `false`, and override the corresponding enabled fields in advanced values. Controllers are disabled by chart default; images and device configuration are used only when the corresponding controller is enabled. Webhook enablement also requires host macvlans. Optional blank inputs preserve structured defaults. Paths traverse maps and existing list entries, for example `devicePlugin.tolerations.0.key`; list entries must exist in the chart defaults or advanced values. Chart `values.schema.json` validates business-specific shapes. Native values and compatibility conversions belong to the chart/catalog, not the shared parser or Agent.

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
3. Write Go-template YAML files under `manifests/`, or declare `renderer` and parameter mappings. A new chart needs its assets registered once in `helm.go`; additional catalog entries can reuse that registration without new Go adapters.
4. Rebuild; the addon is discovered automatically.

Validate from `apps/rlark`:

```bash
go test ./pkg/addons/...
```
