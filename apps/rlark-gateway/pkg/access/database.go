package access

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
)

// ErrInvalidCredentials distinguishes a denied login from an unavailable store.
var ErrInvalidCredentials = errors.New("invalid credentials")

// Credential is an identity and a password hash. Never serialize it in HTTP responses.
type Credential struct {
	User
	PasswordHash string `json:"-"`
}

// FixedCredentials constructs only the two supported identities from password settings.
func FixedCredentials(hashes map[string]string) ([]Credential, error) {
	if len(hashes) != 2 {
		return nil, fmt.Errorf("both fixed-account password hashes are required")
	}
	credentials := []Credential{
		{User: User{ID: "admin", Username: "admin", DisplayName: "Administrator", Role: "admin", TenantIDs: []string{tenant.DefaultID}}, PasswordHash: hashes["admin"]},
		{User: User{ID: "user", Username: "user", DisplayName: "User", Role: "user", TenantIDs: []string{tenant.DefaultID}}, PasswordHash: hashes["user"]},
	}
	for _, credential := range credentials {
		if err := ValidateCredential(credential); err != nil {
			return nil, err
		}
	}
	return credentials, nil
}

// CredentialReader is the default identity module's database boundary.
type CredentialReader interface {
	ListCredentials(context.Context) ([]Credential, error)
}

type databaseUserProvider struct{ reader CredentialReader }

// NewDatabaseUserProvider constructs a provider without database I/O.
func NewDatabaseUserProvider(reader CredentialReader) UserProvider {
	return databaseUserProvider{reader: reader}
}

// ValidateCredential rejects corrupt or unsupported account records without revealing hashes.
func ValidateCredential(c Credential) error {
	if c.ID == "" || c.Username == "" || (c.Role != "admin" && c.Role != "user") || len(c.TenantIDs) == 0 {
		return fmt.Errorf("invalid application identity")
	}
	if !strings.HasPrefix(c.PasswordHash, "bcrypt-sha256:") {
		return fmt.Errorf("unsupported application password hash")
	}
	if _, err := bcrypt.Cost([]byte(strings.TrimPrefix(c.PasswordHash, "bcrypt-sha256:"))); err != nil {
		return fmt.Errorf("invalid application password hash")
	}
	return nil
}

// ImportSecretCredentials preserves the two legacy identities and hashes their
// passwords. Passwords are trimmed as in the old provider. SHA-256 followed by
// bcrypt preserves passwords longer than bcrypt's 72-byte input limit.
func ImportSecretCredentials(ctx context.Context, secret *corev1.Secret) ([]Credential, error) {
	if secret == nil {
		return nil, fmt.Errorf("legacy UI auth Secret is required")
	}
	if secret.Type != "" && secret.Type != corev1.SecretTypeOpaque {
		return nil, fmt.Errorf("legacy UI auth Secret has an unexpected type")
	}
	users := []Credential{
		{User: User{ID: "admin", Username: "admin", DisplayName: "Administrator", Role: "admin", TenantIDs: []string{tenant.DefaultID}}},
		{User: User{ID: "user", Username: "user", DisplayName: "User", Role: "user", TenantIDs: []string{tenant.DefaultID}}},
	}
	for i, key := range []string{common.UIAuthAdminPasswordKey, common.UIAuthUserPasswordKey} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		password := strings.TrimSpace(string(secret.Data[key]))
		if password == "" {
			return nil, fmt.Errorf("legacy UI auth Secret has an empty %s", key)
		}
		hash, err := bcrypt.GenerateFromPassword(passwordInput(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("cannot hash legacy %s: %w", key, err)
		}
		users[i].PasswordHash = "bcrypt-sha256:" + string(hash)
	}
	return users, ctx.Err()
}

func passwordInput(password string) []byte {
	digest := sha256.Sum256([]byte(password))
	return []byte(base64.StdEncoding.EncodeToString(digest[:]))
}

func (p databaseUserProvider) List(ctx context.Context) ([]User, error) {
	credentials, err := p.reader.ListCredentials(ctx)
	if err != nil {
		return nil, err
	}
	users := make([]User, 0, len(credentials))
	for _, credential := range credentials {
		users = append(users, credential.User)
	}
	return users, nil
}

func (p databaseUserProvider) Get(ctx context.Context, id string) (*User, error) {
	users, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		if user.ID == id {
			return &user, nil
		}
	}
	return nil, fmt.Errorf("user %q not found", id)
}

func (p databaseUserProvider) Authenticate(ctx context.Context, username, password string) (*User, error) {
	credentials, err := p.reader.ListCredentials(ctx)
	if err != nil {
		return nil, err
	}
	for _, credential := range credentials {
		if credential.Username == username {
			if err := ValidateCredential(credential); err != nil {
				return nil, err
			}
			if bcrypt.CompareHashAndPassword([]byte(strings.TrimPrefix(credential.PasswordHash, "bcrypt-sha256:")), passwordInput(password)) != nil {
				return nil, ErrInvalidCredentials
			}
			user := credential.User
			return &user, nil
		}
	}
	return nil, ErrInvalidCredentials
}
