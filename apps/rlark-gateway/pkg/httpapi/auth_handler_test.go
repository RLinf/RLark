package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestLoginIssuesJWTAndProtectedRoutesValidateIt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := []byte("01234567890123456789012345678901")
	g := &Gateway{
		config: Config{
			KubeClientConfig: configs.KubernetesClientConfig{Namespace: "test"},
			JWTTokenTTL:      time.Hour,
		},
		rawClient: fake.NewSimpleClientset(&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: common.UIAuthSecretName, Namespace: "test"},
			Data: map[string][]byte{
				common.UIAuthAdminPasswordKey: []byte("admin-password"),
				common.UIAuthUserPasswordKey:  []byte("user-password"),
				common.UIAuthJWTSigningKey:    key,
			},
		}),
		jwtSigningKey: key,
	}

	router := gin.New()
	router.POST("/api/v1/auth/login", g.handleLogin)
	router.GET("/api/v1/protected", g.requireJWT(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"subject":  c.GetString(authSubjectKey),
			"username": c.GetString(authUsernameKey),
			"role":     c.GetString(authRoleKey),
		})
	})

	login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"user","password":"user-password"}`))
	login.Header.Set("Content-Type", "application/json")
	loginResponse := httptest.NewRecorder()
	router.ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", loginResponse.Code, loginResponse.Body.String())
	}
	var body struct {
		Token string `json:"token"`
		Role  string `json:"role"`
	}
	if err := json.Unmarshal(loginResponse.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Token == "" || body.Role != "user" {
		t.Fatalf("unexpected login response: %#v", body)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	request.Header.Set("Authorization", "Bearer "+body.Token)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"username":"user"`) {
		t.Fatalf("protected status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestJWTMiddlewareRejectsMissingExpiredAndWrongAlgorithmTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := []byte("01234567890123456789012345678901")
	g := &Gateway{jwtSigningKey: key}
	router := gin.New()
	router.GET("/protected", g.requireJWT(), func(c *gin.Context) { c.Status(http.StatusOK) })

	expiredClaims := authClaims{
		Role: "user",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: "rlark-gateway", Subject: "user", ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
		},
	}
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expiredClaims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	none := jwt.NewWithClaims(jwt.SigningMethodNone, expiredClaims)
	unsigned, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}

	for name, authorization := range map[string]string{
		"missing":          "",
		"malformed header": "Token abc",
		"expired":          "Bearer " + expired,
		"wrong algorithm":  "Bearer " + unsigned,
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/protected", nil)
			request.Header.Set("Authorization", authorization)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", response.Code)
			}
		})
	}
}

func TestAdminMiddlewareEnforcesRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := []byte("01234567890123456789012345678901")
	g := &Gateway{config: Config{JWTTokenTTL: time.Hour}, jwtSigningKey: key}
	router := gin.New()
	router.GET("/admin", g.requireJWT(), requireAdmin(), func(c *gin.Context) { c.Status(http.StatusOK) })

	for role, want := range map[string]int{"user": http.StatusForbidden, "admin": http.StatusOK} {
		t.Run(role, func(t *testing.T) {
			token, _, err := g.issueJWT(role, role, role)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/admin", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != want {
				t.Fatalf("status = %d, want %d", response.Code, want)
			}
		})
	}
}

func TestRegisteredRoutePermissions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := []byte("01234567890123456789012345678901")
	g := &Gateway{config: Config{JWTTokenTTL: time.Hour}, jwtSigningKey: key, rawClient: fake.NewSimpleClientset()}
	g.users = stubUserProvider{caller: &user{ID: "u-user", Username: "user", Role: "user", TenantIDs: []string{"default"}}}
	router := gin.New()
	g.RegisterRoutes(router)
	userToken, _, err := g.issueJWT("u-user", "user", "user")
	if err != nil {
		t.Fatal(err)
	}
	adminToken, _, err := g.issueJWT("u-admin", "admin", "admin")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		method string
		path   string
		user   int
		admin  int
	}{
		{name: "shared system config read", method: http.MethodGet, path: "/api/v1/system-config", user: http.StatusOK, admin: http.StatusOK},
		{name: "admin system config write", method: http.MethodPut, path: "/api/v1/system-config", user: http.StatusForbidden, admin: http.StatusBadRequest},
		{name: "admin annotations relay", method: http.MethodPatch, path: "/api/v1/rlinf.io/v1alpha1/nodes/node/patch-annotations?namespace=scope", user: http.StatusForbidden, admin: http.StatusNotFound},
		{name: "shared ssh keys", method: http.MethodGet, path: "/api/v1/ssh-user-keys", user: http.StatusOK, admin: http.StatusOK},
		{name: "shared storage provider catalog", method: http.MethodGet, path: "/api/v1/storage/storageclass/provider", user: http.StatusOK, admin: http.StatusOK},
		{name: "shared storage class create", method: http.MethodPost, path: "/api/v1/storage/storageclass", user: http.StatusBadRequest, admin: http.StatusBadRequest},
		{name: "storage class update requires an existing declaration", method: http.MethodPut, path: "/api/v1/storage/storageclass/test", user: http.StatusNotFound, admin: http.StatusNotFound},
		{name: "shared storage class delete", method: http.MethodDelete, path: "/api/v1/storage/storageclass/test", user: http.StatusNotFound, admin: http.StatusNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for role, tc := range map[string]struct {
				token string
				want  int
			}{"user": {userToken, test.user}, "admin": {adminToken, test.admin}} {
				t.Run(role, func(t *testing.T) {
					request := httptest.NewRequest(test.method, test.path, nil)
					request.Header.Set("Authorization", "Bearer "+tc.token)
					response := httptest.NewRecorder()
					router.ServeHTTP(response, request)
					if response.Code != tc.want {
						t.Fatalf("status = %d, want %d, body = %s", response.Code, tc.want, response.Body.String())
					}
				})
			}
		})
	}
}

func TestLoginResolvesTenantQualifiedUsername(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := []byte("01234567890123456789012345678901")
	g := &Gateway{
		config: Config{
			KubeClientConfig: configs.KubernetesClientConfig{Namespace: "test"},
			JWTTokenTTL:      time.Hour,
		},
		rawClient: fake.NewSimpleClientset(&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: common.UIAuthSecretName, Namespace: "test"},
			Data: map[string][]byte{
				common.UIAuthAdminPasswordKey: []byte("admin-password"),
				common.UIAuthUserPasswordKey:  []byte("user-password"),
				common.UIAuthJWTSigningKey:    key,
			},
		}),
		jwtSigningKey: key,
	}
	router := gin.New()
	router.POST("/api/v1/auth/login", g.handleLogin)

	tests := []struct {
		name     string
		username string
		password string
		want     int
		subject  string
	}{
		{name: "default tenant", username: "user@default", password: "user-password", want: http.StatusOK, subject: "u-user"},
		{name: "operator without tenant", username: "admin", password: "admin-password", want: http.StatusOK, subject: "u-admin"},
		{name: "tenant-qualified operator", username: "admin@default", password: "admin-password", want: http.StatusUnauthorized},
		{name: "bare username", username: "user", password: "user-password", want: http.StatusOK, subject: "u-user"},
		{name: "foreign tenant", username: "user@TenantB", password: "user-password", want: http.StatusUnauthorized},
		{name: "empty tenant", username: "user@", password: "user-password", want: http.StatusBadRequest},
		{name: "wrong password with tenant", username: "user@default", password: "wrong-password", want: http.StatusUnauthorized},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{"username": tc.username, "password": tc.password})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(string(payload)))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, tc.want, response.Body.String())
			}
			if tc.want != http.StatusOK {
				return
			}
			var body struct {
				Token string `json:"token"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			claims, ok := access.VerifyToken(key, body.Token)
			if !ok {
				t.Fatal("issued token did not verify")
			}
			if claims.Subject != tc.subject {
				t.Fatalf("subject = %q, want %q", claims.Subject, tc.subject)
			}
		})
	}
}

func TestLoginResolvesTenantDisplayNameWithinMemberships(t *testing.T) {
	f := newFakeTenancyStores()
	f.users["u-user"] = tenant.User{ID: "u-user", Username: "user", PlatformRole: "user", Status: tenant.UserStatusActive}
	for id, name := range map[string]string{tenant.DefaultID: "Default", "te-tenant-b": "TenantB", "te-tenant-c": "TenantC"} {
		f.tenants[id] = tenant.Tenant{ID: id, DisplayName: name, Status: tenant.StatusActive}
		if name != "TenantC" {
			seedMembership(f, "u-user", id, tenant.RoleMember)
			f.memberships[len(f.memberships)-1].Username = "user"
		}
	}
	hash, err := access.HashPassword("anything")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCredential(t.Context(), "u-user", hash, false); err != nil {
		t.Fatal(err)
	}
	g := newAdminGateway(f)
	router := gin.New()
	router.POST("/api/v1/auth/login", g.handleLogin)
	router.GET("/api/v1/users/me", g.requireJWT(), g.handleGetUser)

	tests := []struct {
		name     string
		username string
		want     int
	}{
		{name: "display name of a member tenant", username: "user@TenantB", want: http.StatusOK},
		{name: "default display name", username: "user@Default", want: http.StatusOK},
		{name: "display name of a foreign tenant", username: "user@TenantC", want: http.StatusUnauthorized},
		{name: "identifier of a member tenant", username: "user@te-tenant-b", want: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{"username": tc.username, "password": "anything"})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(string(payload)))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, tc.want, response.Body.String())
			}
			if tc.want == http.StatusOK {
				var login struct {
					Token string `json:"token"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &login); err != nil {
					t.Fatal(err)
				}
				profile := httptest.NewRequest(http.MethodGet, "/api/v1/users/me", nil)
				profile.Header.Set("Authorization", "Bearer "+login.Token)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, profile)
				var got access.User
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.ID != "u-user" || got.Username != "user" {
					t.Fatalf("self lookup after login: status=%d profile=%+v err=%v", rec.Code, got, err)
				}
			}
		})
	}
}

type qualifiedLoginProvider struct {
	stubUserProvider
}

func (p qualifiedLoginProvider) Authenticate(context.Context, string, string) (*user, error) {
	return nil, access.ErrInvalidCredentials
}

func (p qualifiedLoginProvider) AuthenticateInTenant(_ context.Context, name, qualifier, password string) (*user, string, error) {
	if name != "alice" || qualifier != "Example" || password != "ValidPass1!" {
		return nil, "", access.ErrInvalidCredentials
	}
	return p.caller, "te-example", nil
}

func TestLoginSelectsQualifiedProviderAndChecksMembership(t *testing.T) {
	for _, tc := range []struct {
		tenant string
		want   int
	}{
		{"te-example", http.StatusOK},
		{"te-other", http.StatusUnauthorized},
	} {
		u := &user{ID: "id-a", Username: "alice", Role: "user", TenantIDs: []string{tc.tenant}}
		g := &Gateway{config: Config{JWTTokenTTL: time.Hour}, users: qualifiedLoginProvider{stubUserProvider{caller: u}}, jwtSigningKey: []byte("01234567890123456789012345678901")}
		router := gin.New()
		router.POST("/login", g.handleLogin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"username":"alice@Example","password":"ValidPass1!"}`)))
		if rec.Code != tc.want {
			t.Fatalf("membership %q: status=%d want=%d: %s", tc.tenant, rec.Code, tc.want, rec.Body.String())
		}
	}
}

type emailLoginProvider struct{ stubUserProvider }

func (p emailLoginProvider) ResolveIdentity(_ context.Context, creds access.AuthCredential) (*user, error) {
	if creds.Username != p.caller.Username {
		return nil, access.ErrInvalidCredentials
	}
	return p.caller, nil
}

func TestStandaloneDirectoryKeepsEmailLogin(t *testing.T) {
	account := &user{ID: "id-alice", Username: "alice@example.com", Role: "user"}
	g := NewGateway(Config{})
	g.users = emailLoginProvider{stubUserProvider{caller: account}}
	u, id, err := g.authenticateLogin(t.Context(), account.Username, "")
	if err != nil || u != account || id != "" {
		t.Fatalf("email login lost directory key: %v", err)
	}
}
