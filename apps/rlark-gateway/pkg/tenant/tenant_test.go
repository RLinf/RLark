package tenant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestValidateDisplayName(t *testing.T) {
	cases := []struct {
		name  string
		valid bool
	}{
		{"a", true},
		{"Team_01", true},
		{"Abcdefghijklmnopqrstuvwxyz01234", true}, // 31 chars
		{"", false},
		{"1team", false},
		{"_team", false},
		{"team-a", false},
		{"team a", false},
		{"团队", false},
		{"Abcdefghijklmnopqrstuvwxyz012345", false}, // 32 chars
	}
	for _, tc := range cases {
		err := ValidateDisplayName(tc.name)
		if tc.valid && err != nil {
			t.Errorf("ValidateDisplayName(%q) = %v, want nil", tc.name, err)
		}
		if !tc.valid {
			if err == nil {
				t.Errorf("ValidateDisplayName(%q) = nil, want error", tc.name)
			} else if !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("ValidateDisplayName(%q) = %v, want ErrInvalidArgument", tc.name, err)
			}
		}
	}
}

func TestTenantJSONOmitsNameAlias(t *testing.T) {
	data, err := json.Marshal(Tenant{ID: "te-e55f134d72aa4da6", DisplayName: "Team_01", DefaultNamespace: "ns"})
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if decoded["displayName"] != "Team_01" {
		t.Fatalf("displayName = %v, want Team_01", decoded["displayName"])
	}
	if _, ok := decoded["name"]; ok {
		t.Fatalf("unexpected name field in tenant JSON: %v", decoded["name"])
	}
}

type fakeTenantStore struct {
	TenantStore
	tenants map[string]Tenant
}

func (s fakeTenantStore) GetTenant(_ context.Context, id string) (*Tenant, error) {
	t, ok := s.tenants[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &t, nil
}

func (s fakeTenantStore) ListTenants(context.Context, ListTenantsOptions) ([]Tenant, error) {
	tenants := make([]Tenant, 0, len(s.tenants))
	for _, t := range s.tenants {
		tenants = append(tenants, t)
	}
	return tenants, nil
}

func TestStoreProviderResolveNamespace(t *testing.T) {
	provider := StoreProvider{Store: fakeTenantStore{tenants: map[string]Tenant{
		DefaultID:             {ID: DefaultID, DisplayName: "Default"},
		"te-e55f134d72aa4da6": {ID: "te-e55f134d72aa4da6", DefaultNamespace: "team", ClusterNamespaces: map[string]string{"c1": "team-c1"}},
	}}}
	ctx := context.Background()
	if ns, err := provider.ResolveNamespace(ctx, "te-e55f134d72aa4da6", "c1"); err != nil || ns != "team-c1" {
		t.Fatalf("ResolveNamespace(cluster override) = %q, %v", ns, err)
	}
	if ns, err := provider.ResolveNamespace(ctx, "te-e55f134d72aa4da6", "other"); err != nil || ns != "team" {
		t.Fatalf("ResolveNamespace(default namespace) = %q, %v", ns, err)
	}
	if ns, err := provider.ResolveNamespace(ctx, "", "c1"); err != nil || ns != DefaultNamespace {
		t.Fatalf("ResolveNamespace(empty tenant) = %q, %v", ns, err)
	}
	if _, err := provider.ResolveNamespace(ctx, "te-0000000000000000", "c1"); !errors.Is(err, coretenant.ErrNotFound) {
		t.Fatalf("ResolveNamespace(missing tenant) err = %v, want coretenant.ErrNotFound", err)
	}
}

func TestStoreProviderSatisfiesCoreProvider(t *testing.T) {
	var _ coretenant.Provider = StoreProvider{}
	provider := StoreProvider{Store: fakeTenantStore{tenants: map[string]Tenant{
		DefaultID: {ID: DefaultID, DisplayName: "Default", DefaultNamespace: DefaultNamespace},
	}}}
	tenants, err := provider.List(context.Background())
	if err != nil || len(tenants) != 1 {
		t.Fatalf("List() = %v, %v", tenants, err)
	}
	if tenants[0].Name != "Default" || tenants[0].ID != coretenant.DefaultID {
		t.Fatalf("core view = %+v, want the default tenant projected", tenants[0])
	}
}

func TestStoreProviderDefaultAlwaysReadable(t *testing.T) {
	provider := StoreProvider{Store: fakeTenantStore{tenants: map[string]Tenant{}}}
	ctx := context.Background()
	for _, id := range []string{"", DefaultID} {
		view, err := provider.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get(%q) error: %v", id, err)
		}
		if view.ID != coretenant.DefaultID || view.DefaultNamespace != coretenant.DefaultNamespace {
			t.Fatalf("Get(%q) = %+v, want the built-in default tenant", id, view)
		}
	}
	tenants, err := provider.List(ctx)
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}
	if len(tenants) != 1 || tenants[0].ID != coretenant.DefaultID {
		t.Fatalf("List() = %+v, want only the built-in default tenant", tenants)
	}

	// A store failure other than not-found must not be reported as the
	// built-in tenant, otherwise a persistence outage would silently look
	// like an empty platform.
	failing := StoreProvider{Store: failingTenantStore{}}
	if _, err := failing.Get(ctx, DefaultID); err == nil {
		t.Fatal("Get() error = nil, want the store failure")
	}
}

type failingTenantStore struct {
	TenantStore
}

func (failingTenantStore) GetTenant(context.Context, string) (*Tenant, error) {
	return nil, errors.New("connection reset")
}

func TestTenantCoreView(t *testing.T) {
	view := Tenant{ID: "te-1", DisplayName: "Team", DefaultNamespace: "ns", ClusterNamespaces: map[string]string{"c1": "x"}}.CoreView()
	if view.ID != "te-1" || view.Name != "Team" || view.DefaultNamespace != "ns" || view.ClusterNamespaces["c1"] != "x" {
		t.Fatalf("CoreView() = %+v", view)
	}
}
