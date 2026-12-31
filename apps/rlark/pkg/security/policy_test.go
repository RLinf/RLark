package security

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes/fake"
)

func TestCredentialLifecycle(t *testing.T) {
	t.Run("secret", func(t *testing.T) {
		exerciseCredential(t, NewSecretKeys(fake.NewSimpleClientset().CoreV1().Secrets("management")))
	})
	t.Run("postgres", func(t *testing.T) {
		s := postgresKeys(t)
		require.NoError(t, s.Initialize(t.Context(), defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, nil })))
		exerciseCredential(t, s)
	})
}

func exerciseCredential(t *testing.T, s KeyStore) {
	ctx := t.Context()
	const scope = "default"
	req := CreateKey{LoginName: "client:abc", PublicKey: testKey(t), ManagedBy: "custom", ManagerConfig: json.RawMessage(`{"extra":9223372036854775807,"version":"custom"}`)}
	first, err := s.Create(ctx, scope, req)
	require.NoError(t, err)
	req.PublicKey += " another comment"
	_, err = s.Create(ctx, scope, req)
	require.ErrorIs(t, err, ErrConflict)
	req.PublicKey = testKey(t)
	req.AccessPolicy.LoginPodSelector = &metav1.LabelSelector{}
	second, err := s.Create(ctx, scope, req)
	require.NoError(t, err)
	get := func(k *Key) *Key {
		got, err := s.GetPublicKey(ctx, scope, k.ID)
		require.NoError(t, err)
		require.JSONEq(t, string(k.ManagerConfig), string(got.ManagerConfig))
		return got
	}
	require.False(t, get(first).AccessPolicy.Allows(true, nil))
	require.True(t, get(second).AccessPolicy.Allows(true, nil))
	require.False(t, get(second).AccessPolicy.Allows(false, nil))
	material, _, _, _, err := ssh.ParseAuthorizedKey([]byte(second.PublicKey))
	require.NoError(t, err)
	id, err := s.Authenticate(ctx, scope, req.LoginName, material)
	require.NoError(t, err)
	require.Equal(t, second.ID, id)
	require.Nil(t, get(second).Status.LastAuthenticatedAt)
	at := time.Now().UTC().Truncate(time.Second)
	for _, i := range []int{0, -1, 0} {
		ip := "192.0.2.1"
		if i < 0 {
			ip = "::1"
		}
		require.NoError(t, s.RecordAuthentication(ctx, scope, id, second.Status.Fingerprint, at.Add(time.Duration(i)*time.Second), ip))
	}
	require.NoError(t, s.RecordAuthentication(ctx, scope, id, second.Status.Fingerprint, at, "::1"))
	observed := get(second)
	require.Equal(t, "192.0.2.1", observed.Status.LastAuthenticatedIP)
	require.True(t, at.Equal(*observed.Status.LastAuthenticatedAt))
	require.True(t, observed.UpdatedAt.Equal(second.UpdatedAt))
	require.Nil(t, get(first).Status.LastAuthenticatedAt)
	req.AccessPolicy.LoginPodSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "a"}}
	require.NoError(t, s.Update(ctx, scope, id, second.Version, req))
	require.ErrorIs(t, s.Update(ctx, scope, id, second.Version, first.Input()), ErrConflict)
	require.ErrorIs(t, s.DeletePublicKey(ctx, scope, id, second.Version), ErrConflict)
	current := get(second)
	require.False(t, current.AccessPolicy.Allows(true, nil))
	require.True(t, current.AccessPolicy.Allows(true, labels.Set{"app": "a"}))
	require.Equal(t, "192.0.2.1", current.Status.LastAuthenticatedIP)
	req.PublicKey = testKey(t)
	require.NoError(t, s.Update(ctx, scope, id, current.Version, req))
	require.NoError(t, s.RecordAuthentication(ctx, scope, id, second.Status.Fingerprint, at.Add(time.Hour), "::1"))
	current = get(second)
	require.Nil(t, current.Status.LastAuthenticatedAt)
	require.NoError(t, s.DeletePublicKey(ctx, scope, id, current.Version))
	require.NoError(t, s.RecordAuthentication(ctx, scope, id, current.Status.Fingerprint, at.Add(time.Hour), "::1"))
	_, err = s.GetPublicKey(ctx, scope, id)
	require.ErrorIs(t, err, ErrNotFound)
	req.AccessPolicy.ForwardPodSelector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "app", Operator: "bad"}}}
	_, err = s.Create(ctx, scope, req)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestConcurrentPostgresUsage(t *testing.T) {
	s := postgresKeys(t)
	ctx := t.Context()
	require.NoError(t, s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, nil })))
	k, err := s.Create(ctx, "default", CreateKey{LoginName: "device", PublicKey: testKey(t)})
	require.NoError(t, err)
	var wg sync.WaitGroup
	at := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip := "::1"
			if i == 9 {
				ip = "192.0.2.2"
			}
			if err := s.RecordAuthentication(ctx, "default", k.ID, k.Status.Fingerprint, at.Add(time.Duration(i)*time.Second), ip); err != nil {
				t.Error(err)
			}
		}()
	}
	require.NoError(t, s.Update(ctx, "default", k.ID, k.Version, k.Input()))
	wg.Wait()
	got, err := s.GetPublicKey(ctx, "default", k.ID)
	require.NoError(t, err)
	require.Equal(t, "192.0.2.2", got.Status.LastAuthenticatedIP)
	require.True(t, got.Status.LastAuthenticatedAt.Equal(at.Add(9*time.Second)))
}

func TestPersonalMigrationRetainsOnlyVerifiedBindings(t *testing.T) {
	s := postgresKeys(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `CREATE TABLE ssh_user_keys(id BIGSERIAL PRIMARY KEY,tenant_id text NOT NULL DEFAULT 'default',"user" text UNIQUE NOT NULL,owner_id text NOT NULL,key_name text NOT NULL,public_key text NOT NULL,added_at timestamptz NOT NULL DEFAULT now(),notes text)`)
	require.NoError(t, err)
	for _, alias := range []string{"first", "second", "unverified"} {
		owner := "u-1"
		if alias == "unverified" {
			owner = ""
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO ssh_user_keys("user",owner_id,key_name,public_key) VALUES(?,?,?,?)`, alias, owner, alias, testKey(t))
		require.NoError(t, err)
	}
	for range 2 {
		require.NoError(t, s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, nil })))
		page, err := s.ListPublicKeys(ctx, "default", "account:u-1", 10, 0)
		require.NoError(t, err)
		require.Len(t, page.Items, 2)
		for i, k := range page.Items {
			require.Equal(t, []string{"sk-1", "sk-2"}[i], k.ID)
			require.Equal(t, "rlark-gateway", k.ManagedBy)
			require.Contains(t, string(k.ManagerConfig), "u-1")
			require.Nil(t, k.Status.LastAuthenticatedAt)
			require.NotEmpty(t, k.Status.Fingerprint)
			require.False(t, k.AccessPolicy.Allows(true, nil))
		}
		k, err := s.GetPublicKey(ctx, "default", "sk-3")
		require.NoError(t, err)
		require.Equal(t, "legacy-unverified", k.ManagedBy)
		require.False(t, k.AccessPolicy.Allows(true, nil))
	}
}
