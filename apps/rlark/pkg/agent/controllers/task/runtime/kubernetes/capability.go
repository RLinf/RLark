package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/version"
	apiversion "k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

// SidecarContainersMode selects how Agent assembly decides whether the local
// Kubernetes Runtime keeps Adapter-declared restartable init containers (native
// sidecars) or lowers them into ordinary containers.
type SidecarContainersMode string

const (
	// SidecarContainersAuto resolves support from the API Server version.
	SidecarContainersAuto SidecarContainersMode = "auto"
	// SidecarContainersEnabled keeps native sidecars without discovery.
	SidecarContainersEnabled SidecarContainersMode = "enabled"
	// SidecarContainersDisabled always lowers sidecars into ordinary containers.
	SidecarContainersDisabled SidecarContainersMode = "disabled"
)

// minimumSidecarContainersVersion is the first Kubernetes version that enables
// the SidecarContainers feature gate by default. Older API Servers silently
// drop `Container.restartPolicy`, which turns a declared sidecar into an init
// container that never terminates and blocks the Pod indefinitely.
var minimumSidecarContainersVersion = version.MustParseGeneric("1.29.0")

// serverVersionProbeTimeout bounds the single API Server version probe so that
// an unresponsive API Server fails Agent assembly instead of blocking it
// forever. The probe is issued once, so the timeout only has to cover one
// request to the local API Server.
const serverVersionProbeTimeout = 15 * time.Second

// Capabilities describes version-dependent Kubernetes Runtime capabilities.
// Values are resolved once during Agent assembly and are immutable afterwards.
type Capabilities struct {
	// NativeSidecarContainers reports whether the API Server honors
	// `Container.restartPolicy` on init containers, which is what makes a
	// declared sidecar a restartable init container.
	NativeSidecarContainers bool
}

// ServerVersionDiscoverer reports the version of the Kubernetes API Server the
// Agent realizes Tasks against. The probe must honor the passed context so that
// a cancelled assembly stops instead of issuing or completing the request.
type ServerVersionDiscoverer interface {
	ServerVersion(ctx context.Context) (*apiversion.Info, error)
}

// NewServerVersionDiscoverer builds a discoverer for the local cluster. The
// returned probe reads `/version` through the discovery client's REST client so
// that cancelling the context aborts the in-flight request, which the
// context-free discovery.ServerVersion helper cannot do.
func NewServerVersionDiscoverer(config *rest.Config) (ServerVersionDiscoverer, error) {
	client, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create local Kubernetes discovery client: %w", err)
	}
	return restServerVersionDiscoverer{client: client.RESTClient()}, nil
}

// restServerVersionDiscoverer probes the API Server version over a REST client.
type restServerVersionDiscoverer struct {
	client rest.Interface
}

// ServerVersion reads and decodes the API Server version document.
func (d restServerVersionDiscoverer) ServerVersion(ctx context.Context) (*apiversion.Info, error) {
	if d.client == nil {
		return nil, fmt.Errorf("local Kubernetes discovery client is not configured")
	}
	body, err := d.client.Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return nil, err
	}
	info := &apiversion.Info{}
	if err := json.Unmarshal(body, info); err != nil {
		return nil, fmt.Errorf("decode Kubernetes API Server version document: %w", err)
	}
	return info, nil
}

// ParseSidecarContainersMode validates a configured mode. An empty value keeps
// the automatic default so that operators do not have to track feature gates.
func ParseSidecarContainersMode(value string) (SidecarContainersMode, error) {
	switch mode := SidecarContainersMode(strings.ToLower(strings.TrimSpace(value))); mode {
	case "":
		return SidecarContainersAuto, nil
	case SidecarContainersAuto, SidecarContainersEnabled, SidecarContainersDisabled:
		return mode, nil
	default:
		return "", fmt.Errorf("unsupported sidecar containers mode %q: want auto, enabled or disabled", value)
	}
}

// ResolveCapabilities resolves Kubernetes Runtime capabilities for the local
// cluster. Explicit modes are honored verbatim; the automatic mode queries the
// API Server version and fails instead of guessing when it cannot be read, so
// an unreachable or unparsable API Server never silently changes Pod shape. The
// probe stops with the passed context and is additionally bounded by
// serverVersionProbeTimeout.
func ResolveCapabilities(ctx context.Context, mode SidecarContainersMode, discoverer ServerVersionDiscoverer) (Capabilities, error) {
	switch mode {
	case SidecarContainersEnabled:
		return Capabilities{NativeSidecarContainers: true}, nil
	case SidecarContainersDisabled:
		return Capabilities{NativeSidecarContainers: false}, nil
	case SidecarContainersAuto:
	default:
		return Capabilities{}, fmt.Errorf("unsupported sidecar containers mode %q: want auto, enabled or disabled", string(mode))
	}
	if discoverer == nil {
		return Capabilities{}, fmt.Errorf("sidecar containers mode %q requires Kubernetes API Server version discovery", string(SidecarContainersAuto))
	}
	if err := ctx.Err(); err != nil {
		return Capabilities{}, fmt.Errorf("discover Kubernetes API Server version: %w", err)
	}
	probeCtx, cancel := context.WithTimeout(ctx, serverVersionProbeTimeout)
	defer cancel()
	info, err := discoverer.ServerVersion(probeCtx)
	if err != nil {
		return Capabilities{}, fmt.Errorf("discover Kubernetes API Server version: %w", err)
	}
	supported, err := supportsNativeSidecarContainers(info)
	if err != nil {
		return Capabilities{}, err
	}
	return Capabilities{NativeSidecarContainers: supported}, nil
}

// supportsNativeSidecarContainers reports whether a discovered API Server
// version enables restartable init containers by default.
func supportsNativeSidecarContainers(info *apiversion.Info) (bool, error) {
	if info == nil {
		return false, fmt.Errorf("unknown Kubernetes API Server version")
	}
	parsed, err := serverVersion(info)
	if err != nil {
		return false, err
	}
	return parsed.AtLeast(minimumSidecarContainersVersion), nil
}

// serverVersion reads the reported version, preferring the full git version and
// falling back to the major/minor pair reported by distributions that publish
// suffixed minor versions such as "29+".
func serverVersion(info *apiversion.Info) (*version.Version, error) {
	if git := strings.TrimSpace(info.GitVersion); git != "" {
		if parsed, err := version.ParseGeneric(git); err == nil {
			return parsed, nil
		}
	}
	major := strings.TrimSpace(info.Major)
	minor := strings.TrimRight(strings.TrimSpace(info.Minor), "+")
	if major != "" && minor != "" {
		if parsed, err := version.ParseGeneric(major + "." + minor + ".0"); err == nil {
			return parsed, nil
		}
	}
	return nil, fmt.Errorf("parse Kubernetes API Server version (gitVersion %q, major %q, minor %q)", info.GitVersion, info.Major, info.Minor)
}
