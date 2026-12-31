package netmac

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func silentLAN(ctx context.Context, a allocation, used map[string]int) (net.IP, error) {
	return choose(ctx, a.candidates, used, func(_ context.Context, ips []net.IP) (map[string]bool, error) {
		free := map[string]bool{}
		for _, ip := range ips {
			free[ip.String()] = true
		}
		return free, nil
	})
}

func TestLocalAddressesOverrideSilentARP(t *testing.T) {
	c := MACVLANConfig{Name: "mv0", HostNIC: "eno1", IP: "192.168.50.0/24"}
	for _, tc := range []struct {
		name     string
		used     map[string]int
		existing map[string]string
		want     string
	}{
		{"second pod", map[string]int{"192.168.50.100": 1}, nil, "192.168.50.101/24"},
		{"retry after first pod exits", map[string]int{"192.168.50.101": 1}, map[string]string{"mv0": "192.168.50.101/24"}, "192.168.50.101/24"},
		{"reclaim", map[string]int{}, nil, "192.168.50.100/24"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := plan(t.Context(), []MACVLANConfig{c}, nil, tc.used, tc.existing, silentLAN)
			if err != nil || got[0].IP != tc.want || got[0].reuse != (tc.existing != nil) {
				t.Fatalf("plan %v, %v", got, err)
			}
		})
	}
	_, err := plan(t.Context(), []MACVLANConfig{c}, nil, map[string]int{"192.168.50.101": 2}, map[string]string{"mv0": "192.168.50.101/24"}, silentLAN)
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestBoundedPoolReservations(t *testing.T) {
	a := MACVLANConfig{Name: "a", HostNIC: "eno1", IP: "192.168.50.0/24", IPStart: "192.168.50.10", IPEnd: "192.168.50.13", Gateway: "192.168.50.11"}
	b := a
	b.Name = "b"
	fixed := MACVLANConfig{Name: "fixed", HostNIC: "eno1", IP: "192.168.50.10/24"}
	got, err := plan(t.Context(), []MACVLANConfig{a, b, fixed}, nil, map[string]int{}, nil, silentLAN)
	if err != nil || got[0].IP != "192.168.50.12/24" || got[1].IP != "192.168.50.13/24" {
		t.Fatalf("%v %v", got, err)
	}
	_, err = plan(t.Context(), []MACVLANConfig{a, b, fixed}, nil, map[string]int{"192.168.50.12": 1}, nil, silentLAN)
	if !errors.Is(err, ErrExhausted) {
		t.Fatal(err)
	}
	for _, end := range []string{"", "192.168.50.9", "192.168.51.10", "192.168.50.255"} {
		a.IPEnd = end
		_, err = plan(t.Context(), []MACVLANConfig{a}, nil, map[string]int{}, nil, silentLAN)
		if !errors.Is(err, ErrConfig) {
			t.Errorf("end %q: %v", end, err)
		}
	}
}

func TestProbeErrorDoesNotAllocate(t *testing.T) {
	_, subnet, _ := net.ParseCIDR("192.168.50.0/24")
	seq, err := pool(MACVLANConfig{IPStart: "192.168.50.100", IPEnd: "192.168.50.100"}, subnet)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("ARP unavailable")
	ip, err := choose(t.Context(), seq, nil, func(context.Context, []net.IP) (map[string]bool, error) { return nil, failure })
	if ip != nil || !errors.Is(err, failure) {
		t.Fatalf("%v %v", ip, err)
	}
}

func TestNodeLockCancellationAndRelease(t *testing.T) {
	dir := t.TempDir()
	lock, err := lockNode(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err = lockNode(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second writer: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := lockNode(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
