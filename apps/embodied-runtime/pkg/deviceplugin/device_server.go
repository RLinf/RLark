package deviceplugin

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/rlinf/rlark/apps/embodied-runtime/pkg/netmac"
	"github.com/rlinf/rlark/apps/embodied-runtime/pkg/utils"
	devicepb "github.com/rlinf/rlark/sdks/embodied-runtime-go/gen/device/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ---------------------------------------------------------------------------
// DeviceServer — on-demand device gRPC service exposed by the device
// plugin over a Unix socket (inside RunDir, already mounted into
// requesting pods). A pod's init container runs the `devinit` CLI, which
// connects to the socket and calls Setup; the server reads the caller's
// PID from the socket peer credentials (SO_PEERCRED) to target that PID's
// namespace.
//
// DeviceServer is the general host for on-demand device setup that cannot
// be delivered via Allocate (which only does device mounts). Macvlan setup
// is one such service — the only one today: a macvlan is a network
// interface that must be created inside the target netns, so it cannot be
// mounted. It is created via pkg/netmac (SetupNode), and pods
// using hostNetwork are detected (their netns == host netns) and skipped
// so a macvlan is never dropped into the host netns. As more on-demand
// device services are needed they can be hosted here alongside the
// macvlan setup RPC.
// ---------------------------------------------------------------------------

// DeviceServer implements device.v1.DeviceService (the macvlan setup RPC,
// the first service it hosts). It owns the Unix socket listener and gRPC
// server, and serves the node-level host_macvlans config to whichever pod
// asks.
type DeviceServer struct {
	devicepb.UnimplementedDeviceServiceServer

	cfgs   []netmac.MACVLANConfig
	socket string

	// srv is set in Start and read in Stop. mu guards started + srv so Stop
	// does not race with a concurrent/incomplete Start.
	mu      sync.Mutex
	srv     *grpc.Server
	started bool
}

// NewDeviceServer keeps raw configs for per-request observation and planning.
func NewDeviceServer(cfgs []netmac.MACVLANConfig, socketPath string) *DeviceServer {
	// Copy so a later mutation of the caller's slice can't affect the stored
	// configs; they are re-enriched per Setup from these pristine originals.
	stored := append([]netmac.MACVLANConfig(nil), cfgs...)
	return &DeviceServer{
		cfgs:   stored,
		socket: socketPath,
	}
}

// HasMacvlans reports whether the server has any usable macvlan config to
// serve. When false the device plugin does not start the service.
func (s *DeviceServer) HasMacvlans() bool { return s != nil && len(s.cfgs) > 0 }

// SocketPath returns the Unix socket path the service listens on.
func (s *DeviceServer) SocketPath() string { return s.socket }

// Start creates the socket, registers the gRPC service, and serves. It
// blocks until Stop is called or the listener errors. Safe to call once.
func (s *DeviceServer) Start() error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return fmt.Errorf("macvlan server already started")
	}
	s.started = true
	s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.socket), 0755); err != nil {
		return fmt.Errorf("create macvlan socket dir: %w", err)
	}
	if err := os.Remove(s.socket); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale macvlan socket: %w", err)
	}

	raw, err := net.Listen("unix", s.socket)
	if err != nil {
		return fmt.Errorf("listen macvlan socket %s: %w", s.socket, err)
	}
	// Wrap the listener so each accepted connection carries its peer PID
	// through to the gRPC handler (see utils.PeerPIDListener /
	// utils.PIDFromContext).
	listener := &utils.PeerPIDListener{Listener: raw}

	srv := grpc.NewServer()
	devicepb.RegisterDeviceServiceServer(srv, s)

	// Publish srv under the lock so Stop (which may be called concurrently)
	// sees a fully-constructed server to GracefulStop.
	s.mu.Lock()
	s.srv = srv
	s.mu.Unlock()

	log.Printf("[device-plugin/macvlan] gRPC listening on %s (%d macvlans)",
		s.socket, len(s.cfgs))
	return srv.Serve(listener)
}

// Stop gracefully shuts down the macvlan gRPC server. Safe to call even if
// Start was never called or is still in progress (no-op in those cases).
func (s *DeviceServer) Stop() {
	s.mu.Lock()
	srv := s.srv
	started := s.started
	s.mu.Unlock()
	if !started || srv == nil {
		return
	}
	srv.GracefulStop()
}

// Setup implements device.v1.DeviceService. It reads the caller's PID
// from the connection peer credentials, skips the request when the caller
// is in the host network namespace, and otherwise creates each configured
// macvlan inside the caller's network namespace.
func (s *DeviceServer) Setup(ctx context.Context, _ *devicepb.SetupRequest) (*devicepb.SetupResponse, error) {
	pid, err := utils.PIDFromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("identify caller: %w", err)
	}

	hostNet, err := utils.IsHostNetwork(pid)
	if err != nil {
		return nil, fmt.Errorf("check host network for pid %d: %w", pid, err)
	}
	if hostNet {
		log.Printf("[device-plugin/macvlan] caller pid=%d is in host netns — skipping", pid)
		return &devicepb.SetupResponse{
			HostNetwork: true,
			Skipped:     macvlanNames(s.cfgs),
		}, nil
	}

	if err := netmac.SetupNode(ctx, pid, RunDir, s.cfgs); err != nil {
		log.Printf("[device-plugin/macvlan] setup pid=%d: %v", pid, err)
		return nil, setupError(err)
	}
	return &devicepb.SetupResponse{Created: macvlanNames(s.cfgs)}, nil
}

func setupError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case errors.Is(err, netmac.ErrConfig):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, netmac.ErrConflict):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, netmac.ErrExhausted):
		return status.Error(codes.ResourceExhausted, err.Error())
	default:
		return status.Error(codes.Unavailable, err.Error())
	}
}

// macvlanNames returns the Name field of each config, for the skipped list.
func macvlanNames(cfgs []netmac.MACVLANConfig) []string {
	out := make([]string, 0, len(cfgs))
	for _, c := range cfgs {
		out = append(out, c.Name)
	}
	return out
}
