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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// userRouter mounts the user routes the way RegisterRoutes does, so that the
// static "/me" route and the "/:id" route are resolved by the real gin router
// instead of a hand built context.
func userRouter(g *Gateway, subject, role string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, subject)
		c.Set(authRoleKey, role)
	})
	users := router.Group("/api/v1/users")
	users.GET("/me", g.handleGetUser)
	users.GET("/:id", g.handleGetUser)
	return router
}

// TestHandleGetUserResolvesMeOnStaticRoute pins the self lookup. "/me" is a
// static route, so the ":id" parameter is empty rather than "me" and a literal
// comparison against "me" leaves the requested identity empty, which used to
// make the caller look like a request for another user.
func TestHandleGetUserResolvesMeOnStaticRoute(t *testing.T) {
	g := &Gateway{users: stubUserProvider{caller: &user{ID: "user", Username: "user", Role: "user", TenantIDs: []string{tenant.DefaultID}}}}

	for _, path := range []string{"/api/v1/users/me", "/api/v1/users/user"} {
		recorder := httptest.NewRecorder()
		userRouter(g, "user", "user").ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d (body %s)", path, recorder.Code, http.StatusOK, recorder.Body.String())
		}
		var result user
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.ID != "user" {
			t.Fatalf("GET %s returned %q, want the caller", path, result.ID)
		}
	}
}

func TestHandleGetUserForbidsAnotherUser(t *testing.T) {
	g := &Gateway{users: stubUserProvider{caller: &user{ID: "user", Username: "user", Role: "user", TenantIDs: []string{tenant.DefaultID}}}}

	recorder := httptest.NewRecorder()
	userRouter(g, "user", "user").ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/users/admin", nil))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusForbidden)
	}
}

func TestHandleGetUserLetsAdminReadAnotherUser(t *testing.T) {
	g := &Gateway{users: stubUserProvider{caller: &user{ID: "user", Username: "user", Role: "user", TenantIDs: []string{tenant.DefaultID}}}}

	recorder := httptest.NewRecorder()
	userRouter(g, "admin", roleAdmin).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/users/user", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusOK, recorder.Body.String())
	}
}

func TestHandleGetUserDegradesToOrdinaryDefaultMembershipWithoutStore(t *testing.T) {
	g := &Gateway{users: stubUserProvider{caller: &user{
		ID: tenant.ReservedUserUserID, Username: "user", Role: "user", TenantIDs: []string{tenant.DefaultID},
	}}}
	recorder := httptest.NewRecorder()
	userRouter(g, tenant.ReservedUserUserID, "user").ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/users/me", nil))
	var profile struct {
		Tenants []userTenantView `json:"tenants"`
	}
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &profile) != nil || len(profile.Tenants) != 1 {
		t.Fatalf("unexpected member profile: %d %s", recorder.Code, recorder.Body.String())
	}
	membership := profile.Tenants[0]
	if membership.ID != tenant.DefaultID || membership.Role != tenant.RoleMember ||
		!containsCapability(membership.Capabilities, tenant.CapabilityResourceWrite) ||
		containsCapability(membership.Capabilities, tenant.CapabilityMemberWriteAdmin) {
		t.Fatalf("unexpected ordinary membership: %#v", membership)
	}
}

func TestHandleGetUserOmitsOperatorMemberships(t *testing.T) {
	for _, tc := range []struct {
		name, id, providerRole, tokenRole string
		withStore                         bool
	}{
		{"reserved ID without store", tenant.ReservedAdminUserID, "user", "user", false},
		{"platform role with store", "u-platform-operator", roleAdmin, roleAdmin, true},
		{"operator session from legacy provider", "u-legacy-operator", "user", roleAdmin, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &Gateway{}
			if tc.withStore {
				g = newTenancyGateway(newFakeTenancyStores())
			}
			account := &user{ID: tc.id, Role: tc.providerRole, TenantIDs: []string{tenant.DefaultID}}
			g.users = stubUserProvider{caller: account}
			recorder := httptest.NewRecorder()
			userRouter(g, tc.id, tc.tokenRole).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/users/me", nil))
			var view struct {
				TenantIDs []string         `json:"tenantIDs"`
				Tenants   []userTenantView `json:"tenants"`
			}
			if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &view) != nil ||
				view.TenantIDs == nil || len(view.TenantIDs) != 0 || view.Tenants == nil || len(view.Tenants) != 0 {
				t.Fatalf("unexpected operator profile: %d %s", recorder.Code, recorder.Body.String())
			}
			if len(account.TenantIDs) != 1 {
				t.Fatal("changed the account supplied by the provider")
			}
		})
	}
}

func TestHandleGetUserStoreFailureDoesNotCreateMembership(t *testing.T) {
	stores := &fakeTenancyStores{failing: true}
	g := newTenancyGateway(stores)
	g.users = stubUserProvider{caller: &user{ID: "user", Username: "user", Role: "user", TenantIDs: []string{tenant.DefaultID}}}
	r := httptest.NewRecorder()
	userRouter(g, "user", "user").ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/users/me", nil))
	if r.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d: %s", r.Code, r.Body.String())
	}
}

func containsCapability(capabilities []tenant.Capability, want tenant.Capability) bool {
	for _, capability := range capabilities {
		if capability == want {
			return true
		}
	}
	return false
}

func TestSecretUserProviderBuildsUsersFromLegacySecret(t *testing.T) {
	client := fake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: common.UIAuthSecretName, Namespace: "management"},
		Data: map[string][]byte{
			common.UIAuthAdminPasswordKey: []byte("admin-secret"),
			common.UIAuthUserPasswordKey:  []byte("user-secret"),
		},
	})
	provider := access.NewSecretUserProvider(client, "management")
	users, err := provider.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].Username != "admin" || users[1].Username != "user" {
		t.Fatalf("unexpected users: %#v", users)
	}
	if len(users[0].TenantIDs) != 0 || len(users[1].TenantIDs) != 1 || users[1].TenantIDs[0] != tenant.DefaultID {
		t.Fatalf("unexpected user tenants: %#v", users[1].TenantIDs)
	}
	if _, err := provider.Authenticate(context.Background(), "user", "user-secret"); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if _, err := provider.Authenticate(context.Background(), "user", "wrong"); err == nil {
		t.Fatal("Authenticate() accepted an invalid password")
	}
}

func TestNormalizeTenantMapDoesNotChangeSource(t *testing.T) {
	object := map[string]any{"metadata": map[string]any{"name": "legacy"}}
	normalizeTenantMap(object)
	metadata := object["metadata"].(map[string]any)
	labels := metadata["labels"].(map[string]any)
	if labels[coretenant.IDLabel] != tenant.DefaultID {
		t.Fatalf("tenant = %v, want %q", labels[coretenant.IDLabel], tenant.DefaultID)
	}
}

func TestPrepareTenantResourceForCreateOverridesIdentity(t *testing.T) {
	body, err := prepareTenantResourceForCreate([]byte(`{"metadata":{"labels":{"rlark.io/tenant-id":"forged"},"annotations":{"rlark.io/created-by":"forged","rlark.io/created-by-username":"forged"}}}`), tenant.DefaultID, "user-id", "user")
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(body, &object); err != nil {
		t.Fatal(err)
	}
	metadata := object["metadata"].(map[string]any)
	if metadata["labels"].(map[string]any)[coretenant.IDLabel] != tenant.DefaultID {
		t.Fatalf("unexpected labels: %v", metadata["labels"])
	}
	annotations := metadata["annotations"].(map[string]any)
	if annotations[coretenant.CreatedByAnnotation] != "user-id" {
		t.Fatalf("unexpected annotations: %v", annotations)
	}
	if annotations[coretenant.CreatedByUsernameAnnotation] != "user" {
		t.Fatalf("unexpected annotations: %v", annotations)
	}
}

func TestPrepareTenantResourceForCreateDropsStaleUsername(t *testing.T) {
	// An empty username snapshot must clear a caller supplied value instead of
	// leaving a forged name next to the authoritative creator ID.
	body, err := prepareTenantResourceForCreate([]byte(`{"metadata":{"annotations":{"rlark.io/created-by-username":"forged"}}}`), tenant.DefaultID, "user-id", "")
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(body, &object); err != nil {
		t.Fatal(err)
	}
	annotations := object["metadata"].(map[string]any)["annotations"].(map[string]any)
	if _, ok := annotations[coretenant.CreatedByUsernameAnnotation]; ok {
		t.Fatalf("created-by-username = %v, want it removed", annotations[coretenant.CreatedByUsernameAnnotation])
	}
	if annotations[coretenant.CreatedByAnnotation] != "user-id" {
		t.Fatalf("unexpected annotations: %v", annotations)
	}
}

type stubUserAdminProvider struct {
	stubUserProvider
	created          *user
	createErr        error
	deleteErr        error
	lastUsername     string
	lastDisplayName  string
	lastPassword     string
	lastDeleteTarget string
}

func (p *stubUserAdminProvider) CreateUser(_ context.Context, username, displayName, password string) (*user, error) {
	p.lastUsername = username
	p.lastDisplayName = displayName
	p.lastPassword = password
	return p.created, p.createErr
}

func (p *stubUserAdminProvider) DeleteUser(_ context.Context, username string) error {
	p.lastDeleteTarget = username
	return p.deleteErr
}

func adminUserRouter(g *Gateway) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, "admin")
		c.Set(authRoleKey, roleAdmin)
	})
	api := router.Group("/api/v1")
	api.POST("/users", g.handleCreateUser)
	api.DELETE("/users/:username", g.handleDeleteUser)
	api.GET("/users", g.handleListUsers)
	api.GET("/users/:id", g.handleGetUser)
	api.GET("/users/me", g.handleGetUser)
	return router
}

func TestHandleCreateUserMapsProviderOutcomes(t *testing.T) {
	created := &user{ID: "ac-abcdefghijklmnop", Username: "alice", DisplayName: "Alice", Role: "user", TenantIDs: []string{tenant.DefaultID}}
	tests := []struct {
		name       string
		provider   *stubUserAdminProvider
		body       string
		want       int
		wantCreate bool
	}{
		{name: "created", provider: &stubUserAdminProvider{created: created}, body: `{"username":"alice","password":"Passw0rd!","displayName":"Alice"}`, want: http.StatusCreated, wantCreate: true},
		{name: "duplicate", provider: &stubUserAdminProvider{createErr: access.ErrUserAlreadyExists}, body: `{"username":"alice","password":"Passw0rd!"}`, want: http.StatusConflict, wantCreate: true},
		{name: "invalid username", provider: &stubUserAdminProvider{}, body: `{"username":"1alice","password":"Passw0rd!"}`, want: http.StatusBadRequest},
		{name: "unlisted password character", provider: &stubUserAdminProvider{}, body: `{"username":"alice","password":"Passw0rd?"}`, want: http.StatusBadRequest},
		{name: "weak password", provider: &stubUserAdminProvider{}, body: `{"username":"alice","password":"short"}`, want: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &Gateway{users: tc.provider}
			request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			adminUserRouter(g).ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, tc.want, response.Body.String())
			}
			if tc.wantCreate && tc.provider.lastUsername != "alice" {
				t.Fatalf("provider not called: %#v", tc.provider)
			}
			if tc.want == http.StatusCreated && !strings.Contains(response.Body.String(), "ac-abcdefghijklmnop") {
				t.Fatalf("response body did not include created user: %s", response.Body.String())
			}
		})
	}
}

func TestHandleCreateUserRejectsProviderWithoutAdministration(t *testing.T) {
	g := &Gateway{users: stubUserProvider{caller: &user{ID: "user", Username: "user", Role: "user", TenantIDs: []string{tenant.DefaultID}}}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(`{"username":"alice","password":"Passw0rd!"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	adminUserRouter(g).ServeHTTP(response, request)
	if response.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want %d, body = %s", response.Code, http.StatusNotImplemented, response.Body.String())
	}
}

func TestHandleDeleteUserMapsProviderOutcomes(t *testing.T) {
	tests := []struct {
		name         string
		provider     *stubUserAdminProvider
		username     string
		want         int
		wantProvider bool
	}{
		{name: "deleted", provider: &stubUserAdminProvider{}, username: "alice", want: http.StatusNoContent, wantProvider: true},
		{name: "reserved", provider: &stubUserAdminProvider{deleteErr: access.ErrReservedUser}, username: "admin", want: http.StatusForbidden, wantProvider: true},
		{name: "active membership", provider: &stubUserAdminProvider{deleteErr: access.ErrActiveMembership}, username: "alice", want: http.StatusConflict, wantProvider: true},
		{name: "ambiguous", provider: &stubUserAdminProvider{deleteErr: access.ErrAmbiguousUsername}, username: "alice", want: http.StatusConflict, wantProvider: true},
		{name: "missing", provider: &stubUserAdminProvider{deleteErr: access.ErrUserNotFound}, username: "missing", want: http.StatusNotFound, wantProvider: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &Gateway{users: tc.provider}
			request := httptest.NewRequest(http.MethodDelete, "/api/v1/users/"+tc.username, nil)
			response := httptest.NewRecorder()
			adminUserRouter(g).ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, tc.want, response.Body.String())
			}
			if tc.wantProvider && tc.provider.lastDeleteTarget != tc.username {
				t.Fatalf("provider called with %q, want %q", tc.provider.lastDeleteTarget, tc.username)
			}
		})
	}
}

type subjectPasswordProvider struct {
	stubUserProvider
	changedSubject string
}

func (p *subjectPasswordProvider) ChangeLocalPassword(_ context.Context, subjectID, _, _ string) error {
	p.changedSubject = subjectID
	return nil
}

func TestLocalPasswordChangeUsesSessionSubject(t *testing.T) {
	provider := &subjectPasswordProvider{stubUserProvider: stubUserProvider{caller: &user{ID: "subject-one", Username: "alice", Role: "user"}}}
	g := &Gateway{users: provider, jwtSigningKey: []byte("01234567890123456789012345678901")}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, "subject-one")
		c.Set(authRoleKey, "user")
		c.Set(authTenantKey, "te-aaaaaaaaaaaaaaaa")
	})
	router.POST("/password", g.handleChangePassword)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/password", strings.NewReader(`{"oldPassword":"OldPass1!","newPassword":"NewPass2!"}`)))
	if rec.Code != http.StatusOK || provider.changedSubject != "subject-one" {
		t.Fatalf("status=%d changed subject=%q", rec.Code, provider.changedSubject)
	}
	var response struct{ Token string }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	claims, valid := access.VerifyToken(g.jwtSigningKey, response.Token)
	if !valid || claims.Subject != "subject-one" || claims.TenantID != "te-aaaaaaaaaaaaaaaa" || claims.MustChangePassword {
		t.Fatal("replacement session lost its subject or tenant binding")
	}
}

func TestLegacyCreatorInNormalizedWorkloadResponse(t *testing.T) {
	job := map[string]any{"metadata": map[string]any{"annotations": map[string]any{coretenant.CreatedByAnnotation: "admin"}}}
	view := normalizedTenantObject(job).(map[string]any)["metadata"].(map[string]any)["annotations"].(map[string]any)
	if view[coretenant.CreatedByAnnotation] != tenant.ReservedAdminUserID || view[coretenant.CreatedByUsernameAnnotation] != "admin" {
		t.Fatalf("creator annotations = %v", view)
	}
	if job["metadata"].(map[string]any)["annotations"].(map[string]any)[coretenant.CreatedByAnnotation] != "admin" {
		t.Fatal("normalizing the response changed the stored creator")
	}
}

func TestAuthoritativeProfilePreservesRenameCooldown(t *testing.T) {
	g := newTenancyGateway(newFakeTenancyStores())
	g.usersAuthoritative = true
	changed := time.Now().UTC().Truncate(time.Microsecond)
	g.users = stubUserProvider{caller: &user{ID: "u-alice", Role: "user", Username: "alice", UsernameChangedAt: &changed}}
	response := httptest.NewRecorder()
	userRouter(g, "u-alice", "user").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/users/me", nil))
	var profile struct {
		UsernameChangedAt time.Time `json:"usernameChangedAt"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &profile) != nil || !profile.UsernameChangedAt.Equal(changed) {
		t.Fatalf("profile status %d, rename time %v", response.Code, profile.UsernameChangedAt)
	}
}
