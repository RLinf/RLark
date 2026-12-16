package apis

import (
	"fmt"

	"k8s.io/apimachinery/pkg/util/validation"
)

// ValidateAgentID checks a new cluster identity before Agent certificate issuance.
func ValidateAgentID(id string) error {
	if len(validation.IsDNS1123Label(id)) != 0 || len(validation.IsDNS1123Label(RLarkAgentNamespacePrefix+id)) != 0 {
		return fmt.Errorf("agent ID must be 1–57 lowercase letters, digits or hyphens, starting and ending with a letter or digit")
	}
	return nil
}
