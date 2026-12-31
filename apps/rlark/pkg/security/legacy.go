package security

import (
	"encoding/json"
	"time"
)

// TODO(compat): Import per-login Secret data and personal-ssh-keys.v1 into
// the ssh-keys.v2 catalog or PostgreSQL. Retire this adapter when neither
// legacy format is a supported import source. Never reuse the account:
// prefix or Gateway v1alpha1 configuration in normal Core operations.
// A manager must verify the binding and publish a policy before Pod access.
func legacyKey(id, alias, owner, name, notes, raw string, created time.Time) (Key, error) {
	input := CreateKey{LoginName: alias, PublicKey: raw, ManagedBy: "legacy-unverified"}
	config := map[string]any{"alias": alias, "notes": notes}
	if owner != "" && name != "" && ValidLogin("account:"+owner) {
		input.LoginName = "account:" + owner
		input.ManagedBy = "rlark-gateway"
		input.ManagerRef = name
		config["apiVersion"] = "gateway.rlark.io/v1alpha1"
		config["ownerID"] = owner
		config["name"] = name
		config["access"] = map[string]string{"login": "authorizedKeys", "forward": "none"}
	}
	if !ValidLogin(input.LoginName) {
		return Key{}, ErrInvalid
	}
	input.ManagerConfig, _ = json.Marshal(config)
	// The caller attaches and verifies the authoritative scope.
	k, err := buildKey("default", id, input, created)
	if err != nil {
		return Key{}, err
	}
	k.TenantID = ""
	k.Version = "import-" + id
	return *k, nil
}
