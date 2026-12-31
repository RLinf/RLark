package netmac

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// Each request opens its own description of the same node-local lock file.
func lockNode(ctx context.Context, dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "macvlan.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for ctx.Err() == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	_ = f.Close()
	return nil, ctx.Err()
}

type nsID struct{ dev, ino uint64 }

func scan(ctx context.Context, target netns.NsHandle) (map[string]int, error) {
	seen := map[nsID]bool{}
	used := map[string]int{}
	observe := func(ns netns.NsHandle) error {
		var stat unix.Stat_t
		if err := unix.Fstat(int(ns), &stat); err != nil {
			return err
		}
		key := nsID{uint64(stat.Dev), stat.Ino}
		if seen[key] {
			return nil
		}
		h, err := netlink.NewHandleAt(ns, unix.NETLINK_ROUTE)
		if err != nil {
			return err
		}
		defer h.Close()
		addrs, err := h.AddrList(nil, netlink.FAMILY_V4)
		if err != nil {
			return err
		}
		for _, addr := range addrs {
			used[addr.IP.String()]++
		}
		seen[key] = true
		return nil
	}
	if err := observe(target); err != nil {
		return nil, err
	}
	const mounts = "/proc/1/root/run/netns"
	for _, dir := range []string{"/proc", mounts} {
		entries, err := os.ReadDir(dir)
		if dir == mounts && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			path := filepath.Join(dir, e.Name())
			if dir == "/proc" {
				if _, err := strconv.Atoi(e.Name()); err != nil {
					continue
				}
				path += "/ns/net"
			}
			ns, err := netns.GetFromPath(path)
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
				continue
			} // process exited or mount disappeared
			if err != nil {
				return nil, err
			}
			err = observe(ns)
			_ = ns.Close()
			if err != nil {
				return nil, fmt.Errorf("inspect %s: %w", path, err)
			}
		}
	}
	return used, nil
}

// SetupNode pins the target before waiting and holds the node lock through
// read-back and rollback. No PID lookup is needed during mutation.
func SetupNode(ctx context.Context, pid int, dir string, cfgs []MACVLANConfig) (err error) {
	ns, err := netns.GetFromPid(pid)
	if err != nil {
		return err
	}
	defer func() { _ = ns.Close() }()
	hostNS, err := netns.GetFromPid(1)
	if err != nil {
		return err
	}
	defer func() { _ = hostNS.Close() }()
	if ns.Equal(hostNS) {
		return fmt.Errorf("%w: target changed to host network", ErrConflict)
	}
	lock, err := lockNode(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	used, err := scan(ctx, ns)
	if err != nil {
		return fmt.Errorf("scan node: %w", err)
	}
	host, err := netlink.NewHandleAt(hostNS, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer host.Close()
	target, err := netlink.NewHandleAt(ns, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer target.Close()
	nics, err := queryHostNICs()
	if err != nil {
		return err
	}
	existing := map[string]string{}
	for _, c := range cfgs {
		link, e := target.LinkByName(c.Name)
		if errors.As(e, new(netlink.LinkNotFoundError)) {
			continue
		}
		if e != nil {
			return e
		}
		addrs, e := target.AddrList(link, netlink.FAMILY_V4)
		if e != nil {
			return e
		}
		mv, ok := link.(*netlink.Macvlan)
		if !ok || mv.Mode != netlink.MACVLAN_MODE_BRIDGE || len(addrs) != 1 || mv.Flags&net.FlagUp == 0 {
			return fmt.Errorf("%w: unexpected interface %s", ErrConflict, c.Name)
		}
		existing[c.Name] = addrs[0].IPNet.String()
	}
	actions, err := plan(ctx, cfgs, nics, used, existing, activePick)
	if err != nil {
		return err
	}
	for _, a := range actions {
		if err := ctx.Err(); err != nil {
			return err
		}
		parent, e := host.LinkByName(a.HostNIC)
		if e != nil {
			return e
		}
		index := parent.Attrs().Index
		if a.reuse {
			link, e := target.LinkByName(a.Name)
			if e != nil {
				return e
			}
			if link.Attrs().ParentIndex != index {
				return fmt.Errorf("%w: parent mismatch on %s", ErrConflict, a.Name)
			}
			continue // read-only: never modify or remove an existing interface
		}
		mv := &netlink.Macvlan{LinkAttrs: netlink.LinkAttrs{Name: a.Name, ParentIndex: index}, Mode: netlink.MACVLAN_MODE_BRIDGE}
		if e = host.LinkAdd(mv); e != nil {
			return fmt.Errorf("add %s: %w", a.Name, e)
		}
		owner := host
		defer func() {
			if err != nil {
				link, e := owner.LinkByName(a.Name)
				if e == nil && link.Type() == "macvlan" && link.Attrs().HardwareAddr.String() == mv.HardwareAddr.String() {
					e = owner.LinkDel(link)
				}
				if e != nil {
					err = errors.Join(err, fmt.Errorf("rollback %s: %w", a.Name, e))
				}
			}
		}()
		link, e := host.LinkByName(a.Name)
		if e != nil {
			return e
		}
		mv.HardwareAddr = link.Attrs().HardwareAddr
		if e = host.LinkSetNsFd(link, int(ns)); e != nil {
			return e
		}
		owner = target
		if e = NewMACVLAN(a.MACVLANConfig).configureLink(target); e != nil {
			return e
		}
		link, e = target.LinkByName(a.Name)
		if e != nil {
			return e
		}
		addrs, e := target.AddrList(link, netlink.FAMILY_V4)
		if e != nil {
			return e
		}
		if len(addrs) != 1 || addrs[0].IPNet.String() != a.IP || link.Attrs().Flags&net.FlagUp == 0 {
			return fmt.Errorf("verify %s: expected %s", a.Name, a.IP)
		}
	}
	return ctx.Err()
}
