package gateway

import (
	"context"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/httpapi"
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

func TestHTTPServerCancellationIsClean(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := DefaultConfig()
	cfg.Address = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- NewGateway(cfg).runHTTPServer(ctx) }()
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
	if err := NewGateway(cfg).runHTTPServer(context.Background()); err == nil {
		t.Fatal("occupied listener did not fail")
	}
}
