package gateway

import (
	"context"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/httpapi"
	"github.com/spf13/pflag"
)

func TestApplicationRoutesMatchHTTPAdapter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	appRoutes := gin.New()
	adapterRoutes := gin.New()
	config := DefaultConfig()
	NewGateway(config).RegisterRoutes(appRoutes)
	httpapi.NewGateway(config).RegisterRoutes(adapterRoutes)
	paths := func(router *gin.Engine) map[string]struct{} {
		result := make(map[string]struct{})
		for _, route := range router.Routes() {
			result[route.Method+" "+route.Path] = struct{}{}
		}
		return result
	}
	if !reflect.DeepEqual(paths(appRoutes), paths(adapterRoutes)) {
		t.Fatal("application route delegation differs from HTTP adapter")
	}
}

type serverTestStores struct{ httpapi.TenancyStores }

func newServerTestGateway(cfg Config) *Gateway {
	g := NewGateway(cfg)
	g.SetTenancy(serverTestStores{})
	return g
}

func TestHTTPServerCancellationIsClean(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := DefaultConfig()
	cfg.Address = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- newServerTestGateway(cfg).runHTTPServer(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("normal shutdown returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP shutdown worker did not finish")
	}
}

func TestHTTPServerListenerFailureReturns(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := DefaultConfig()
	cfg.Address = l.Addr().String()
	if err := newServerTestGateway(cfg).runHTTPServer(context.Background()); err == nil {
		t.Fatal("occupied listener did not fail")
	}
}

func TestNodeReaderRequiresApplicationDatabase(t *testing.T) {
	t.Setenv("RLARK_NODE_ALLOCATION_READER", "reader")
	cfg := DefaultConfig()
	if cfg.NodeAllocationReader != "reader" {
		t.Fatal("missing allocation reader")
	}
	if err := NewGateway(cfg).Run(t.Context()); err == nil || !strings.Contains(err.Error(), "requires --application-db-config") {
		t.Fatalf("expected application database prerequisite, got %v", err)
	}
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	cfg.SetupFlags(fs)
	if err := fs.Parse([]string{"--node-allocation-reader=custom_reader"}); err != nil || cfg.NodeAllocationReader != "custom_reader" {
		t.Fatalf("explicit reader did not override environment: %v", err)
	}
}
