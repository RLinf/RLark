package apis

import (
	"strings"
	"testing"
)

func TestValidateAgentID(t *testing.T) {
	for _, id := range []string{"a", "0", "test", strings.Repeat("a", 57)} {
		if err := ValidateAgentID(id); err != nil {
			t.Fatalf("valid ID %q: %v", id, err)
		}
	}
	for _, id := range []string{"", " ", "GB300", "TEST", "a.b", "a_b", "-a", "a-", " a", "a ", "a b", "a\n", strings.Repeat("a", 58)} {
		if err := ValidateAgentID(id); err == nil {
			t.Fatalf("accepted invalid ID %q", id)
		}
	}
}
