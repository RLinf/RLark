// Package security owns the core SSH key contract and legacy import validation.
package security

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
)

// Domain errors are mapped at HTTP boundaries without exposing storage details.
var (
	ErrCatalog  = errors.New("SSH catalog unavailable")
	ErrInvalid  = errors.New("invalid SSH key")
	ErrConflict = errors.New("SSH key conflict")
	ErrNotFound = errors.New("SSH key not found")
)

// NormalizeKey validates one bare OpenSSH key and preserves its comment. Options and certificates
// are rejected rather than silently discarding restrictions or granting access.
func NormalizeKey(raw string) (string, error) {
	if strings.ContainsAny(strings.TrimSpace(raw), "\r\n") {
		return "", ErrInvalid
	}
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(raw)))
	if err != nil || len(options) != 0 || len(strings.TrimSpace(string(rest))) != 0 {
		return "", ErrInvalid
	}
	if _, ok := key.(*ssh.Certificate); ok {
		return "", ErrInvalid
	}
	return strings.TrimSpace(raw), nil
}

// keyIdentity ignores textual formatting and comments for duplicate detection.
func keyIdentity(raw string) (string, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil {
		return "", err
	}
	return string(key.Marshal()), nil
}

// LegacyKeys reads old per-user lines and timestamp annotations without mutation.
// Missing timestamps retain Secret creation time. Malformed or misaligned
// annotations and ambiguous duplicate keys block import instead of losing data.
func LegacyKeys(secret *corev1.Secret) ([]Key, error) {
	result := []Key{}
	if secret == nil {
		return result, nil
	}
	if secret.Type != "" && secret.Type != corev1.SecretTypeOpaque {
		return nil, fmt.Errorf("legacy SSH key Secret type: %w", ErrInvalid)
	}
	users := make([]string, 0, len(secret.Data))
	for user := range secret.Data {
		users = append(users, user)
	}
	sort.Strings(users)
	seen := map[string]bool{}
	for _, user := range users {
		lines := []string{}
		for _, line := range strings.Split(string(secret.Data[user]), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, strings.TrimSpace(line))
			}
		}
		var timestamps []string
		if raw, ok := secret.Annotations["rlark.io/ssh-key-added-at."+user]; ok && raw != "" {
			if err := json.Unmarshal([]byte(raw), &timestamps); err != nil || len(timestamps) != len(lines) {
				return nil, fmt.Errorf("legacy SSH timestamps for user %q: %w", user, ErrInvalid)
			}
		}
		for index, line := range lines {
			req, err := ValidateCreate(CreateKey{LoginName: user, PublicKey: line})
			if err != nil || req.LoginName != user {
				return nil, fmt.Errorf("legacy SSH key for user %q: %w", user, ErrInvalid)
			}
			identity, err := keyIdentity(req.PublicKey)
			if err != nil {
				return nil, ErrInvalid
			}
			if seen[identity] {
				return nil, fmt.Errorf("duplicate legacy SSH key: %w", ErrConflict)
			}
			seen[identity] = true
			addedAt := secret.CreationTimestamp.Time
			if timestamps != nil {
				addedAt, err = time.Parse(time.RFC3339, timestamps[index])
				if err != nil {
					return nil, fmt.Errorf("legacy SSH timestamp for user %q: %w", user, ErrInvalid)
				}
			}
			k, err := legacyKey(fmt.Sprintf("%s-%d", user, index), user, "", "", "", req.PublicKey, addedAt)
			if err != nil {
				return nil, err
			}
			result = append(result, k)
		}
	}
	return result, nil
}
