package tenant

import (
	"context"
	"errors"
	"fmt"

	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// StoreProvider adapts a TenantStore to the core read-only Provider contract
// so control-plane and agent callers keep working unchanged.
type StoreProvider struct {
	Store TenantStore
}

func (p StoreProvider) List(ctx context.Context) ([]coretenant.Tenant, error) {
	tenants, err := p.Store.ListTenants(ctx, ListTenantsOptions{})
	if err != nil {
		return nil, err
	}
	views := make([]coretenant.Tenant, 0, len(tenants)+1)
	seenDefault := false
	for _, t := range tenants {
		view := t.CoreView()
		if view.ID == DefaultID {
			seenDefault = true
		}
		views = append(views, view)
	}
	if !seenDefault {
		views = append(views, coretenant.DefaultTenant())
	}
	return views, nil
}

func (p StoreProvider) Get(ctx context.Context, id string) (*coretenant.Tenant, error) {
	if id == "" {
		id = DefaultID
	}
	t, err := p.Store.GetTenant(ctx, id)
	if err == nil {
		view := t.CoreView()
		return &view, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if id == DefaultID {
		// StoreProvider serves the built-in default even when the store holds
		// no such row, so the default tenant stays readable after a persistent
		// provider replaces StaticProvider and clients that send no tenant keep
		// working.
		view := coretenant.DefaultTenant()
		return &view, nil
	}
	// The core contract requires a missing tenant to be detectable with
	// errors.Is(..., coretenant.ErrNotFound); a store-specific sentinel would
	// make every caller depend on this package to test it.
	return nil, fmt.Errorf("%w: tenant %q does not exist", coretenant.ErrNotFound, id)
}

func (p StoreProvider) ResolveNamespace(ctx context.Context, tenantID, clusterID string) (string, error) {
	t, err := p.Get(ctx, tenantID)
	if err != nil {
		return "", err
	}
	return coretenant.ResolveNamespaceFor(*t, clusterID)
}
