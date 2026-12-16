package nodeserver

import (
	"time"

	"github.com/spf13/pflag"
)

// Config holds configuration options.
type Config struct {
	UnixSocketAddress string
	DrainTimeout      time.Duration
}

// DefaultConfig returns the default config.
func DefaultConfig() Config {
	return Config{
		UnixSocketAddress: "/var/run/rlark/nodeserver.sock",
		DrainTimeout:      30 * time.Minute,
	}
}

// SetupFlags sets the upFlags.
func (c *Config) SetupFlags(fs *pflag.FlagSet) {
	fs.StringVar(&c.UnixSocketAddress, "nodeserver-unix-socket", c.UnixSocketAddress, "Unix socket address for node server")
	fs.DurationVar(&c.DrainTimeout, "nodeserver-drain-timeout", c.DrainTimeout, "Maximum time to drain active node server connections during shutdown")
}
