package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func testKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func TestLegacyKeysPreserveDatesAndRejectAmbiguity(t *testing.T) {
	k1, k2 := testKey(t), testKey(t)
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(created)}, Data: map[string][]byte{"alice": []byte(k1 + " comment\n\n" + k2)}}
	original := s.DeepCopy()
	keys, err := LegacyKeys(s)
	if err != nil || len(keys) != 2 || keys[0].PublicKey != k1+" comment" || keys[1].ID != "alice-1" || !keys[0].CreatedAt.Equal(created) {
		t.Fatalf("legacy import: %v %v", keys, err)
	}
	if !reflect.DeepEqual(original, s) {
		t.Fatal("source mutated")
	}
	s.Annotations = map[string]string{"rlark.io/ssh-key-added-at.alice": `["2026-02-01T00:00:00Z","2026-03-01T00:00:00Z"]`}
	keys, err = LegacyKeys(s)
	if err != nil || keys[0].CreatedAt.Month() != time.February {
		t.Fatal("timestamp lost")
	}
	for _, raw := range []string{`["2026-02-01T00:00:00Z"]`, `["bad","2026-03-01T00:00:00Z"]`, `null`, `{`} {
		s.Annotations["rlark.io/ssh-key-added-at.alice"] = raw
		if _, err := LegacyKeys(s); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid annotations accepted: %s %v", raw, err)
		}
	}
	s.Annotations = nil
	s.Data["bob"] = []byte(k1)
	if _, err := LegacyKeys(s); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate owner silently adopted")
	}
}

func TestNormalizeKeyRejectsOptionsCertificatesAndMultipleKeys(t *testing.T) {
	k := testKey(t)
	for _, raw := range []string{"bad", `command="false" ` + k, k + "\n" + testKey(t)} {
		if _, err := NormalizeKey(raw); !errors.Is(err, ErrInvalid) {
			t.Fatal("unsafe key accepted")
		}
	}
	if got, err := NormalizeKey(k + " comment"); err != nil || got != k+" comment" {
		t.Fatal("public key comment lost")
	}
}
