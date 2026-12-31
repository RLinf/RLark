// Package access owns the existing Gateway token and identity mechanisms.
package access

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims carries the existing Gateway role and JWT registered claims.
type Claims struct {
	TenantID string `json:"tenant,omitempty"`
	Role     string `json:"role"`
	// Username is the human-readable login name carried for display only. The
	// identity of every request is the registered Subject, which holds the
	// immutable user ID, so renaming a user never invalidates a token.
	Username string `json:"username,omitempty"`
	// MustChangePassword restricts the token to the password-change endpoints
	// until the user replaces a temporary password. Absent on older tokens.
	MustChangePassword bool `json:"mcp,omitempty"`
	jwt.RegisteredClaims
}

// IssueToken signs a token with the Gateway's existing issuer and TTL defaults.
func IssueToken(key []byte, ttl time.Duration, userID, username, role string) (string, time.Time, error) {
	return IssueTokenWithMustChange(key, ttl, userID, username, role, false)
}

// IssueTokenWithMustChange signs a token optionally restricted to the
// password-change endpoints. The registered subject is the user ID; the
// username travels as a non-identity claim.
func IssueTokenWithMustChange(key []byte, ttl time.Duration, userID, username, role string, mustChange bool) (string, time.Time, error) {
	return IssueSessionToken(key, ttl, userID, username, role, mustChange, "")
}

// IssueSessionToken signs a session optionally limited to a single tenant.
func IssueSessionToken(key []byte, ttl time.Duration, userID, username, role string, mustChange bool, tenantID string) (string, time.Time, error) {
	if len(key) < 32 {
		return "", time.Time{}, fmt.Errorf("JWT signing key is not initialized")
	}
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	now := time.Now()
	expiresAt := now.Add(ttl)
	claims := Claims{
		Role:               role,
		TenantID:           tenantID,
		Username:           username,
		MustChangePassword: mustChange,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "rlark-gateway",
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	return token, expiresAt, err
}

// VerifyToken parses and validates the supported JWT issuer, algorithm and role.
func VerifyToken(key []byte, tokenString string) (*Claims, bool) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (any, error) {
		return key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer("rlark-gateway"))
	if err != nil || !token.Valid || claims.Subject == "" || (claims.Role != "admin" && claims.Role != "user") {
		return nil, false
	}
	return claims, true
}
