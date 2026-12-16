package kubernetes

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	apiversion "k8s.io/apimachinery/pkg/version"
)

type stubDiscoverer struct {
	info    *apiversion.Info
	err     error
	calls   *int
	observe func(ctx context.Context) error
}

func (s stubDiscoverer) ServerVersion(ctx context.Context) (*apiversion.Info, error) {
	if s.calls != nil {
		*s.calls++
	}
	if s.observe != nil {
		if err := s.observe(ctx); err != nil {
			return nil, err
		}
	}
	return s.info, s.err
}

func TestParseSidecarContainersMode(t *testing.T) {
	cases := []struct {
		value string
		want  SidecarContainersMode
	}{
		{value: "", want: SidecarContainersAuto},
		{value: "auto", want: SidecarContainersAuto},
		{value: " Enabled ", want: SidecarContainersEnabled},
		{value: "DISABLED", want: SidecarContainersDisabled},
	}
	for _, tc := range cases {
		mode, err := ParseSidecarContainersMode(tc.value)
		if err != nil {
			t.Fatalf("ParseSidecarContainersMode(%q) error: %v", tc.value, err)
		}
		if mode != tc.want {
			t.Fatalf("ParseSidecarContainersMode(%q)=%q, want %q", tc.value, mode, tc.want)
		}
	}
	if _, err := ParseSidecarContainersMode("lowered"); err == nil {
		t.Fatal("invalid sidecar containers mode was accepted")
	}
}

func TestResolveCapabilitiesExplicitModesSkipDiscovery(t *testing.T) {
	calls := 0
	failing := stubDiscoverer{err: errors.New("API Server unreachable"), calls: &calls}
	// Explicit modes must not depend on the API Server, so they also resolve
	// after the assembly context is already cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	enabled, err := ResolveCapabilities(ctx, SidecarContainersEnabled, failing)
	if err != nil || !enabled.NativeSidecarContainers {
		t.Fatalf("enabled mode: capabilities=%#v err=%v", enabled, err)
	}
	disabled, err := ResolveCapabilities(ctx, SidecarContainersDisabled, failing)
	if err != nil || disabled.NativeSidecarContainers {
		t.Fatalf("disabled mode: capabilities=%#v err=%v", disabled, err)
	}
	if calls != 0 {
		t.Fatalf("explicit modes issued %d version probes", calls)
	}
}

func TestResolveCapabilitiesAutoFollowsServerVersion(t *testing.T) {
	cases := []struct {
		name string
		info *apiversion.Info
		want bool
	}{
		{name: "git version below minimum", info: &apiversion.Info{GitVersion: "v1.26.15", Major: "1", Minor: "26"}, want: false},
		{name: "git version at minimum", info: &apiversion.Info{GitVersion: "v1.29.0", Major: "1", Minor: "29"}, want: true},
		{name: "git version above minimum", info: &apiversion.Info{GitVersion: "v1.30.14-eks-1b2b3c4", Major: "1", Minor: "30"}, want: true},
		{name: "major minor fallback with suffix", info: &apiversion.Info{Major: "1", Minor: "31+"}, want: true},
		{name: "major minor fallback below minimum", info: &apiversion.Info{GitVersion: "unknown", Major: "1", Minor: "28"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capabilities, err := ResolveCapabilities(context.Background(), SidecarContainersAuto, stubDiscoverer{info: tc.info})
			if err != nil {
				t.Fatalf("ResolveCapabilities error: %v", err)
			}
			if capabilities.NativeSidecarContainers != tc.want {
				t.Fatalf("NativeSidecarContainers=%t, want %t", capabilities.NativeSidecarContainers, tc.want)
			}
		})
	}
}

func TestResolveCapabilitiesAutoFailsInsteadOfGuessing(t *testing.T) {
	t.Run("discovery error", func(t *testing.T) {
		_, err := ResolveCapabilities(context.Background(), SidecarContainersAuto, stubDiscoverer{err: errors.New("API Server unreachable")})
		if err == nil || !strings.Contains(err.Error(), "API Server unreachable") {
			t.Fatalf("err=%v, want the discovery failure to be reported", err)
		}
	})
	t.Run("missing discoverer", func(t *testing.T) {
		if _, err := ResolveCapabilities(context.Background(), SidecarContainersAuto, nil); err == nil {
			t.Fatal("automatic mode resolved capabilities without a discoverer")
		}
	})
	t.Run("missing version", func(t *testing.T) {
		if _, err := ResolveCapabilities(context.Background(), SidecarContainersAuto, stubDiscoverer{}); err == nil {
			t.Fatal("automatic mode resolved capabilities from an unknown version")
		}
	})
	t.Run("unparsable version", func(t *testing.T) {
		info := &apiversion.Info{GitVersion: "unknown", Major: "", Minor: "unstable"}
		if _, err := ResolveCapabilities(context.Background(), SidecarContainersAuto, stubDiscoverer{info: info}); err == nil {
			t.Fatal("automatic mode resolved capabilities from an unparsable version")
		}
	})
	t.Run("unsupported mode", func(t *testing.T) {
		if _, err := ResolveCapabilities(context.Background(), SidecarContainersMode("lowered"), stubDiscoverer{}); err == nil {
			t.Fatal("unsupported mode resolved capabilities")
		}
	})
}

func TestResolveCapabilitiesAutoStopsOnCancelledContext(t *testing.T) {
	calls := 0
	discoverer := stubDiscoverer{info: &apiversion.Info{GitVersion: "v1.31.0"}, calls: &calls}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ResolveCapabilities(ctx, SidecarContainersAuto, discoverer); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want a context.Canceled failure", err)
	}
	if calls != 0 {
		t.Fatalf("cancelled assembly issued %d version probes", calls)
	}
}

func TestResolveCapabilitiesAutoPropagatesProbeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	discoverer := stubDiscoverer{
		info: &apiversion.Info{GitVersion: "v1.31.0"},
		observe: func(probeCtx context.Context) error {
			cancel()
			<-probeCtx.Done()
			return probeCtx.Err()
		},
	}
	if _, err := ResolveCapabilities(ctx, SidecarContainersAuto, discoverer); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want the probe cancellation to be reported", err)
	}
}

func TestResolveCapabilitiesAutoBoundsProbeWithTimeout(t *testing.T) {
	var (
		deadline    time.Time
		hasDeadline bool
	)
	discoverer := stubDiscoverer{
		info: &apiversion.Info{GitVersion: "v1.31.0"},
		observe: func(probeCtx context.Context) error {
			deadline, hasDeadline = probeCtx.Deadline()
			return nil
		},
	}
	if _, err := ResolveCapabilities(context.Background(), SidecarContainersAuto, discoverer); err != nil {
		t.Fatalf("ResolveCapabilities error: %v", err)
	}
	if !hasDeadline {
		t.Fatal("version probe ran without an explicit timeout")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > serverVersionProbeTimeout {
		t.Fatalf("probe deadline in %s, want a positive bound of at most %s", remaining, serverVersionProbeTimeout)
	}
}
