package httpapi

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// declarationScope is the selected tenant, including for administrators. Only
// an administrator without a selection gets the cross-tenant read view.
func (g *Gateway) declarationScope(c *gin.Context) (tenantScope, bool) {
	if g.tenancy == nil {
		return tenantScope{tenants: []string{tenant.DefaultID}}, true
	}
	tc, apiErr := g.resolveTenantContext(c)
	if apiErr != nil {
		apiErr.respond(c)
		return tenantScope{}, false
	}
	if tc.current == nil {
		if tc.isAdmin {
			return tenantScope{admin: true}, true
		}
		tenantUnavailableError("tenant_unavailable").respond(c)
		return tenantScope{}, false
	}
	return tenantScope{tenants: []string{tc.current.ID}}, true
}

// listDeclarationSecrets pushes the owner selector into Kubernetes where possible.
// The default tenant also owns legacy declarations with an absent or empty label.
func (g *Gateway) listDeclarationSecrets(ctx context.Context, marker string, scope tenantScope) ([]corev1.Secret, error) {
	match := labels.Set{marker: "true"}
	if !scope.admin && len(scope.tenants) == 1 && scope.tenants[0] != tenant.DefaultID {
		match[tenant.IDLabel] = scope.tenants[0]
	}
	list, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).List(ctx, metav1.ListOptions{LabelSelector: match.AsSelector().String()})
	if err != nil {
		return nil, err
	}
	visible := make([]corev1.Secret, 0, len(list.Items))
	for i := range list.Items {
		if scope.allows(tenant.IDOf(&list.Items[i])) {
			visible = append(visible, list.Items[i])
		}
	}
	return visible, nil
}

func declarationDeleteOptions(s *corev1.Secret) metav1.DeleteOptions {
	return metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &s.UID, ResourceVersion: &s.ResourceVersion}}
}

// registryAccess preserves the operator path on single-tenant installations.
// Tenant self-service writes additionally pass the route's resource.write guard.
func (g *Gateway) registryAccess(c *gin.Context) {
	if g.tenancy == nil {
		requireAdmin()(c)
		return
	}
	if c.Request.Method != http.MethodGet && (c.GetString(authRoleKey) == roleAdmin || !g.config.RegistrySelfService) {
		respondError(c, http.StatusForbidden, CodeForbidden, "registry credentials can only be maintained by tenant members when registry self-service is enabled")
		return
	}
	c.Next()
}
