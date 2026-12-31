package access

import (
	"context"
	"crypto/subtle"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// User is the Gateway identity view. With a tenancy store, memberships come
// from that store and TenantIDs cannot grant access.
type User struct {
	ID          string   `json:"id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"displayName"`
	Role        string   `json:"role"`
	TenantIDs   []string `json:"tenantIDs"`
	// UsernameChangedAt applies to both global and tenant-local renames.
	UsernameChangedAt *time.Time `json:"-"`
	// Disabled prevents sign-in and invalidates existing sessions. Providers
	// may also reject a disabled subject with ErrInvalidCredentials.
	Disabled bool `json:"-"`
	// MustChangePassword marks a user who must change a temporary password
	// before using the platform. Never serialized to clients directly.
	MustChangePassword bool `json:"-"`
}

// UserProvider is the built-in identity source contract. Deployments extend the
// Gateway through UserSystemProvider instead; this interface remains so the
// Secret- and database-backed sources can keep their implementation.
type UserProvider interface {
	List(context.Context) ([]User, error)
	Get(context.Context, string) (*User, error)
	Authenticate(context.Context, string, string) (*User, error)
}

type authenticatedUser struct {
	User
	password string
}

type secretUserProvider struct {
	client    kubernetes.Interface
	namespace string
}

// NewSecretUserProvider creates the existing two-account provider without I/O.
func NewSecretUserProvider(client kubernetes.Interface, namespace string) UserProvider {
	return secretUserProvider{client: client, namespace: namespace}
}

func (p secretUserProvider) users(ctx context.Context) ([]authenticatedUser, error) {
	secret, err := p.client.CoreV1().Secrets(p.namespace).Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return []authenticatedUser{
		{User: User{ID: tenant.ReservedAdminUserID, Username: "admin", DisplayName: "Administrator", Role: "admin", TenantIDs: []string{}}, password: strings.TrimSpace(string(secret.Data[common.UIAuthAdminPasswordKey]))},
		{User: User{ID: tenant.ReservedUserUserID, Username: "user", DisplayName: "User", Role: "user", TenantIDs: []string{tenant.DefaultID}}, password: strings.TrimSpace(string(secret.Data[common.UIAuthUserPasswordKey]))},
	}, nil
}

func (p secretUserProvider) List(ctx context.Context) ([]User, error) {
	stored, err := p.users(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]User, 0, len(stored))
	for _, entry := range stored {
		result = append(result, entry.User)
	}
	return result, nil
}

func (p secretUserProvider) Get(ctx context.Context, id string) (*User, error) {
	users, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range users {
		if users[i].ID == id {
			return &users[i], nil
		}
	}
	return nil, fmt.Errorf("user %q not found", id)
}

func (p secretUserProvider) Authenticate(ctx context.Context, username, password string) (*User, error) {
	users, err := p.users(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range users {
		if entry.Username == username && subtle.ConstantTimeCompare([]byte(password), []byte(entry.password)) == 1 {
			result := entry.User
			return &result, nil
		}
	}
	return nil, ErrInvalidCredentials
}

// AuthenticateInTenant preserves qualified login for the built-in default workspace.
func (p secretUserProvider) AuthenticateInTenant(ctx context.Context, username, qualifier, password string) (*User, string, error) {
	if qualifier != tenant.DefaultID && qualifier != "Default" {
		return nil, "", ErrInvalidCredentials
	}
	u, err := p.Authenticate(ctx, username, password)
	if err != nil {
		return nil, "", err
	}
	if u.Role == "admin" {
		return nil, "", ErrInvalidCredentials
	}
	return u, tenant.DefaultID, nil
}

// LoadSigningKey reads and copies the startup JWT key from the UI auth Secret.
func LoadSigningKey(ctx context.Context, client kubernetes.Interface, namespace string) ([]byte, error) {
	secret, err := client.CoreV1().Secrets(namespace).Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	key := secret.Data[common.UIAuthJWTSigningKey]
	if len(key) < 32 {
		return nil, fmt.Errorf("%s must contain at least 32 bytes", common.UIAuthJWTSigningKey)
	}
	return append([]byte(nil), key...), nil
}
