package netmac

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net"
	"net/netip"
)

// Generate explicit ranges lazily, even for wide subnets.
func pool(c MACVLANConfig, subnet *net.IPNet) (iter.Seq[net.IP], error) {
	if c.IPStart == "" && c.IPEnd == "" {
		return func(yield func(net.IP) bool) {
			for _, ip := range candidateIPs(subnet, nil, 100) {
				if !yield(ip) {
					return
				}
			}
		}, nil
	}
	lo, _ := netip.ParseAddr(c.IPStart)
	hi, _ := netip.ParseAddr(c.IPEnd)
	for _, a := range []netip.Addr{lo, hi} {
		ip := net.IP(a.AsSlice())
		if !a.Is4() || !subnet.Contains(ip) || isNetworkAddress(ip, subnet) || isBroadcast(ip, subnet) || hi.Less(lo) {
			return nil, fmt.Errorf("%w: %s requires ordered ip_start and ip_end within %s", ErrConfig, c.Name, subnet)
		}
	}
	return func(yield func(net.IP) bool) {
		for a := lo; ; a = a.Next() {
			if !yield(net.IP(a.AsSlice())) || a == hi {
				return
			}
		}
	}, nil
}

type batchProbe func(context.Context, []net.IP) (map[string]bool, error)

func choose(ctx context.Context, seq iter.Seq[net.IP], used map[string]int, probe batchProbe) (net.IP, error) {
	batch := make([]net.IP, 0, arpProbeBatch)
	check := func() (net.IP, error) {
		if len(batch) > 0 {
			free, err := probe(ctx, batch)
			if err != nil {
				return nil, err
			}
			for _, ip := range batch {
				if free[ip.String()] {
					return ip, nil
				}
			}
		}
		return nil, ErrExhausted
	}
	for ip := range seq {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if used[ip.String()] != 0 {
			continue
		}
		batch = append(batch, ip)
		if len(batch) == arpProbeBatch {
			ip, err := check()
			if !errors.Is(err, ErrExhausted) {
				return ip, err
			}
			batch = batch[:0]
		}
	}
	return check()
}

type allocation struct {
	MACVLANConfig
	candidates iter.Seq[net.IP]
	source     net.IP
	reuse      bool
}

// Observe once under the node lock. Reserve fixed addresses before selecting
// automatic ones, regardless of their ordering in the configuration.
func plan(ctx context.Context, cfgs []MACVLANConfig, nics []hostNIC, used map[string]int, existing map[string]string, pick func(context.Context, allocation, map[string]int) (net.IP, error)) ([]allocation, error) {
	result := make([]allocation, len(cfgs))
	names := map[string]bool{}
	for _, c := range cfgs {
		if c.Gateway != "" {
			gw, err := netip.ParseAddr(c.Gateway)
			if err != nil || !gw.Is4() {
				return nil, fmt.Errorf("%w: gateway %q", ErrConfig, c.Gateway)
			}
			used[gw.String()]++
		}
	}
	for i, c := range cfgs {
		ip, subnet, err := parseIPNet(c.IP)
		if err != nil || len(subnet.Mask) != 4 || isBroadcast(ip, subnet) || c.Name == "" || names[c.Name] {
			return nil, fmt.Errorf("%w: interface %q ip %q", ErrConfig, c.Name, c.IP)
		}
		names[c.Name] = true
		if c.HostNIC == "" {
			c.HostNIC, _, _ = findNICForSubnet(nics, ip)
		}
		if c.HostNIC == "" {
			return nil, fmt.Errorf("no host NIC for %s", c.IP)
		}
		a := allocation{MACVLANConfig: c}
		prefix, _ := subnet.Mask.Size()
		auto := isNetworkAddress(ip, subnet)
		if auto {
			a.candidates, err = pool(c, subnet)
			if err != nil {
				return nil, err
			}
			a.source, _ = ipv4OnNIC(nics, c.HostNIC)
		} else if c.IPStart != "" || c.IPEnd != "" {
			return nil, fmt.Errorf("%w: fixed IP with range on %s", ErrConfig, c.Name)
		}
		if current, ok := existing[c.Name]; ok {
			addr, e := netip.ParsePrefix(current)
			if e != nil || addr.Bits() != prefix || !subnet.Contains(addr.Addr().AsSlice()) || used[addr.Addr().String()] != 1 || (!auto && !ip.Equal(addr.Addr().AsSlice())) || (c.IPStart != "" && (addr.Addr().Less(netip.MustParseAddr(c.IPStart)) || netip.MustParseAddr(c.IPEnd).Less(addr.Addr()))) {
				return nil, fmt.Errorf("%w: existing %s has %s", ErrConflict, c.Name, current)
			}
			a.IP = current
			a.reuse = true
		} else if !auto {
			if used[ip.String()] != 0 {
				return nil, fmt.Errorf("%w: %s already occupied", ErrConflict, ip)
			}
			used[ip.String()]++
			a.IP = fmt.Sprintf("%s/%d", ip, prefix)
		}
		result[i] = a
	}
	for i, a := range result {
		if a.reuse || a.candidates == nil {
			continue
		}
		ip, err := pick(ctx, a, used)
		if err != nil {
			return nil, fmt.Errorf("allocate %s: %w", a.Name, err)
		}
		_, subnet, _ := parseIPNet(a.IP)
		prefix, _ := subnet.Mask.Size()
		result[i].IP = fmt.Sprintf("%s/%d", ip, prefix)
		used[ip.String()]++
	}
	return result, nil
}

func activePick(ctx context.Context, a allocation, used map[string]int) (net.IP, error) {
	p, err := newARPProbe(a.HostNIC, a.source)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	return choose(ctx, a.candidates, used, p.probeBatchFree)
}
