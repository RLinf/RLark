package main

import (
	"context"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/server"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
	"github.com/rlinf/rlark/apps/rlark/pkg/version"
)

func init() {
	gin.SetMode(gin.ReleaseMode)
}

func main() {
	log.InitLogger(os.Getenv("LOG_LEVEL"), "server")
	shutdownTracer := initTracing("server")
	defer shutdownTracer()

	config := server.DefaultConfig()
	cmd := &cobra.Command{
		Use:     "rlark-server",
		Short:   "Start the server application",
		Version: version.String(),
		RunE: func(cmd *cobra.Command, args []string) error {
			srv := server.NewServer(config)
			return srv.Run(cmd.Context())
		},
	}
	config.SetupFlags(cmd.Flags())

	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}

// initTracing wires the OTel TracerProvider using OTEL_* standard
// environment variables. It is a no-op when OTEL_EXPORTER_OTLP_ENDPOINT is
// unset; the returned shutdown function is safe to call in either case
// (it flushes pending spans and releases the exporter with a bounded timeout).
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
