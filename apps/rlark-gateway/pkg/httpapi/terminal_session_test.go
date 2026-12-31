package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestTerminalTabSession(t *testing.T) {
	const scope = "te-aaaaaaaaaaaaaaaa"
	const path = "/api/v1/rlinf.io/v1alpha1/pods/worker/terminal"
	f := newFakeTenancyStores()
	seedTenant(f, scope, tenant.StatusActive, time.Now())
	seedMembership(f, "u-member", scope, tenant.RoleMember)
	g := newTenancyGateway(f)
	g.config.TenantMVP = true
	g.usersAuthoritative = true
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	issue := func(id, name, role, tenantID string, restricted bool) string {
		token, _, err := access.IssueSessionToken(g.jwtSigningKey, time.Minute, id, name, role, restricted, tenantID)
		require.NoError(t, err)
		return token
	}
	member := issue("u-member", "u-member", "user", scope, false)
	admin := issue("u-root", "root", "admin", "", false)
	restricted := issue("u-member", "u-member", "user", scope, true)
	r := gin.New()
	r.Use(g.requireJWT(), restrictMustChangePassword())
	r.GET("/profile", func(c *gin.Context) { c.String(200, c.GetString(authSubjectKey)) })
	r.GET("/api/v1/rlinf.io/v1alpha1/pods/:name/terminal", g.tenantGuard(tenant.CapabilityResourceRead), g.tenantGuard(tenant.CapabilityResourceExecute), func(c *gin.Context) {
		if strings.Contains(c.GetHeader("Sec-WebSocket-Protocol"), "rlark.bearer.") {
			c.AbortWithStatus(500)
			return
		}
		conn, err := gwTerminalUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(c.GetString(authSubjectKey)))
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	protocols := func(token string) []string { return []string{"rlark.terminal.v1", "rlark.bearer." + token} }
	for _, tc := range []struct {
		name, cookie, auth, query string
		protocols                 []string
		want                      int
	}{
		{"member tab with admin cookie", admin, "", "?auth=tab&tenant=" + scope, protocols(member), 101},
		{"admin tab with member cookie", member, "", "?auth=tab", protocols(admin), 403},
		{"empty bearer", member, "", "?auth=tab", protocols(""), 401},
		{"wrong credential prefix", member, "", "?auth=tab", []string{"rlark.terminal.v1", "other"}, 401},
		{"invalid token with member cookie", member, "", "?auth=tab", protocols("bad"), 401},
		{"stripped header", member, "", "?auth=tab", nil, 401},
		{"missing token", member, "", "", []string{"rlark.terminal.v1"}, 401},
		{"duplicate token", member, "", "", append(protocols(member), "rlark.bearer."+admin), 401},
		{"conflicting credentials", member, "Bearer " + member, "", protocols(admin), 401},
		{"wrong tenant", member, "", "?auth=tab&tenant=te-bbbbbbbbbbbbbbbb", protocols(member), 404},
		{"password change required", member, "", "?auth=tab", protocols(restricted), 403},
		{"legacy cookie", member, "", "", nil, 101},
		{"legacy bearer", admin, "Bearer " + member, "", nil, 101},
		{"reconnect without cookie", "", "", "?auth=tab", protocols(member), 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			if tc.cookie != "" {
				h.Set("Cookie", "rlark_access_token="+tc.cookie)
			}
			if tc.auth != "" {
				h.Set("Authorization", tc.auth)
			}
			d := websocket.Dialer{Subprotocols: tc.protocols, HandshakeTimeout: 3 * time.Second}
			conn, res, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path+tc.query, h)
			if conn != nil {
				defer func() { _ = conn.Close() }()
			}
			require.NotNil(t, res)
			defer func() { _ = res.Body.Close() }()
			require.Equal(t, tc.want, res.StatusCode)
			if tc.want != 101 {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if len(tc.protocols) > 0 {
				require.Equal(t, "rlark.terminal.v1", conn.Subprotocol())
			} else {
				require.Empty(t, conn.Subprotocol())
			}
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
			_, actor, err := conn.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "u-member", string(actor))
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/profile", nil)
	req.Header.Set("Sec-WebSocket-Protocol", strings.Join(protocols(member), ", "))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 401, w.Code)
}
