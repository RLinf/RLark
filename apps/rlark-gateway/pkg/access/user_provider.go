package access

import (
	"context"
)

// Credential types understood by the built-in user system providers. A plugin
// may define additional types and must reject the ones it does not support
// with ErrInvalidCredentials.
const (
	// CredentialTypePassword carries Username and Password.
	CredentialTypePassword = "password"
)

// AuthCredential is a credential presented to the Gateway for identity
// resolution. Type selects the credential kind. Username and Password are used
// by CredentialTypePassword; Token carries opaque material for plugin-defined
// types. It deliberately keeps the fields separate instead of packing them
// into one string, so that a value containing the separator cannot break
// parsing.
type AuthCredential struct {
	Type     string
	Username string
	Password string
	Token    string
}

// UserSystemProvider is the user system SPI. A deployment replaces the
// Gateway identity source through httpapi.Dependencies.Users with
// UsersAuthoritative set. A configured tenant store still owns membership,
// tenant roles and tenant lifecycle.
//
// Implementations must return ErrInvalidCredentials when they reject a
// credential and any other error when the user system is unavailable. The HTTP
// layer maps the two cases to 401 and 503 respectively.
type UserSystemProvider interface {
	// ResolveIdentity authenticates a credential and returns the caller's
	// stable ID, username and platform role.
	ResolveIdentity(ctx context.Context, creds AuthCredential) (*User, error)
	// GetUser resolves the stable ID on each authenticated request in
	// authoritative mode. Return ErrInvalidCredentials for a missing or
	// disabled account, or mark a disabled record with User.Disabled.
	GetUser(ctx context.Context, subjectID string) (*User, error)
	// ListUsers returns the identities exposed by the user management
	// endpoints.
	ListUsers(ctx context.Context) ([]User, error)
}
