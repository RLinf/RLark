package common

import (
	"regexp"
	"strings"
)

var storageClassID = regexp.MustCompile("^sc-[0-9a-f]{16}$")

// IsStorageClassID reports whether name is reserved for a platform-issued CSI class.
func IsStorageClassID(name string) bool { return storageClassID.MatchString(name) }

// IsStorageCredentialName reports whether name is reserved for a platform CSI credential.
func IsStorageCredentialName(name string) bool {
	id, ok := strings.CutSuffix(name, "-secret")
	return ok && IsStorageClassID(id)
}
