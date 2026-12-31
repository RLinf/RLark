package tenant

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestNewIDFormat(t *testing.T) {
	pattern := regexp.MustCompile(`^te-[0-9a-f]{16}$`)
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := NewID(TenantIDPrefix)
		if !pattern.MatchString(id) {
			t.Fatalf("NewID() = %q, want match of %v", id, pattern)
		}
		if seen[id] {
			t.Fatalf("NewID() produced duplicate %q within 100 draws", id)
		}
		seen[id] = true
	}
	for _, prefix := range []string{UserIDPrefix, ServiceAccountIDPrefix, MembershipIDPrefix} {
		id := NewID(prefix)
		if !strings.HasPrefix(id, prefix) || len(id) != len(prefix)+16 {
			t.Fatalf("NewID(%q) = %q, want prefix %q plus 16 hex chars", prefix, id, prefix)
		}
	}
}

func TestValidateID(t *testing.T) {
	cases := []struct {
		name   string
		prefix string
		id     string
		valid  bool
	}{
		{"generated tenant id", TenantIDPrefix, "te-e55f134d72aa4da6", true},
		{"reserved default", TenantIDPrefix, "default", true},
		{"default tenant network", DomainIDPrefix, "dm-default-default", true},
		{"business tenant network", DomainIDPrefix, "dm-default-te-e55f134d72aa4da6", true},
		{"invalid network owner", DomainIDPrefix, "dm-default-system", false},
		{"empty", TenantIDPrefix, "", false},
		{"uppercase hex", TenantIDPrefix, "te-E55F134D72AA4DA6", false},
		{"too short", TenantIDPrefix, "te-e55f134d72aa4da", false},
		{"too long", TenantIDPrefix, "te-e55f134d72aa4da67", false},
		{"non-hex", TenantIDPrefix, "te-e55f134d72aa4dzz", false},
		{"wrong prefix", TenantIDPrefix, "u-e55f134d72aa4da6", false},
		{"prefix only", TenantIDPrefix, "te-", false},
		{"unknown reserved word", TenantIDPrefix, "system", false},
		{"user reserved word on tenant prefix", TenantIDPrefix, "u-admin", false},
		{"reserved u-admin", UserIDPrefix, "u-admin", true},
		{"reserved u-user", UserIDPrefix, "u-user", true},
		{"generated user id", UserIDPrefix, "u-9c1a7f30b8e24d51", true},
		{"default not a user id", UserIDPrefix, "default", false},
		{"membership id", MembershipIDPrefix, "m-7b2e5a9103cd48ff", true},
		{"service account id", ServiceAccountIDPrefix, "sa-41d0c7be95a3f862", true},
		{"sa has no reserved words", ServiceAccountIDPrefix, "sa-admin", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateID(tc.prefix, tc.id)
			if tc.valid && err != nil {
				t.Fatalf("ValidateID(%q, %q) = %v, want nil", tc.prefix, tc.id, err)
			}
			if !tc.valid {
				if err == nil {
					t.Fatalf("ValidateID(%q, %q) = nil, want error", tc.prefix, tc.id)
				}
				if !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("ValidateID(%q, %q) = %v, want ErrInvalidArgument", tc.prefix, tc.id, err)
				}
			}
		})
	}
}

func TestCanonicalCreatorID(t *testing.T) {
	for _, tc := range []struct{ tenant, stored, want string }{
		{DefaultID, "admin", ReservedAdminUserID}, {DefaultID, "user", ReservedUserUserID},
		{DefaultID, ReservedUserUserID, ReservedUserUserID}, {DefaultID, "alice", "alice"},
		{DefaultID, "", ""}, {"te-aaaaaaaaaaaaaaaa", "admin", "admin"},
	} {
		if got := CanonicalCreatorID(tc.tenant, tc.stored); got != tc.want {
			t.Errorf("CanonicalCreatorID(%q, %q) = %q, want %q", tc.tenant, tc.stored, got, tc.want)
		}
	}
}
