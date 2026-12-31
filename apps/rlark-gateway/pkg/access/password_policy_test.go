package access

import (
	"strings"
	"testing"
)

func TestValidatePasswordEnforcesPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, password string
		valid          bool
	}{
		{"seven", "Abcdef1", false},
		{"eight", "Abcdefg1", true},
		{"twenty", "A1" + strings.Repeat("a", 18), true},
		{"twenty-one", "A1" + strings.Repeat("a", 19), false},
		{"two classes", "abcdefgh1", false},
		{"uppercase digit symbol", "ABCDEF1!", true},
		{"lowercase digit symbol", "abcdef1!", true},
		{"letters and symbol", "Abcdefg!", true},
		{"all classes", "Abcdef1!", true},
		{"unlisted punctuation", "Abcdef1?", false},
		{"space", "Abcdef1 ", false},
		{"newline", "Abcdef1\n", false},
		{"unicode letter", "Abcdef1字", false},
		{"unicode digit", "Abcdef1９", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidatePassword(tc.password); (err == nil) != tc.valid {
				t.Fatalf("ValidatePassword returned %v, want valid=%v", err, tc.valid)
			}
		})
	}

	for _, symbol := range `.~!@#$%^&*-_+=` {
		if err := ValidatePassword("Abcdefg" + string(symbol)); err != nil {
			t.Errorf("allowed symbol %q: %v", symbol, err)
		}
	}
}
