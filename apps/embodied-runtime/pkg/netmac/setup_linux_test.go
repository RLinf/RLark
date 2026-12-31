package netmac

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"

	"github.com/vishvananda/netlink"
)

// Run the test binary under unshare -Urnmpf --mount-proc so PID 1 and all
// network changes are private to this test.
func TestIsolatedNode(t *testing.T) {
	if os.Getpid() != 1 || os.Getenv("TEST_NETMAC_ISOLATED") != "1" {
		t.Skip("requires isolated host and PID namespace")
	}
	nic := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "testnic"}}
	if err := netlink.LinkAdd(nic); err != nil {
		t.Fatal(err)
	}
	if err := netlink.LinkSetUp(nic); err != nil {
		t.Fatal(err)
	}
	addr, err := netlink.ParseAddr("192.168.50.10/24")
	if err != nil {
		t.Fatal(err)
	}
	if err := netlink.AddrAdd(nic, addr); err != nil {
		t.Fatal(err)
	}
	processes := map[int]*exec.Cmd{}
	pod := func() int {
		cmd := exec.Command("sleep", "60")
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		processes[cmd.Process.Pid] = cmd
		return cmd.Process.Pid
	}
	dir := t.TempDir()
	a, b := pod(), pod()
	cfg := MACVLANConfig{Name: "mv0", HostNIC: "testnic", IP: "192.168.50.0/24"}
	for _, pid := range []int{a, b, b} {
		if err := SetupNode(t.Context(), pid, dir, []MACVLANConfig{cfg}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(pid int, want string) {
		h, closeHandle, err := newNetlinkHandle(pid)
		if err != nil {
			t.Fatal(err)
		}
		defer closeHandle()
		link, err := h.LinkByName(cfg.Name)
		if err != nil {
			t.Fatal(err)
		}
		addrs, err := h.AddrList(link, netlink.FAMILY_V4)
		if err != nil || len(addrs) != 1 || addrs[0].IP.String() != want {
			t.Fatalf("pod %d: got %v, %v, want %s", pid, addrs, err, want)
		}
		if _, err := h.LinkByName("temp0"); err == nil {
			t.Fatal("partial setup not rolled back")
		}
	}
	tmp := MACVLANConfig{Name: "temp0", HostNIC: "testnic", IP: "192.168.50.123/24"}
	bad := MACVLANConfig{Name: "bad0", HostNIC: "absent", IP: "192.168.50.124/24"}
	if err := SetupNode(t.Context(), b, dir, []MACVLANConfig{cfg, tmp, bad}); err == nil {
		t.Fatal("expected error from missing NIC")
	}
	check(a, "192.168.50.100")
	check(b, "192.168.50.101")
	bounded := cfg
	bounded.IPStart, bounded.IPEnd = "192.168.50.100", "192.168.50.103"
	setup := func(pid int) error { return SetupNode(t.Context(), pid, dir, []MACVLANConfig{bounded}) }
	pids := []int{pod(), pod()}
	results := make(chan error, len(pids))
	for _, pid := range pids {
		go func() { results <- setup(pid) }()
	}
	for range pids {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var ips []string
	for _, pid := range pids {
		h, release, err := newNetlinkHandle(pid)
		if err != nil {
			t.Fatal(err)
		}
		addrs, err := h.AddrList(nil, netlink.FAMILY_V4)
		release()
		if err != nil || len(addrs) != 1 {
			t.Fatalf("unexpected addresses: %v, %v", addrs, err)
		}
		ips = append(ips, addrs[0].IP.String())
	}
	slices.Sort(ips)
	if !slices.Equal(ips, []string{"192.168.50.102", "192.168.50.103"}) {
		t.Fatalf("concurrent allocation: %v", ips)
	}
	next := pod()
	if err := setup(next); !errors.Is(err, ErrExhausted) {
		t.Fatalf("pool exhaustion: %v", err)
	}
	if err := processes[a].Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = processes[a].Wait()
	if err := setup(next); err != nil {
		t.Fatal(err)
	}
	check(next, "192.168.50.100")
	check(b, "192.168.50.101")
}
