package main

import (
	"context"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
	"github.com/rlinf/rlark/apps/rlark/pkg/version"
)

func main() {
	log.InitLogger(os.Getenv("LOG_LEVEL"), "controller-manager")
	shutdownTracer := initTracing("controller-manager")
	defer shutdownTracer()

	config := controllermanager.DefaultConfig()
	cmd := &cobra.Command{
		Use:     "rlark-controller-manager",
		Short:   "Start the rlark controller manager",
		Version: version.String(),
		RunE: func(cmd *cobra.Command, args []string) error {
			cm, err := controllermanager.New(config)
			if err != nil {
				return err
			}
			return cm.Start(cmd.Context())
		},
	}
	config.SetupFlags(cmd.Flags())

	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}

// initTracing wires the OTel TracerProvider using OTEL_* standard
// environment variables. It is a no-op when OTEL_EXPORTER_OTLP_ENDPOINT is
// unset; the returned shutdown function is safe to call in either case.
func initTracing(serviceName string) func() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err := telemetry.Init(ctx, serviceName)
	if err != nil {
		log.GetLogger().Error(err, "failed to initialize OpenTelemetry tracer; tracing disabled")
		return func() {}
	}
	return func() {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer flushCancel()
		if err := shutdown(flushCtx); err != nil {
			log.GetLogger().Error(err, "failed to flush OpenTelemetry spans on shutdown")
		}
	}
}
