//go:build !linux

package netmac

import (
	"context"
	"errors"
)

// EnrichMACVLANConfig is a no-op on non-Linux platforms where nsenter / the
// host network namespace are unavailable. The config keeps its original
// values; the caller must set HostNIC and IP explicitly.
func EnrichMACVLANConfig(cfg *MACVLANConfig, logPrefix string) {}

func SetupNode(context.Context, int, string, []MACVLANConfig) error {
	return errors.New("macvlan setup requires Linux")
}
