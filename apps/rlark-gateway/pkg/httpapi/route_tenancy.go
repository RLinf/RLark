package httpapi

import (
	"fmt"
	"net/http"
	"path"

	"github.com/gin-gonic/gin"
)

// RouteTenancy describes the ownership boundary that a registered route serves.
// Scoped routes can use per-object checks or handler-specific admission.
type RouteTenancy string

const (
	TenancyScoped   RouteTenancy = "scoped"
	TenancyPlatform RouteTenancy = "platform"
	TenancyNeutral  RouteTenancy = "neutral"
)

func (g *Gateway) route(group *gin.RouterGroup, scope RouteTenancy, method, relativePath string, handlers ...gin.HandlerFunc) {
	if method == "*" {
		for _, verb := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodHead, http.MethodOptions, http.MethodDelete, http.MethodConnect, http.MethodTrace} {
			g.route(group, scope, verb, relativePath, handlers...)
		}
		return
	}
	g.routeScopes[method+" "+path.Join(group.BasePath(), relativePath)] = scope
	group.Handle(method, relativePath, handlers...)
}

// RegisterNeutralRoute declares an operational route served outside the business API.
func (g *Gateway) RegisterNeutralRoute(engine *gin.Engine, method, relativePath string, handlers ...gin.HandlerFunc) {
	g.route(&engine.RouterGroup, TenancyNeutral, method, relativePath, handlers...)
}

// ValidateRoutes checks the completed router before the listener starts.
func (g *Gateway) ValidateRoutes(engine *gin.Engine) error {
	if g.tenancy == nil {
		return fmt.Errorf("Gateway requires a tenant store; configure --application-db-config")
	}
	if g.config.StorageURLTTLSeconds < 1 || g.config.StorageURLTTLSeconds > 300 {
		return fmt.Errorf("storage URL lifetime must be between 1 and 300 seconds")
	}
	for _, route := range engine.Routes() {
		switch g.routeScopes[route.Method+" "+route.Path] {
		case TenancyScoped, TenancyPlatform, TenancyNeutral:
		default:
			return fmt.Errorf("route %s %s has no tenancy declaration", route.Method, route.Path)
		}
	}
	return nil
}
