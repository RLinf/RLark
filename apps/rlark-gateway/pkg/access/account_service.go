package access

import (
	"context"
	"errors"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// accountStore owns atomic writes. It receives only hashed passwords.
// A delete must check active memberships while holding the directory row lock.
type accountStore interface {
	insertAccount(ctx context.Context, account User, hash string) (standalone bool, err error)
	deleteUnboundAccount(ctx context.Context, username string) error
	activePasswordHash(ctx context.Context, subjectID string) (string, error)
	replacePassword(ctx context.Context, subjectID, oldHash, newHash string) error
}

// accountService owns the local account policy independently of sign-in.
// Role changes and membership writes go through the tenant store.
type accountService struct{ store accountStore }

// Errors returned by CreateUser and DeleteUser so the HTTP layer can map them
// onto distinct status codes.
var (
	errUserIDCollision   = errors.New("generated user ID already exists")
	ErrUserAlreadyExists = errors.New("user already exists")
	ErrReservedUser      = errors.New("reserved user cannot be deleted")
	ErrUserNotFound      = errors.New("user not found")
	ErrActiveMembership  = errors.New("remove active tenant memberships before deleting the account")
	ErrAmbiguousUsername = errors.New("username identifies multiple active accounts")
)

// CreateUser adds a local account with a generated business identifier and a
// hashed credential. The username rule and password policy are enforced here so
// every caller shares one contract.
func (s accountService) CreateUser(ctx context.Context, username, displayName, password string) (*User, error) {
	if s.store == nil {
		return nil, errUserDatabaseUnavailable
	}
	if err := ValidateUsername(username); err != nil {
		return nil, err
	}
	if username == "admin" || username == "user" {
		return nil, ErrUserAlreadyExists
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	if displayName == "" {
		displayName = username
	}

	const maxAttempts = 3
	account := User{Username: username, DisplayName: displayName, Role: "user"}
	for range maxAttempts {
		account.ID = tenant.NewID(tenant.UserIDPrefix)
		standalone, err := s.store.insertAccount(ctx, account, hash)
		if errors.Is(err, errUserIDCollision) {
			continue
		}
		if err != nil {
			return nil, err
		}
		account.TenantIDs = initialTenants(standalone)
		return &account, nil
	}
	return nil, errUserIDCollision
}

// DeleteUser disables an active account by username. The directory row stays
// with a non-active status so audit references remain resolvable, while its
// credential row is removed so no password material remains.
func (s accountService) DeleteUser(ctx context.Context, username string) error {
	if s.store == nil {
		return errUserDatabaseUnavailable
	}
	switch username {
	case "admin", "user":
		return ErrReservedUser
	}

	return s.store.deleteUnboundAccount(ctx, username)
}

// ChangeLocalPassword replaces a credential only if the old hash still matches.
// Concurrent requests made against the same credential cannot both succeed.
func (s accountService) ChangeLocalPassword(ctx context.Context, subjectID, oldPassword, newPassword string) error {
	if s.store == nil {
		return errUserDatabaseUnavailable
	}
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}

	oldHash, err := s.store.activePasswordHash(ctx, subjectID)
	if err != nil {
		return err
	}
	if !CheckPassword(oldHash, oldPassword) {
		return ErrInvalidCredentials
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}

	return s.store.replacePassword(ctx, subjectID, oldHash, hash)
}
