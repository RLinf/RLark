package security

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// SSHAccessPolicy keeps login and ordinary port forwarding independent.
// A nil selector denies. An explicitly empty selector matches the whole tenant.
type SSHAccessPolicy struct {
	LoginPodSelector   *metav1.LabelSelector `json:"loginPodSelector,omitempty"`
	ForwardPodSelector *metav1.LabelSelector `json:"forwardPodSelector,omitempty"`
}

// Allows checks a verified target in the credential's tenant.
func (p SSHAccessPolicy) Allows(login bool, target labels.Set) bool {
	selector := p.ForwardPodSelector
	if login {
		selector = p.LoginPodSelector
	}
	if selector == nil {
		return false
	}
	s, err := metav1.LabelSelectorAsSelector(selector)
	return err == nil && s.Matches(target)
}

// SSHKeyStatus describes key material and successful bastion authentication only.
type SSHKeyStatus struct {
	Fingerprint         string     `json:"fingerprint"`
	KeyType             string     `json:"keyType"`
	LastAuthenticatedAt *time.Time `json:"lastAuthenticatedAt,omitempty"`
	LastAuthenticatedIP string     `json:"lastAuthenticatedIP,omitempty"`
}

// CreateKey contains all manager-writable fields. ManagerRef is an optional
// opaque uniqueness constraint scoped to the tenant, manager and login.
type CreateKey struct {
	LoginName     string          `json:"loginName"`
	PublicKey     string          `json:"publicKey"`
	ManagedBy     string          `json:"managedBy,omitempty"`
	ManagerRef    string          `json:"managerRef,omitempty"`
	ManagerConfig json.RawMessage `json:"managerConfig,omitempty"`
	AccessPolicy  SSHAccessPolicy `json:"accessPolicy"`
}

// Key is a single tenant credential. Version fences configuration changes,
// including deletion. Authentication observations leave the version unchanged.
type Key struct {
	ID            string          `json:"id"`
	TenantID      string          `json:"tenantID"`
	Version       string          `json:"version"`
	LoginName     string          `json:"loginName"`
	PublicKey     string          `json:"publicKey"`
	ManagedBy     string          `json:"managedBy,omitempty"`
	ManagerRef    string          `json:"managerRef,omitempty"`
	ManagerConfig json.RawMessage `json:"managerConfig,omitempty"`
	AccessPolicy  SSHAccessPolicy `json:"accessPolicy"`
	CreatedAt     time.Time       `json:"createdAt"`
	UpdatedAt     time.Time       `json:"updatedAt"`
	Status        SSHKeyStatus    `json:"status"`
}

// Input returns only writable fields for a conditional replacement.
func (k Key) Input() CreateKey {
	return CreateKey{LoginName: k.LoginName, PublicKey: k.PublicKey, ManagedBy: k.ManagedBy, ManagerRef: k.ManagerRef, ManagerConfig: k.ManagerConfig, AccessPolicy: k.AccessPolicy}
}

type PublicKeyPage struct {
	Items   []Key `json:"items"`
	Total   int   `json:"total"`
	Limit   int   `json:"limit"`
	Offset  int   `json:"offset"`
	HasMore bool  `json:"hasMore"`
}

// KeyStore implements the same conditional operations for either backend.
type KeyStore interface {
	ListPublicKeys(ctx context.Context, tenantID, login string, limit, offset int) (*PublicKeyPage, error)
	GetPublicKey(ctx context.Context, tenantID, id string) (*Key, error)
	Create(ctx context.Context, tenantID string, req CreateKey) (*Key, error)
	Update(ctx context.Context, tenantID, id, version string, req CreateKey) error
	DeletePublicKey(ctx context.Context, tenantID, id, version string) error
	Authenticate(ctx context.Context, tenantID, login string, key ssh.PublicKey) (string, error)
	RecordAuthentication(ctx context.Context, tenantID, id, fingerprint string, at time.Time, ip string) error
}

// ValidLogin checks only the transport grammar. Login names are opaque to Core.
func ValidLogin(s string) bool {
	return s != "" && len(s) <= 256 && utf8.ValidString(s) && !strings.Contains(s, "@") && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

// ValidateCreate checks both selectors even when only one operation is enabled.
func ValidateCreate(input CreateKey) (CreateKey, error) {
	if !ValidLogin(input.LoginName) || len(input.ManagerRef) > 512 || len(input.ManagedBy) > 256 || len(input.ManagerConfig) > 16384 || (len(input.ManagerConfig) > 0 && !json.Valid(input.ManagerConfig)) {
		return input, ErrInvalid
	}
	for _, s := range []*metav1.LabelSelector{input.AccessPolicy.LoginPodSelector, input.AccessPolicy.ForwardPodSelector} {
		if s != nil {
			if _, err := metav1.LabelSelectorAsSelector(s); err != nil {
				return input, ErrInvalid
			}
		}
	}
	var err error
	input.PublicKey, err = NormalizeKey(input.PublicKey)
	return input, err
}

func buildKey(scope, id string, input CreateKey, now time.Time) (*Key, error) {
	input, err := ValidateCreate(input)
	if err != nil || !tenant.ValidID(scope) {
		return nil, ErrInvalid
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(input.PublicKey))
	if err != nil {
		return nil, ErrInvalid
	}
	return &Key{ID: id, TenantID: scope, Version: uuid.NewString(), LoginName: input.LoginName, PublicKey: input.PublicKey, ManagedBy: input.ManagedBy, ManagerRef: input.ManagerRef, ManagerConfig: input.ManagerConfig, AccessPolicy: input.AccessPolicy, CreatedAt: now.UTC(), UpdatedAt: now.UTC(), Status: SSHKeyStatus{Fingerprint: ssh.FingerprintSHA256(pk), KeyType: pk.Type()}}, nil
}

func replaceKey(current Key, version string, input CreateKey) (*Key, error) {
	if version == "" || current.Version != version {
		return nil, ErrConflict
	}
	next, err := buildKey(current.TenantID, current.ID, input, time.Now())
	if err != nil {
		return nil, err
	}
	next.CreatedAt = current.CreatedAt
	if next.Status.Fingerprint == current.Status.Fingerprint {
		next.Status = current.Status
	}
	return next, nil
}

func conflicts(a, b Key) bool {
	return a.Status.Fingerprint == b.Status.Fingerprint || (a.ManagerRef != "" && a.ManagedBy == b.ManagedBy && a.LoginName == b.LoginName && a.ManagerRef == b.ManagerRef)
}

// AuthorizedKeyLabel is synthesized for the authenticated key at evaluation.
// A label with this name from a Pod or template is never authoritative.
const AuthorizedKeyLabel = "ssh.rlark.io/authorized-key"
