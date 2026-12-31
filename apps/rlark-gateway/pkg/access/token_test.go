package access

import (
	"bytes"
	"testing"
	"time"
)

func TestTokenValidationRetainsRoleKeyAndTTLContracts(t *testing.T) {
	key := bytes.Repeat([]byte("a"), 32)
	if _, _, err := IssueToken(key[:31], time.Hour, "u-admin", "admin", "admin"); err == nil {
		t.Fatal("short signing key accepted")
	}
	before := time.Now()
	token, expires, err := IssueToken(key, 0, "u-admin", "admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if expires.Before(before.Add(8*time.Hour)) || expires.After(time.Now().Add(8*time.Hour)) {
		t.Fatal("default token TTL changed")
	}
	claims, valid := VerifyToken(key, token)
	if !valid || claims.Subject != "u-admin" || claims.Username != "admin" || claims.Role != "admin" {
		t.Fatal("issued token rejected")
	}
	if _, valid := VerifyToken(bytes.Repeat([]byte("b"), 32), token); valid {
		t.Fatal("wrong signing key accepted")
	}
	if _, valid := VerifyToken(key, "malformed"); valid {
		t.Fatal("malformed token accepted")
	}
	unsupported, _, err := IssueToken(key, time.Hour, "u-admin", "admin", "unsupported")
	if err != nil {
		t.Fatal(err)
	}
	if _, valid := VerifyToken(key, unsupported); valid {
		t.Fatal("unsupported role accepted")
	}
	if _, valid := VerifyToken(key, token); !valid {
		t.Fatal("invalid requests affected later valid token")
	}
}

func TestTokenSubjectIsUserIDNotUsername(t *testing.T) {
	key := bytes.Repeat([]byte("a"), 32)
	token, _, err := IssueToken(key, time.Hour, "u-user", "user", "user")
	if err != nil {
		t.Fatal(err)
	}
	claims, valid := VerifyToken(key, token)
	if !valid {
		t.Fatal("issued token rejected")
	}
	if claims.Subject != "u-user" {
		t.Fatalf("subject = %q, want the user ID u-user", claims.Subject)
	}
	if claims.Username != "user" {
		t.Fatalf("username claim = %q, want user", claims.Username)
	}
}
