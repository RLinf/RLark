package access

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

const (
	minPasswordLength = 8
	maxPasswordLength = 20
	passwordSpecial   = `.~!@#$%^&*-_+=`
)

// ValidatePassword checks the character set, length and class count of a new password.
func ValidatePassword(password string) error {
	if len(password) < minPasswordLength || len(password) > maxPasswordLength {
		return fmt.Errorf("password must be %d to %d characters", minPasswordLength, maxPasswordLength)
	}
	var upper, lower, digit, special bool
	for _, r := range password {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		case strings.ContainsRune(passwordSpecial, r):
			special = true
		default:
			return fmt.Errorf("password may contain only ASCII letters, digits and %s", passwordSpecial)
		}
	}
	classes := 0
	for _, ok := range []bool{upper, lower, digit, special} {
		if ok {
			classes++
		}
	}
	if classes < 3 {
		return fmt.Errorf("password must contain at least three of uppercase letters, lowercase letters, digits and special characters")
	}
	return nil
}

const passwordHashPrefix = "bcrypt-sha256:"

// HashPassword writes the versioned format used by application settings.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword(passwordInput(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return passwordHashPrefix + string(hash), nil
}

// CheckPassword verifies versioned hashes and existing raw bcrypt credentials.
func CheckPassword(hash, password string) bool {
	if stored, ok := strings.CutPrefix(hash, passwordHashPrefix); ok {
		return bcrypt.CompareHashAndPassword([]byte(stored), passwordInput(password)) == nil
	}
	// Raw bcrypt credentials could only be created for inputs up to 72 bytes.
	return len(password) <= 72 && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// GenerateTemporaryPassword produces a random one-time password that satisfies
// ValidatePassword. It is returned to the platform admin exactly once.
func GenerateTemporaryPassword() (string, error) {
	const (
		lowers = "abcdefghjkmnpqrstuvwxyz"
		uppers = "ABCDEFGHJKMNPQRSTUVWXYZ"
		digits = "23456789"
		all    = lowers + uppers + digits
		length = 12
	)
	pick := func(set string) (byte, error) {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			return 0, err
		}
		return set[n.Int64()], nil
	}
	out := make([]byte, 0, length)
	for _, set := range []string{lowers, uppers, digits} {
		c, err := pick(set)
		if err != nil {
			return "", err
		}
		out = append(out, c)
	}
	for len(out) < length {
		c, err := pick(all)
		if err != nil {
			return "", err
		}
		out = append(out, c)
	}
	return string(out), nil
}

// StoreUserProvider is the PostgreSQL-backed UserProvider reading the user
// directory and password credentials from the tenancy store.
type StoreUserProvider struct {
	users tenant.UserStore
	creds tenant.CredentialStore
}

// ManagesLocalPasswords identifies the local directory used for atomic provisioning.
func (*StoreUserProvider) ManagesLocalPasswords() bool { return true }

// NewStoreUserProvider constructs the store-backed provider without I/O.
func NewStoreUserProvider(users tenant.UserStore, creds tenant.CredentialStore) *StoreUserProvider {
	return &StoreUserProvider{users: users, creds: creds}
}

func (p *StoreUserProvider) toUser(ctx context.Context, u *tenant.User) (*User, error) {
	tenantIDs, err := p.users.ListTenantIDsBySubject(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return &User{
		ID:                u.ID,
		Username:          u.Username,
		DisplayName:       u.DisplayName,
		Role:              u.PlatformRole,
		UsernameChangedAt: u.UsernameChangedAt,
		Disabled:          u.Status != tenant.UserStatusActive,
		TenantIDs:         tenantIDs,
	}, nil
}

// List returns every directory user.
func (p *StoreUserProvider) List(ctx context.Context) ([]User, error) {
	stored, err := p.users.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]User, 0, len(stored))
	for i := range stored {
		u, err := p.toUser(ctx, &stored[i])
		if err != nil {
			return nil, err
		}
		result = append(result, *u)
	}
	return result, nil
}

// Get accepts a stable subject ID or a directory username. IDs take precedence.
func (p *StoreUserProvider) Get(ctx context.Context, id string) (*User, error) {
	u, err := p.users.GetUserByID(ctx, id)
	if errors.Is(err, tenant.ErrNotFound) {
		u, err = p.users.GetUserByUsername(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	return p.toUser(ctx, u)
}

// Authenticate verifies the username and bcrypt password against the store.
// A denied login returns ErrInvalidCredentials so the caller can answer 401;
// a store failure is propagated unchanged so it is reported as unavailable
// instead of being disguised as a wrong password.
func (p *StoreUserProvider) Authenticate(ctx context.Context, username, password string) (*User, error) {
	u, err := p.users.GetUserByUsername(ctx, username)
	if err == nil && u.LoginTenantID != "" {
		return nil, ErrInvalidCredentials
	}
	return p.verifyDirectoryPassword(ctx, u, err, password)
}

// AuthenticateInTenant selects the identity by its active membership before verifying its password.
func (p *StoreUserProvider) AuthenticateInTenant(ctx context.Context, username, qualifier, password string) (*User, string, error) {
	u, tenantID, err := p.users.GetTenantLoginUser(ctx, username, qualifier)
	verified, err := p.verifyDirectoryPassword(ctx, u, err, password)
	if err != nil {
		return nil, "", err
	}
	return verified, tenantID, nil
}

func (p *StoreUserProvider) verifyDirectoryPassword(ctx context.Context, u *tenant.User, err error, password string) (*User, error) {
	if errors.Is(err, tenant.ErrNotFound) || errors.Is(err, tenant.ErrAmbiguousUsername) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if u.Status != tenant.UserStatusActive {
		return nil, ErrInvalidCredentials
	}
	cred, err := p.creds.GetCredential(ctx, u.ID)
	if errors.Is(err, tenant.ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if !CheckPassword(cred.PasswordHash, password) {
		return nil, ErrInvalidCredentials
	}
	result, err := p.toUser(ctx, u)
	if err != nil {
		return nil, err
	}
	result.MustChangePassword = cred.MustChangePassword
	return result, nil
}

// ValidatePasswordHash reports whether hash is stored in a supported form.
func ValidatePasswordHash(hash string) error {
	if strings.HasPrefix(hash, passwordHashPrefix) {
		if _, err := bcrypt.Cost([]byte(strings.TrimPrefix(hash, passwordHashPrefix))); err != nil {
			return fmt.Errorf("invalid application password hash")
		}
		return nil
	}
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return fmt.Errorf("unsupported application password hash")
	}
	return nil
}

// ValidateUsername enforces the account name rule: a leading letter followed by
// up to 30 letters, digits or underscores.
func ValidateUsername(username string) error {
	if username == "" || len(username) > 31 {
		return fmt.Errorf("username must start with a letter and be at most 31 characters")
	}
	for i, r := range username {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		digitOrUnderscore := (r >= '0' && r <= '9') || r == '_'
		if i == 0 && !letter {
			return fmt.Errorf("username must start with a letter")
		}
		if !letter && !digitOrUnderscore {
			return fmt.Errorf("username may only contain letters, digits and underscores")
		}
	}
	return nil
}
