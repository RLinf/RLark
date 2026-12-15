package main

import (
	"context"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/gateway"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
	"github.com/rlinf/rlark/apps/rlark/pkg/version"
)

func init() {
	gin.SetMode(gin.ReleaseMode)
}

func main() {
	log.InitLogger(os.Getenv("LOG_LEVEL"), "gateway")
	shutdownTracer := initTracing("gateway")
	defer shutdownTracer()

	config := gateway.DefaultConfig()
	cmd := &cobra.Command{
		Use:     "rlark-gateway",
		Short:   "Start the rlark API gateway",
		Version: version.String(),
		RunE: func(cmd *cobra.Command, args []string) error {
			gw := gateway.NewGateway(config)
			return gw.Run(cmd.Context())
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
