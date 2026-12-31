package httpapi

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	gt "github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/terminalrelay"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const websocketDialTimeout = 15 * time.Second

// The default Gorilla origin check accepts requests without an Origin header
// and otherwise requires Origin.Host to equal Request.Host.
var gwTerminalUpgrader = websocket.Upgrader{Subprotocols: []string{terminalProtocol}}

const terminalProtocol = "rlark.terminal.v1"

// Browser WebSockets cannot set Authorization. Only the Pod terminal accepts
// the tab's bearer token in the protocol offer. Strip it before negotiation.
// An explicit but incomplete offer must never select a shared browser cookie.
func terminalTabToken(c *gin.Context) (token string, explicit bool) {
	if c.FullPath() != "/api/v1/rlinf.io/v1alpha1/pods/:name/terminal" {
		return "", false
	}
	const header = "Sec-WebSocket-Protocol"
	values := c.Request.Header.Values(header)
	if len(values) == 0 {
		return "", c.Query("auth") == "tab"
	}
	protocols := websocket.Subprotocols(c.Request)
	c.Request.Header.Del(header)
	if len(values) != 1 || !websocket.IsWebSocketUpgrade(c.Request) ||
		len(protocols) != 2 || protocols[0] != terminalProtocol || c.GetHeader("Authorization") != "" {
		return "", true
	}
	token, ok := strings.CutPrefix(protocols[1], "rlark.bearer.")
	if !ok || token == "" {
		return "", true
	}
	c.Request.Header.Set(header, terminalProtocol)
	return token, true
}

// Re-read the original tenant without request caches or fallback selection.
func (g *Gateway) checkTerminalAccess(ctx context.Context, subject, id string) error {
	if subject == "" || id == "" {
		return ca.ErrConflict
	}
	if g.usersAuthoritative || g.tenancy == nil {
		var caller *user
		var err error
		if g.usersAuthoritative {
			caller, err = g.authoritativeIdentity(ctx, subject, "user")
		} else {
			caller, err = g.userProvider().GetUser(ctx, subject)
		}
		if err != nil {
			return err
		}
		if caller == nil || caller.MustChangePassword {
			return ca.ErrConflict
		}
		if g.tenancy == nil {
			if !(tenantScope{tenants: caller.TenantIDs}).allows(id) {
				return ca.ErrConflict
			}
			return nil
		}
	} else {
		u, err := g.tenancy.stores.GetUserByID(ctx, subject)
		if err != nil {
			return err
		}
		if u.ID != subject || u.Status != gt.UserStatusActive || u.PlatformRole == gt.PlatformRoleAdmin {
			return ca.ErrConflict
		}
	}
	stores := g.tenancy.stores
	t, err := stores.GetTenant(ctx, id)
	if err != nil {
		return err
	}
	if t.ID != id || t.Status != gt.StatusActive {
		return ca.ErrConflict
	}
	members, err := stores.ListMemberships(ctx, gt.ListMembershipsOptions{SubjectID: subject, TenantID: id})
	if err != nil {
		return err
	}
	m := membershipFor(members, id)
	if m == nil || m.SubjectID != subject || m.Status != gt.MembershipStatusActive || tenantAdmission(&tenantContext{current: t}, m.Roles, gt.CapabilityResourceExecute) != nil {
		return ca.ErrConflict
	}
	return nil
}

func (g *Gateway) handlePodTerminal(c *gin.Context) {
	logger := log.FromContext(c.Request.Context())
	ctx := ca.WithAuditIdentity(c.Request.Context(), c.GetString(authSubjectKey), log.RequestIDFromContext(c.Request.Context()))
	started := time.Now()
	var profile ca.Profile
	var uid, tenantID string
	accepted := false
	defer func() {
		if !accepted && accessResult(c.Writer.Status()) != "denied" {
			g.observeAccess(ctx, "terminal", profile, uid, tenantID, "failed")
		}
	}()

	podCRName := c.Param("name")
	if podCRName == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "pod name is required")
		return
	}

	podList, err := g.kubeClient.RlinfV1alpha1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector: fmt.Sprintf("metadata.name=%s", podCRName),
	})
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("list pods: %v", err))
		return
	}
	scope, scopeOK := g.tenantWriteScope(c, "pods", true)
	if !scopeOK {
		return
	}
	index := -1
	for i := range podList.Items {
		candidate := &podList.Items[i]
		if candidate.Name != podCRName || !scope.allows(tenant.IDOf(candidate)) {
			continue
		}
		if index >= 0 {
			accessError(c, ca.ErrConflict)
			return
		}
		index = i
	}
	if index < 0 {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, fmt.Sprintf("pod %s not found", podCRName))
		return
	}
	pod := podList.Items[index]
	if err := scope.checkObject("pods", &pod); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	uid, tenantID = string(pod.UID), tenant.IDOf(&pod)

	agentID, ok := strings.CutPrefix(pod.Namespace, apis.RLarkAgentNamespacePrefix)
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "pod is not in an agent namespace")
		return
	}

	podNamespace := pod.Spec.PodNamespace
	podName := pod.Spec.PodName
	if podNamespace == "" || podName == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "pod namespace or name is empty")
		return
	}

	container := c.DefaultQuery("container", "main")
	command := c.DefaultQuery("command", "/bin/bash")
	target := targetFor(&pod, container)
	if !validLocation(target) || command == "" || strings.ContainsRune(command, 0) || len(command) > 4096 {
		accessError(c, ca.ErrInvalid)
		return
	}
	routes := podRoutes{}
	pre, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	route, err := g.preparePod(pre, routes, &pod, target)
	if route != nil {
		profile = route.Profile
	}
	if err != nil {
		accessError(c, err)
		return
	}
	if route.Mode == ca.Direct {
		err = route.client.Verify(pre, target)
		if err != nil {
			accessError(c, err)
			return
		}
	}
	stop()

	browserWs, err := gwTerminalUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		logger.Error(err, "failed to upgrade browser WebSocket connection")
		return
	}
	defer func() { _ = browserWs.Close() }()
	if g.accessMetrics != nil {
		gauge := g.accessMetrics.sessions.WithLabelValues(string(route.Mode))
		gauge.Inc()
		defer gauge.Dec()
	}
	opened := func() {
		accepted = true
		g.measureAccess("terminal", profile.Mode, started)
		g.observeAccess(ctx, "terminal", profile, uid, tenantID, "success")
	}
	if route.Mode == ca.Direct {
		opened()
		subject := c.GetString(authSubjectKey)
		route.client.Terminal(ctx, g.accessService.Done(), browserWs, target, command, func(check context.Context) error {
			if err := g.checkTerminalAccess(check, subject, tenantID); err != nil {
				return err
			}
			return g.verifyRoute(check, route, &pod, target)
		})
		return
	}

	if g.config.ServerAddress == "" {
		_ = browserWs.WriteMessage(websocket.TextMessage, []byte("server-address is not configured\r\n"))
		return
	}

	serverBase := strings.TrimSuffix(g.config.ServerAddress, "/")
	serverBase = strings.TrimPrefix(serverBase, "https://")
	serverBase = strings.TrimPrefix(serverBase, "http://")

	query := url.Values{"container": {container}, "command": {command}}
	serverURL := fmt.Sprintf("wss://%s/api/terminal/%s/%s/%s?%s",
		serverBase, agentID, podNamespace, podName, query.Encode())

	tlsConfig := g.serverTransport.TLSClientConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{InsecureSkipVerify: true}
	}

	serverDialer := &websocket.Dialer{
		TLSClientConfig:  tlsConfig,
		HandshakeTimeout: websocketDialTimeout,
	}

	serverWs, _, err := serverDialer.DialContext(ctx, serverURL, nil)
	if err != nil {
		logger.Error(err, "failed to dial server terminal WebSocket")
		_ = browserWs.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, "failed to connect to server: %v\r\n", err))
		return
	}
	defer func() { _ = serverWs.Close() }()
	opened()

	terminalrelay.Relay(browserWs, serverWs)
}
