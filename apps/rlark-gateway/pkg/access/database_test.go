package access

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
)

type credentialFixture struct {
	users []Credential
	err   error
}

func (f credentialFixture) ListCredentials(context.Context) ([]Credential, error) {
	return f.users, f.err
}

func TestImportSecretCredentialsAndDatabaseProvider(t *testing.T) {
	secret := &corev1.Secret{Data: map[string][]byte{common.UIAuthAdminPasswordKey: []byte(" admin-secret "), common.UIAuthUserPasswordKey: []byte("user-secret")}}
	users, err := ImportSecretCredentials(context.Background(), secret)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].ID != "u-admin" || users[1].ID != "u-user" {
		t.Fatal("legacy identities changed")
	}
	if len(users[0].TenantIDs) != 0 || len(users[1].TenantIDs) != 1 || users[1].TenantIDs[0] != "default" {
		t.Fatal("unexpected imported tenant assignments")
	}
	provider := NewDatabaseUserProvider(credentialFixture{users: users})
	for username, password := range map[string]string{"admin": "admin-secret", "user": "user-secret"} {
		user, err := provider.Authenticate(context.Background(), username, password)
		if err != nil || user.Username != username {
			t.Fatalf("legacy login did not survive migration: %v", err)
		}
	}
	for _, username := range []string{"user", "unknown"} {
		if _, err := provider.Authenticate(context.Background(), username, "wrong"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected rejected login, got %v", err)
		}
	}
	public, err := provider.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "$2") {
		t.Fatal("public identities leak password data")
	}
	credentialJSON, err := json.Marshal(users)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(credentialJSON), "PasswordHash") || strings.Contains(string(credentialJSON), "$2") {
		t.Fatal("credential serialization leaks hashes")
	}
	if string(secret.Data[common.UIAuthAdminPasswordKey]) != " admin-secret " {
		t.Fatal("migration mutated the legacy Secret")
	}
}

func TestImportSecretCredentialsRejectsInvalidDataAndCancellation(t *testing.T) {
	for _, password := range []string{"", "   "} {
		secret := &corev1.Secret{Data: map[string][]byte{common.UIAuthAdminPasswordKey: []byte(password), common.UIAuthUserPasswordKey: []byte("user")}}
		if _, err := ImportSecretCredentials(context.Background(), secret); err == nil {
			t.Fatal("invalid legacy password did not block migration")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ImportSecretCredentials(ctx, &corev1.Secret{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if _, err := ImportSecretCredentials(context.Background(), nil); err == nil {
		t.Fatal("missing auth Secret accepted")
	}
}

func TestLongLegacyPasswordSurvivesMigration(t *testing.T) {
	password := strings.Repeat("long-password", 20)
	secret := &corev1.Secret{Data: map[string][]byte{common.UIAuthAdminPasswordKey: []byte(password), common.UIAuthUserPasswordKey: []byte("user-secret")}}
	users, err := ImportSecretCredentials(context.Background(), secret)
	if err != nil {
		t.Fatal(err)
	}
	p := NewDatabaseUserProvider(credentialFixture{users: users})
	if _, err := p.Authenticate(context.Background(), "admin", password); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Authenticate(context.Background(), "admin", password[:72]); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("truncated password authenticated")
	}
}

func TestDatabaseIdentityFailureIsNotAnInvalidPassword(t *testing.T) {
	unavailable := errors.New("database unavailable")
	p := NewDatabaseUserProvider(credentialFixture{err: unavailable})
	if _, err := p.Authenticate(context.Background(), "user", "password"); !errors.Is(err, unavailable) || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("store failure misclassified: %v", err)
	}
	if _, err := p.List(context.Background()); !errors.Is(err, unavailable) {
		t.Fatal(err)
	}
	if _, err := p.Get(context.Background(), "user"); !errors.Is(err, unavailable) {
		t.Fatal(err)
	}
}
