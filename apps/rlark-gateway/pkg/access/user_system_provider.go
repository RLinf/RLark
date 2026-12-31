package access

import (
	"context"
	"fmt"
)

// userProviderAdapter exposes a legacy UserProvider through the
// UserSystemProvider SPI. It exists so that the built-in Secret- and
// database-backed identity sources keep working while deployments can supply a
// plugin instead.
type userProviderAdapter struct {
	provider UserProvider
}

// NewUserSystemProvider adapts a UserProvider to the UserSystemProvider SPI.
// A deployment that implements the SPI directly does not use this adapter.
func NewUserSystemProvider(provider UserProvider) UserSystemProvider {
	return &userProviderAdapter{provider: provider}
}

// ResolveIdentity authenticates a password credential through the legacy
// provider.
func (p *userProviderAdapter) ResolveIdentity(ctx context.Context, creds AuthCredential) (*User, error) {
	if creds.Type != CredentialTypePassword {
		return nil, fmt.Errorf("%w: unsupported credential type %q", ErrInvalidCredentials, creds.Type)
	}
	return p.provider.Authenticate(ctx, creds.Username, creds.Password)
}

// GetUser returns one identity. The legacy provider is the source, so the
// returned user carries its platform role and tenant membership.
func (p *userProviderAdapter) GetUser(ctx context.Context, subjectID string) (*User, error) {
	return p.provider.Get(ctx, subjectID)
}

// ListUsers returns every identity the legacy provider exposes.
func (p *userProviderAdapter) ListUsers(ctx context.Context) ([]User, error) {
	return p.provider.List(ctx)
}

// LocalUserAdministrator is the optional account-management extension. A
// read-only provider must not acquire write capabilities by being adapted.
type LocalUserAdministrator interface {
	CreateUser(context.Context, string, string, string) (*User, error)
	DeleteUser(context.Context, string) error
}

// TenantPasswordAuthenticator resolves a qualified password login. The tenant ID
// is the canonical directory ID whose membership selected this subject.
type TenantPasswordAuthenticator interface {
	AuthenticateInTenant(ctx context.Context, username, tenantName, password string) (*User, string, error)
}

// LocalPasswordChanger replaces an account credential by immutable subject ID.
type LocalPasswordChanger interface {
	ChangeLocalPassword(context.Context, string, string, string) error
}

// LocalPasswordManager opts into provisioning and renames in the tenant store.
type LocalPasswordManager interface {
	ManagesLocalPasswords() bool
}

// UserCapabilities lists independent extensions of a direct or adapted provider.
type UserCapabilities struct {
	Administration LocalUserAdministrator
	TenantLogin    TenantPasswordAuthenticator
	ChangePassword LocalPasswordChanger
	LocalAccounts  bool
}

// CapabilitiesOf discovers only the extensions implemented by the identity source.
func CapabilitiesOf(provider UserSystemProvider) UserCapabilities {
	var source any = provider
	if adapter, ok := provider.(*userProviderAdapter); ok {
		source = adapter.provider
	}
	var caps UserCapabilities
	caps.Administration, _ = source.(LocalUserAdministrator)
	caps.TenantLogin, _ = source.(TenantPasswordAuthenticator)
	caps.ChangePassword, _ = source.(LocalPasswordChanger)
	if manager, ok := source.(LocalPasswordManager); ok {
		caps.LocalAccounts = manager.ManagesLocalPasswords()
	}
	return caps
}
