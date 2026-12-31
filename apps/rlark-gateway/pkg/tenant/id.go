package tenant

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// Business identifier prefixes. All business identifiers are generated
// server-side as "<prefix>" + 16 lowercase hexadecimal characters, matching
// the existing Job naming convention. Callers must never accept
// client-provided identifiers.
const (
	// DomainIDPrefix identifies a business network domain.
	DomainIDPrefix = "dm-"
	// TenantIDPrefix prefixes tenant identifiers, e.g. "te-e55f134d72aa4da6".
	TenantIDPrefix = "te-"
	// UserIDPrefix prefixes user identifiers, e.g. "u-9c1a7f30b8e24d51".
	UserIDPrefix = "u-"
	// ServiceAccountIDPrefix prefixes service-account identifiers.
	ServiceAccountIDPrefix = "sa-"
	// MembershipIDPrefix prefixes membership identifiers.
	MembershipIDPrefix = "m-"
)

// Reserved subject identifiers mapped from the legacy Secret-based accounts.
// They never result from random generation.
const (
	ReservedAdminUserID = "u-admin"
	ReservedUserUserID  = "u-user"
)

// CanonicalCreatorID resolves the two fixed Secret-account subjects that can
// occur on default-tenant workloads created before stable user IDs. A business
// tenant or custom account has no equivalent historical alias.
func CanonicalCreatorID(tenantID, stored string) string {
	if tenantID == DefaultID {
		switch stored {
		case "admin":
			return ReservedAdminUserID
		case "user":
			return ReservedUserUserID
		}
	}
	return stored
}

const idSuffixLength = 16

var idSuffixPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// reservedIDs maps each prefix to the reserved identifiers it accepts in
// addition to randomly generated ones.
var reservedIDs = map[string][]string{
	TenantIDPrefix: {DefaultID},
	DomainIDPrefix: {DefaultID},
	UserIDPrefix:   {ReservedAdminUserID, ReservedUserUserID},
}

// NewID generates a business identifier with the given prefix: the prefix
// followed by 16 lowercase hexadecimal characters from crypto/rand.
// Uniqueness is guaranteed by the caller's primary-key constraint; on insert
// conflict the Store layer regenerates and retries (bounded), it never maps a
// conflict to success.
func NewID(prefix string) string {
	buf := make([]byte, idSuffixLength/2)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing means the platform randomness source is broken;
		// continuing with a predictable identifier would be worse.
		panic(fmt.Sprintf("tenant: read random bytes: %v", err))
	}
	return prefix + hex.EncodeToString(buf)
}

// ValidateID checks that id is either a reserved word registered for the
// prefix or the prefix followed by exactly 16 lowercase hexadecimal
// characters. Tenant IDs therefore match ^(default|te-[0-9a-f]{16})$.
func ValidateID(prefix, id string) error {
	if prefix == DomainIDPrefix && strings.HasPrefix(id, "dm-default-") {
		return ValidateID(TenantIDPrefix, strings.TrimPrefix(id, "dm-default-"))
	}
	if id == "" {
		return fmt.Errorf("%w: identifier is empty", ErrInvalidArgument)
	}
	for _, reserved := range reservedIDs[prefix] {
		if id == reserved {
			return nil
		}
	}
	if len(id) <= len(prefix) || id[:len(prefix)] != prefix {
		return fmt.Errorf("%w: identifier %q does not have prefix %q", ErrInvalidArgument, id, prefix)
	}
	if !idSuffixPattern.MatchString(id[len(prefix):]) {
		return fmt.Errorf("%w: identifier %q must be %q followed by %d lowercase hexadecimal characters", ErrInvalidArgument, id, prefix, idSuffixLength)
	}
	return nil
}
