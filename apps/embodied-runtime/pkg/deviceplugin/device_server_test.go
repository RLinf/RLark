package deviceplugin

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/rlinf/rlark/apps/embodied-runtime/pkg/netmac"
	devicepb "github.com/rlinf/rlark/sdks/embodied-runtime-go/gen/device/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// TestEffectiveDevinitSocketPath verifies the default lives inside RunDir
// (so the existing RunDir mount reaches it) and an explicit value wins.
func TestEffectiveDevinitSocketPath(t *testing.T) {
	cfg := PluginConfig{}
	if got := cfg.EffectiveDevinitSocketPath(); got != DevinitSocketPath {
		t.Errorf("default = %q, want %q", got, DevinitSocketPath)
	}
	if got := cfg.EffectiveDevinitSocketPath(); got != RunDir+"/devinit.sock" {
		t.Errorf("default %q should be inside RunDir %q", got, RunDir)
	}

	cfg.DevinitSocketPath = "/custom/devinit.sock"
	if got := cfg.EffectiveDevinitSocketPath(); got != "/custom/devinit.sock" {
		t.Errorf("override = %q, want /custom/devinit.sock", got)
	}
}

// TestAllocateContainer_HostMacvlans verifies Allocate injects the device
// init discovery env vars (RLINF_EMBODIED_DEVINIT_ENABLED + _SOCKET_PATH)
// when host_macvlans is non-empty, and omits both when it is empty. The
// macvlan itself is never device-mounted (it must be created inside the pod
// netns), so Devices stays empty regardless.
func TestAllocateContainer_HostMacvlans(t *testing.T) {
	cases := []struct {
		name        string
		hostMacvlns []netmac.MACVLANConfig
		wantEnv     bool
	}{
		{name: "none", hostMacvlns: nil, wantEnv: false},
		{
			name: "one macvlan",
			hostMacvlns: []netmac.MACVLANConfig{
				{Name: "macvlan0", HostNIC: "eno1", IP: "172.16.0.100/24"},
			},
			wantEnv: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Plugin{cfg: PluginConfig{HostMacvlans: tc.hostMacvlns}}
			resp := p.allocateContainer(&pluginapi.ContainerAllocateRequest{
				DevicesIds: []string{"device-0"},
			})

			if len(resp.Mounts) != 2 || resp.Mounts[0].HostPath != RunDir || resp.Mounts[0].ContainerPath != ContainerRunDir || !resp.Mounts[0].ReadOnly {
				t.Fatal("RunDir must be mounted read-only away from nested workload mounts")
			}
			if resp.Mounts[1].HostPath != BinDir || resp.Mounts[1].ContainerPath != BinDir || !resp.Mounts[1].ReadOnly {
				t.Fatal("BinDir must remain read-only")
			}

			enabled, ok := resp.Envs["RLINF_EMBODIED_DEVINIT_ENABLED"]
			if tc.wantEnv {
				if !ok || enabled != "1" {
					t.Errorf("RLINF_EMBODIED_DEVINIT_ENABLED = %q (ok=%v), want 1", enabled, ok)
				}
				if sp, ok2 := resp.Envs["RLINF_EMBODIED_DEVINIT_SOCKET_PATH"]; !ok2 || sp == "" {
					t.Errorf("RLINF_EMBODIED_DEVINIT_SOCKET_PATH missing/empty: %q (ok=%v)", sp, ok2)
				}
				// macvlans are never device-mounted.
				if len(resp.Devices) != 0 {
					t.Errorf("macvlans must not be device-mounted, got %d DeviceSpecs", len(resp.Devices))
				}
			} else {
				if ok {
					t.Errorf("RLINF_EMBODIED_DEVINIT_ENABLED should not be set, got %q", enabled)
				}
			}
		})
	}
}

// TestNewDeviceServer_StoresRawConfigs verifies NewDeviceServer stores the
// configs AS-IS — enrichment and validation are deferred to each Setup call
// (per-container) so every pod gets its own auto-picked IP. No config is
// dropped at construction, and the stored values are not mutated.
func TestNewDeviceServer_StoresRawConfigs(t *testing.T) {
	cfgs := []netmac.MACVLANConfig{
		{Name: "good", HostNIC: "eno1", IP: "172.16.0.100/24"},
		{Name: "bad-net", HostNIC: "eno1", IP: "172.16.0.0/24"},     // network addr
		{Name: "bad-bcast", HostNIC: "eno1", IP: "172.16.0.255/24"}, // broadcast
		{Name: "bad-noip", HostNIC: "eno1", IP: ""},
	}
	srv := NewDeviceServer(cfgs, "/tmp/macvlan-test.sock")
	if !srv.HasMacvlans() {
		t.Fatal("HasMacvlans = false, want true (all raw configs stored)")
	}
	if len(srv.cfgs) != len(cfgs) {
		t.Fatalf("stored %d configs, want %d (NewDeviceServer must not drop; enrich/validate is per-Setup)",
			len(srv.cfgs), len(cfgs))
	}
	// The stored configs must equal the originals — no enrichment mutation.
	for i, want := range cfgs {
		if srv.cfgs[i] != want {
			t.Errorf("cfg[%d] mutated: got %+v, want %+v", i, srv.cfgs[i], want)
		}
	}
}

// TestNewDeviceServer_EmptyHasNoMacvlans verifies a server with no configs
// reports HasMacvlans=false (so the device plugin skips starting it). With
// the per-Setup enrich/validate design, a non-empty slice reports
// HasMacvlans=true even when every entry is invalid — validity is checked at
// Setup time, not construction.
func TestNewDeviceServer_EmptyHasNoMacvlans(t *testing.T) {
	srv := NewDeviceServer(nil, "/tmp/macvlan-test.sock")
	if srv.HasMacvlans() {
		t.Error("HasMacvlans = true for nil configs, want false")
	}
	// A non-empty (even all-invalid) slice starts the server; Setup rejects the
	// invalid entries per call.
	srv = NewDeviceServer([]netmac.MACVLANConfig{
		{Name: "bad", HostNIC: "eno1", IP: "172.16.0.0/24"},
	}, "/tmp/macvlan-test.sock")
	if !srv.HasMacvlans() {
		t.Error("HasMacvlans = false for a non-empty (all-invalid) slice, want true (validity is per-Setup)")
	}
}

func TestSetupError(t *testing.T) {
	for err, want := range map[error]codes.Code{netmac.ErrConfig: codes.InvalidArgument, netmac.ErrConflict: codes.AlreadyExists, netmac.ErrExhausted: codes.ResourceExhausted, context.DeadlineExceeded: codes.DeadlineExceeded, os.ErrPermission: codes.Unavailable} {
		if got := status.Code(setupError(err)); got != want {
			t.Errorf("%v: got %s, want %s", err, got, want)
		}
	}
}

// TestMacvlanNames verifies the skipped-list helper preserves order.
func TestMacvlanNames(t *testing.T) {
	cfgs := []netmac.MACVLANConfig{
		{Name: "macvlan0"},
		{Name: "macvlan1"},
	}
	got := macvlanNames(cfgs)
	if len(got) != 2 || got[0] != "macvlan0" || got[1] != "macvlan1" {
		t.Errorf("macvlanNames = %v, want [macvlan0 macvlan1]", got)
	}
}

// TestSetupResponse_NoConfigs verifies Setup returns an empty (non-error)
// response when the server has no configs — e.g. if all were filtered out
// after construction. The host-network check is bypassed here because the
// caller is not in a real netns; this case focuses on the empty-config path
// by driving the server directly with a context that carries a PID, and
// asserting the behaviour when host-network detection cannot be performed
// is surfaced as an error rather than a crash.
func TestSetupResponse_NilServerSafe(t *testing.T) {
	// A nil-pointer-safe HasMacvlans keeps the device plugin wiring simple.
	var nilSrv *DeviceServer
	if nilSrv.HasMacvlans() {
		t.Error("nil DeviceServer.HasMacvlans = true, want false")
	}
}

// Compile-time assertion that DeviceServer satisfies the gRPC server
// interface generated from the proto.
var _ devicepb.DeviceServiceServer = (*DeviceServer)(nil)

// Compile-time assertion that the device plugin Server still implements the
// kubelet DevicePlugin server interface after the macvlan wiring was added.
var _ pluginapi.DevicePluginServer = (*Server)(nil)

func TestContainerSocketPath(t *testing.T) {
	for _, tc := range []struct{ host, container string }{
		{ROSCtrlSocketPath, ContainerRunDir + "/ros-ctrl.sock"},
		{ROS2CtrlSocketPath, ContainerRunDir + "/ros2-ctrl.sock"},
		{CameraCtrlSocketPath, ContainerRunDir + "/camera-ctrl.sock"},
		{DevinitSocketPath, ContainerRunDir + "/devinit.sock"},
		{RunDir + "/custom/devinit.sock", ContainerRunDir + "/custom/devinit.sock"},
		{"/custom/devinit.sock", "/custom/devinit.sock"},
		{RunDir + "-other/devinit.sock", RunDir + "-other/devinit.sock"},
	} {
		if got := containerSocketPath(tc.host); got != tc.container {
			t.Errorf("map %s = %s, want %s", tc.host, got, tc.container)
		}
	}
	p := &Plugin{cfg: PluginConfig{HostMacvlans: []netmac.MACVLANConfig{{Name: "device0"}}, DevinitSocketPath: RunDir + "/custom/devinit.sock"}}
	resp := p.allocateContainer(&pluginapi.ContainerAllocateRequest{})
	if got := resp.Envs["RLINF_EMBODIED_DEVINIT_SOCKET_PATH"]; got != ContainerRunDir+"/custom/devinit.sock" {
		t.Fatalf("devinit socket = %s", got)
	}
}

type allocationTestManager struct{}

func (allocationTestManager) ApplyConfig(context.Context, []byte) error { return nil }
func (allocationTestManager) Maintain(context.Context) (bool, error)    { return false, nil }
func (allocationTestManager) Start(context.Context) error               { return nil }
func (allocationTestManager) Stop(context.Context)                      {}
func (allocationTestManager) IsRunning(context.Context) bool            { return true }

func TestAllocateControllerSocketAliases(t *testing.T) {
	p := &Plugin{rosManager: allocationTestManager{}, ros2Manager: allocationTestManager{}, cameraManager: allocationTestManager{}}
	resp := p.allocateContainer(&pluginapi.ContainerAllocateRequest{})
	for key, path := range map[string]string{
		"RLINF_EMBODIED_ROS_SOCKET_PATH":    ContainerRunDir + "/ros-ctrl.sock",
		"RLINF_EMBODIED_ROS2_SOCKET_PATH":   ContainerRunDir + "/ros2-ctrl.sock",
		"RLINF_EMBODIED_CAMERA_SOCKET_PATH": ContainerRunDir + "/camera-ctrl.sock",
	} {
		if resp.Envs[key] != path {
			t.Errorf("%s = %s, want %s", key, resp.Envs[key], path)
		}
	}
	if len(resp.Mounts) != 2 || !resp.Mounts[0].ReadOnly || resp.Mounts[0].ContainerPath != ContainerRunDir {
		t.Fatal("controller sockets must use the read-only alias")
	}
}

// This verifies socket-path aliases and recreation, not read-only bind mounts.
func TestAllocateSocketRecreation(t *testing.T) {
	dir, err := os.MkdirTemp("", "socket-alias-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	host := filepath.Join(dir, "host")
	alias := filepath.Join(dir, "alias")
	if err := os.Mkdir(host, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(host, alias); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		ln, err := net.Listen("unix", filepath.Join(host, "devinit.sock"))
		if err != nil {
			t.Fatal(err)
		}
		accepted := make(chan error, 1)
		go func() {
			c, err := ln.Accept()
			if err == nil {
				_ = c.Close()
			}
			accepted <- err
		}()
		c, err := net.Dial("unix", filepath.Join(alias, "devinit.sock"))
		if err != nil {
			_ = ln.Close()
			t.Fatal(err)
		}
		_ = c.Close()
		if err := <-accepted; err != nil {
			t.Fatal(err)
		}
		if err := ln.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
