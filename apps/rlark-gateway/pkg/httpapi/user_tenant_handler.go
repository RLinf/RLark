package httpapi

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
)

type user = access.User
type userProvider = access.UserProvider

type secretUserProvider struct {
	client    kubernetes.Interface
	namespace string
}

func (p secretUserProvider) List(ctx context.Context) ([]user, error) {
	return access.NewSecretUserProvider(p.client, p.namespace).List(ctx)
}

func (p secretUserProvider) Get(ctx context.Context, id string) (*user, error) {
	return access.NewSecretUserProvider(p.client, p.namespace).Get(ctx, id)
}

func (p secretUserProvider) Authenticate(ctx context.Context, username, password string) (*user, error) {
	return access.NewSecretUserProvider(p.client, p.namespace).Authenticate(ctx, username, password)
}

func (g *Gateway) handleListUsers(c *gin.Context) {
	users, err := g.userProvider().List(c.Request.Context())
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to read users")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": users})
}

func (g *Gateway) handleGetUser(c *gin.Context) {
	subject := c.GetString(authSubjectKey)
	// "/me" is served by a static route registered next to "/:id", so the path
	// parameter is empty on that route rather than holding the literal "me".
	// Both forms resolve to the authenticated caller.
	requested := c.Param("id")
	if requested == "" || requested == "me" {
		requested = subject
	}
	if c.GetString(authRoleKey) != roleAdmin && requested != subject {
		respondError(c, http.StatusForbidden, CodeForbidden, "access to another user is forbidden")
		return
	}
	result, err := g.userProvider().Get(c.Request.Context(), requested)
	if err != nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (g *Gateway) userProvider() userProvider {
	if g.users != nil {
		return g.users
	}
	return secretUserProvider{client: g.rawClient, namespace: g.managementNamespace()}
}

func (g *Gateway) handleListTenants(c *gin.Context) {
	items, err := g.tenants.List(c.Request.Context())
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to read tenants")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (g *Gateway) handleGetTenant(c *gin.Context) {
	result, err := g.tenants.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "tenant not found")
		return
	}
	c.JSON(http.StatusOK, result)
}
