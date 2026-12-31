package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/terminalrelay"
)

// Browser traffic is same-origin, while the Gateway-to-Server connection does
// not send an Origin header. Gorilla's default origin check supports both.
var wsTerminalUpgrader = websocket.Upgrader{}

func (s *Server) handleTerminalProxy(c *gin.Context) {
	logger := log.FromContext(c.Request.Context())

	target := c.Param("target") // agentID
	certMeta := GetCertMetaFromContext(c)
	if !auth.PermissionChecker.HasAgentProxyPermission(certMeta, target) {
		c.JSON(http.StatusForbidden, gin.H{"error": "client certificate does not have proxy permission for the target"})
		return
	}

	namespace := c.Param("namespace")
	podName := c.Param("pod")
	container := c.DefaultQuery("container", "main")
	command := c.DefaultQuery("command", "/bin/bash")

	if apis.ValidateAgentID(target) != nil || namespace == "" || podName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid cluster agent ID, namespace and pod are required"})
		return
	}

	browserWs, err := wsTerminalUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		logger.Error(err, "failed to upgrade browser WebSocket connection")
		return
	}
	defer func() { _ = browserWs.Close() }()

	agentDialer, err := s.waitForClusterAgent(c.Request.Context(), target)
	if err != nil {
		logger.Error(err, "cluster agent session unavailable for WebTerminal", "agentID", target)
		_ = browserWs.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(
			websocket.CloseTryAgainLater, "cluster agent disconnected; reconnect to WebTerminal"), time.Now().Add(time.Second))
		return
	}
	agentWsDialer := &websocket.Dialer{
		NetDialContext: agentDialer,
	}

	agentURL := fmt.Sprintf("ws://0.0.0.0:1/api/terminal/%s/%s?container=%s&command=%s",
		namespace, podName, container, command)

	agentWs, _, err := agentWsDialer.DialContext(c.Request.Context(), agentURL, nil)
	if err != nil {
		logger.Error(err, "failed to dial agent terminal WebSocket")
		_ = browserWs.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, "failed to connect to agent: %v\r\n", err))
		return
	}
	defer func() { _ = agentWs.Close() }()

	terminalrelay.Relay(browserWs, agentWs)
}
