package security

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
)

const (
	personalKeysAnnotation = "rlark.io/personal-ssh-keys.v1"
	catalogAnnotation      = "rlark.io/ssh-keys.v2"
)

// SecretKeys uses the Secret resourceVersion as an atomic compare-and-swap.
type SecretKeys struct{ secrets typedcorev1.SecretInterface }

func NewSecretKeys(secrets typedcorev1.SecretInterface) *SecretKeys { return &SecretKeys{secrets} }

func secretKeys(secret *corev1.Secret, scope string) ([]Key, error) {
	if err := ValidateSSHKeySecret(secret, scope); err != nil {
		return nil, err
	}
	keys := []Key{}
	if raw, ok := secret.Annotations[catalogAnnotation]; ok {
		if len(secret.Data) != 0 || secret.Annotations[personalKeysAnnotation] != "" {
			return nil, ErrConflict
		}
		d := json.NewDecoder(strings.NewReader(raw))
		d.DisallowUnknownFields()
		if !json.Valid([]byte(raw)) || d.Decode(&keys) != nil || keys == nil {
			return nil, ErrInvalid
		}
	} else {
		var err error
		keys, err = LegacyKeys(secret)
		if err != nil {
			return nil, err
		}
		if raw := secret.Annotations[personalKeysAnnotation]; raw != "" {
			var old []struct {
				ID        string    `json:"id"`
				OwnerID   string    `json:"ownerId"`
				Name      string    `json:"name"`
				User      string    `json:"user"`
				PublicKey string    `json:"public_key"`
				AddedAt   time.Time `json:"added_at"`
				Notes     string    `json:"notes"`
			}
			if json.Unmarshal([]byte(raw), &old) != nil {
				return nil, ErrInvalid
			}
			for _, v := range old {
				if v.User != "" || v.ID == "" {
					return nil, ErrInvalid
				}
				k, err := legacyKey(v.ID, v.User, v.OwnerID, v.Name, v.Notes, v.PublicKey, v.AddedAt)
				if err != nil {
					return nil, err
				}
				keys = append(keys, k)
			}
		}
		for i := range keys {
			keys[i].TenantID = scope
		}
	}
	for i, k := range keys {
		parsed, err := buildKey(scope, k.ID, k.Input(), k.CreatedAt)
		if err != nil || k.TenantID != scope || k.ID == "" || k.Version == "" || parsed.Status.Fingerprint != k.Status.Fingerprint || parsed.Status.KeyType != k.Status.KeyType {
			return nil, ErrInvalid
		}
		for _, other := range keys[:i] {
			if k.ID == other.ID || conflicts(k, other) {
				return nil, ErrConflict
			}
		}
	}
	return keys, nil
}

func (s *SecretKeys) read(ctx context.Context, scope string) (*corev1.Secret, []Key, error) {
	name, err := SSHKeySecretName(scope)
	if err != nil {
		return nil, nil, err
	}
	secret, err := s.secrets.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, []Key{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	keys, err := secretKeys(secret, scope)
	if err != nil {
		return nil, nil, errors.Join(ErrCatalog, err)
	}
	return secret, keys, nil
}

var errUnchanged = errors.New("no SSH key changes")

func (s *SecretKeys) mutate(ctx context.Context, scope string, f func([]Key) ([]Key, error)) error {
	return retry.OnError(retry.DefaultRetry, func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }, func() error {
		sec, keys, err := s.read(ctx, scope)
		if err != nil {
			return err
		}
		keys, err = f(keys)
		if errors.Is(err, errUnchanged) {
			return nil
		}
		if err != nil {
			return err
		}
		raw, err := json.Marshal(keys)
		if err != nil {
			return err
		}
		create := sec == nil
		if create {
			name, err := SSHKeySecretName(scope)
			if err != nil {
				return err
			}
			sec = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{tenant.IDLabel: scope, SSHKeyStoreLabel: "true"}}}
		}
		if sec.Annotations == nil {
			sec.Annotations = map[string]string{}
		}
		delete(sec.Annotations, personalKeysAnnotation)
		sec.Data = nil
		sec.Annotations[catalogAnnotation] = string(raw)
		if create {
			_, err = s.secrets.Create(ctx, sec, metav1.CreateOptions{})
		} else {
			_, err = s.secrets.Update(ctx, sec, metav1.UpdateOptions{})
		}
		return err
	})
}

func (s *SecretKeys) ListPublicKeys(ctx context.Context, scope, login string, limit, offset int) (*PublicKeyPage, error) {
	if limit < 1 || limit > 500 || offset < 0 {
		return nil, ErrInvalid
	}
	_, keys, err := s.read(ctx, scope)
	if err != nil {
		return nil, err
	}
	p := &PublicKeyPage{Items: []Key{}, Limit: limit, Offset: offset}
	for _, k := range keys {
		if login != "" && k.LoginName != login {
			continue
		}
		if p.Total >= offset && len(p.Items) < limit {
			p.Items = append(p.Items, k)
		}
		p.Total++
	}
	p.HasMore = offset < p.Total-len(p.Items)
	return p, nil
}

func (s *SecretKeys) GetPublicKey(ctx context.Context, scope, id string) (*Key, error) {
	_, keys, err := s.read(ctx, scope)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.ID == id {
			return &k, nil
		}
	}
	return nil, ErrNotFound
}

func (s *SecretKeys) Create(ctx context.Context, scope string, input CreateKey) (*Key, error) {
	k, err := buildKey(scope, "sk-"+uuid.NewString(), input, time.Now())
	if err != nil {
		return nil, err
	}
	err = s.mutate(ctx, scope, func(keys []Key) ([]Key, error) {
		for _, v := range keys {
			if conflicts(*k, v) {
				return nil, ErrConflict
			}
		}
		return append(keys, *k), nil
	})
	return k, err
}

func (s *SecretKeys) Update(ctx context.Context, scope, id, version string, input CreateKey) error {
	return s.mutate(ctx, scope, func(keys []Key) ([]Key, error) {
		for i, k := range keys {
			if k.ID != id {
				continue
			}
			v, err := replaceKey(k, version, input)
			if err != nil {
				return nil, err
			}
			for _, other := range keys {
				if other.ID != id && conflicts(*v, other) {
					return nil, ErrConflict
				}
			}
			keys[i] = *v
			return keys, nil
		}
		return nil, ErrNotFound
	})
}

func (s *SecretKeys) DeletePublicKey(ctx context.Context, scope, id, version string) error {
	return s.mutate(ctx, scope, func(keys []Key) ([]Key, error) {
		for i, k := range keys {
			if k.ID == id {
				if version != k.Version {
					return nil, ErrConflict
				}
				return append(keys[:i], keys[i+1:]...), nil
			}
		}
		return nil, ErrNotFound
	})
}

func matchKey(keys []Key, login string, key ssh.PublicKey) (string, error) {
	if !ValidLogin(login) || key == nil {
		return "", ErrInvalid
	}
	for _, k := range keys {
		if k.LoginName != login {
			continue
		}
		pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k.PublicKey))
		if err != nil {
			return "", ErrInvalid
		}
		if bytes.Equal(pk.Marshal(), key.Marshal()) {
			return k.ID, nil
		}
	}
	return "", nil
}

func (s *SecretKeys) Authenticate(ctx context.Context, scope, login string, key ssh.PublicKey) (string, error) {
	_, keys, err := s.read(ctx, scope)
	if err != nil {
		return "", err
	}
	return matchKey(keys, login, key)
}

func (s *SecretKeys) RecordAuthentication(ctx context.Context, scope, id, fp string, at time.Time, ip string) error {
	if net.ParseIP(ip) == nil || at.IsZero() {
		return ErrInvalid
	}
	at = at.UTC()
	return s.mutate(ctx, scope, func(keys []Key) ([]Key, error) {
		for i, k := range keys {
			if k.ID == id && k.Status.Fingerprint == fp && (k.Status.LastAuthenticatedAt == nil || at.After(*k.Status.LastAuthenticatedAt)) {
				keys[i].Status.LastAuthenticatedAt = &at
				keys[i].Status.LastAuthenticatedIP = ip
				return keys, nil
			}
		}
		return nil, errUnchanged
	})
}
