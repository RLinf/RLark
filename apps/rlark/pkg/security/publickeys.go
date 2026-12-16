package security

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSHSubject identifies the existing RLark SSH principal, not a Gateway account.
type SSHSubject struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}
type PublicKey struct {
	ID          string     `json:"id"`
	Subject     SSHSubject `json:"subject"`
	PublicKey   string     `json:"publicKey"`
	Algorithm   string     `json:"algorithm"`
	Fingerprint string     `json:"fingerprint"`
	CreatedAt   time.Time  `json:"createdAt"`
	Notes       string     `json:"notes,omitempty"`
}
type PublicKeyCreate struct {
	Subject   SSHSubject `json:"subject"`
	PublicKey string     `json:"publicKey"`
	Notes     string     `json:"notes,omitempty"`
}
type PublicKeyPage struct {
	Items   []PublicKey `json:"items"`
	Total   int         `json:"total"`
	Limit   int         `json:"limit"`
	Offset  int         `json:"offset"`
	HasMore bool        `json:"hasMore"`
}

func PublicKeyView(key Key) (PublicKey, error) {
	parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key.PublicKey))
	if err != nil {
		return PublicKey{}, fmt.Errorf("decode registered public key: %w", err)
	}
	return PublicKey{ID: key.ID, Subject: SSHSubject{Kind: "ssh-user", Name: key.User}, PublicKey: key.PublicKey, Algorithm: parsed.Type(), Fingerprint: ssh.FingerprintSHA256(parsed), CreatedAt: key.AddedAt, Notes: key.Notes}, nil
}
func (req PublicKeyCreate) LegacyInput() (CreateKey, error) {
	if req.Subject.Kind != "ssh-user" {
		return CreateKey{}, ErrInvalid
	}
	return ValidateCreate(CreateKey{User: req.Subject.Name, PublicKey: req.PublicKey, Notes: req.Notes})
}
func stableKeyID(id string) (int64, error) {
	if !strings.HasPrefix(id, "sk-") {
		return 0, ErrInvalid
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "sk-"), 10, 64)
	if err != nil || n <= 0 || fmt.Sprintf("sk-%d", n) != id {
		return 0, ErrInvalid
	}
	return n, nil
}

// PublicKeyStore is the resource API; legacy indices stay outside this contract.
type PublicKeyStore interface {
	ListPublicKeys(context.Context, string, int, int) (*PublicKeyPage, error)
	GetPublicKey(context.Context, string) (*PublicKey, error)
	DeletePublicKey(context.Context, string) error
}
