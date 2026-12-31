package access

import (
	"context"
	"errors"
	"testing"
)

// TestAdapterPassesCredentialFieldsSeparately guards the SPI contract that a
// password never has to be packed into a single string, so a password
// containing the legacy separator still authenticates.
func TestAdapterPassesCredentialFieldsSeparately(t *testing.T) {
	provider := &legacyRecorder{}
	adapter := NewUserSystemProvider(provider)

	got, err := adapter.ResolveIdentity(context.Background(), AuthCredential{
		Type:     CredentialTypePassword,
		Username: "user",
		Password: "pass:with:colons",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != "u" {
		t.Fatalf("ResolveIdentity() = %#v", got)
	}
	if provider.username != "user" || provider.password != "pass:with:colons" {
		t.Fatalf("adapter mangled the credential: %q %q", provider.username, provider.password)
	}
}

// legacyRecorder is a UserProvider that records the credential it receives.
type legacyRecorder struct {
	username string
	password string
}

func (p *legacyRecorder) List(context.Context) ([]User, error) { return nil, nil }

func (p *legacyRecorder) Get(context.Context, string) (*User, error) { return &User{ID: "u"}, nil }

func (p *legacyRecorder) Authenticate(_ context.Context, username, password string) (*User, error) {
	p.username, p.password = username, password
	return &User{ID: "u", Username: username}, nil
}

// TestAdapterRejectsUnknownCredentialType asserts that a credential kind the
// adapter cannot resolve is reported as an invalid credential rather than as
// an internal failure, because the HTTP layer maps the two to different
// statuses.
func TestAdapterRejectsUnknownCredentialType(t *testing.T) {
	adapter := NewUserSystemProvider(&legacyRecorder{})
	_, err := adapter.ResolveIdentity(context.Background(), AuthCredential{Type: "token", Token: "abc"})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("ResolveIdentity() error = %v, want ErrInvalidCredentials", err)
	}
}

// TestAdapterPreservesBackendFailure asserts that a user system outage is not
// collapsed into an invalid credential.
func TestAdapterPreservesBackendFailure(t *testing.T) {
	unavailable := errors.New("database unavailable")
	adapter := NewUserSystemProvider(&failingProvider{err: unavailable})
	_, err := adapter.ResolveIdentity(context.Background(), AuthCredential{
		Type:     CredentialTypePassword,
		Username: "user",
		Password: "password",
	})
	if !errors.Is(err, unavailable) || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("backend failure misclassified: %v", err)
	}
}

// TestAdapterExposesRoleAndTenants guards the data the tenant scope depends on:
// an adapter that dropped the platform role or the tenant membership would lock
// every caller out or silently widen access.
func TestAdapterExposesRoleAndTenants(t *testing.T) {
	adapter := NewUserSystemProvider(&failingProvider{
		user: &User{ID: "u", Username: "user", Role: "admin", TenantIDs: []string{"a", "b"}},
	})
	got, err := adapter.GetUser(context.Background(), "u")
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "admin" || len(got.TenantIDs) != 2 {
		t.Fatalf("GetUser() lost identity data: %#v", got)
	}
	users, err := adapter.ListUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].ID != "u" {
		t.Fatalf("ListUsers() = %#v", users)
	}
}

// failingProvider is a UserProvider that returns a fixed result or error.
type failingProvider struct {
	user *User
	err  error
}

func (p *failingProvider) List(context.Context) ([]User, error) {
	if p.err != nil {
		return nil, p.err
	}
	if p.user == nil {
		return nil, nil
	}
	return []User{*p.user}, nil
}

func (p *failingProvider) Get(context.Context, string) (*User, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.user, nil
}

func (p *failingProvider) Authenticate(context.Context, string, string) (*User, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.user, nil
}

type localManagedFixture struct{ UserProvider }

func (localManagedFixture) CreateUser(ctx context.Context, name, display, password string) (*User, error) {
	return &User{Username: name}, nil
}
func (localManagedFixture) DeleteUser(ctx context.Context, name string) error { return nil }
func TestAdapterPreservesOptionalAdministration(t *testing.T) {
	if CapabilitiesOf(NewUserSystemProvider(nil)).Administration != nil {
		t.Fatal("read-only source exposes administration")
	}
	admin := CapabilitiesOf(NewUserSystemProvider(localManagedFixture{})).Administration
	if admin == nil {
		t.Fatal("missing optional administration")
	}
	u, err := admin.CreateUser(context.Background(), "example", "Example", "temporary")
	if err != nil || u.Username != "example" {
		t.Fatalf("create: %v %v", u, err)
	}
}

type scopedRecorder struct{ legacyRecorder }

type scopedManagedRecorder struct {
	*scopedRecorder
	LocalUserAdministrator
}

func (p *scopedRecorder) AuthenticateInTenant(_ context.Context, name, qualifier, password string) (*User, string, error) {
	if name == "lead" && qualifier == "Robotics" && password == "test-password" {
		return &User{ID: "u-first"}, "te-first", nil
	}
	return nil, "", ErrInvalidCredentials
}

func TestAdapterPreservesScopedPasswordCapability(t *testing.T) {
	if CapabilitiesOf(NewUserSystemProvider(&legacyRecorder{})).TenantLogin != nil {
		t.Fatal("unscoped provider acquired tenant authentication")
	}
	p := NewUserSystemProvider(&scopedRecorder{})
	scoped := CapabilitiesOf(p).TenantLogin
	if scoped == nil {
		t.Fatal("lost scoped authenticator")
	}
	u, id, err := scoped.AuthenticateInTenant(t.Context(), "lead", "Robotics", "test-password")
	if err != nil || id != "te-first" || u == nil || u.ID != "u-first" {
		t.Fatal(id, err)
	}
	_, _, err = scoped.AuthenticateInTenant(t.Context(), "lead", "Other", "test-password")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if CapabilitiesOf(p).Administration != nil {
		t.Fatal("read-only provider acquired administration")
	}
	managed := NewUserSystemProvider(&scopedManagedRecorder{&scopedRecorder{}, localManagedFixture{}})
	if CapabilitiesOf(managed).Administration == nil {
		t.Fatal("scoped provider lost account administration")
	}
	auth := CapabilitiesOf(managed).TenantLogin
	if auth == nil {
		t.Fatal("account-management provider lost scoped authentication")
	}
	if _, tenant, err := auth.AuthenticateInTenant(t.Context(), "lead", "Robotics", "test-password"); err != nil || tenant != "te-first" {
		t.Fatalf("managed tenant login resolved tenant %q: %v", tenant, err)
	}
}

func TestDatabaseAdapterPreservesPasswordChange(t *testing.T) {
	if CapabilitiesOf(NewUserSystemProvider(&legacyRecorder{})).ChangePassword != nil {
		t.Fatal("read-only provider acquired password changes")
	}
	adapted := NewUserSystemProvider(NewDatabaseUserSystemProvider(nil))
	changer := CapabilitiesOf(adapted).ChangePassword
	if changer == nil {
		t.Fatal("database plugin lost password changes")
	}
	if err := changer.ChangeLocalPassword(t.Context(), "subject", "old", "new"); !IsUserDatabaseUnavailable(err) {
		t.Fatalf("missing database error = %v", err)
	}
	if CapabilitiesOf(adapted).Administration == nil {
		t.Fatal("database plugin lost administration")
	}
	if CapabilitiesOf(adapted).TenantLogin == nil {
		t.Fatal("database plugin lost tenant login")
	}
}

type passwordOnly struct{ UserProvider }

func (passwordOnly) ChangeLocalPassword(context.Context, string, string, string) error { return nil }

func TestAdapterPasswordChangeIsIndependent(t *testing.T) {
	caps := CapabilitiesOf(NewUserSystemProvider(passwordOnly{}))
	if caps.ChangePassword == nil || caps.TenantLogin != nil || caps.Administration != nil || caps.LocalAccounts {
		t.Fatal("password change requires or grants unrelated capabilities")
	}
}
