package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/network/sidecar"
	"github.com/rlinf/rlark/apps/rlark/pkg/version"
)

func main() {
	log.InitLogger(os.Getenv("LOG_LEVEL"), "network-sidecar")
	config := sidecar.DefaultConfig()
	cmd := &cobra.Command{
		Use:     "rlark-network-sidecar",
		Short:   "Start the sidecar proxy for pod traffic interception",
		Version: version.String(),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			err := sidecar.NewSidecar(config).Run(ctx)
			if ctx.Err() != nil {
				return nil
			}
			return err
		},
	}
	config.SetupFlags(cmd.Flags())

	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
