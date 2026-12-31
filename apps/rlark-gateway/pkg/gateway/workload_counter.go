package gateway

import (
	"context"
	"fmt"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/metadata"
)

// workloadCounter reads only resource metadata from the management API.
type workloadCounter struct {
	resources metadata.Interface
}

func (c workloadCounter) CountTenantWorkloads(ctx context.Context, tenantID string) (int, int, error) {
	jobs, err := c.count(ctx, "jobs", tenantID)
	if err != nil {
		return 0, 0, err
	}
	workflows, err := c.count(ctx, "workflows", tenantID)
	if err != nil {
		return 0, 0, err
	}
	return jobs, workflows, nil
}

func (c workloadCounter) count(ctx context.Context, resource, tenantID string) (int, error) {
	opts := metav1.ListOptions{Limit: 500}
	// Older resources can omit the tenant label or leave it empty. Read these
	// on the same list snapshot as explicitly labeled default-tenant objects.
	if tenantID != tenant.DefaultID {
		opts.LabelSelector = labels.Set{tenant.IDLabel: tenantID}.AsSelector().String()
	}
	client := c.resources.Resource(api.GroupVersion.WithResource(resource))
	total := 0
	for {
		page, err := client.List(ctx, opts)
		if err != nil {
			return 0, fmt.Errorf("list %s metadata: %w", resource, err)
		}
		for i := range page.Items {
			item := &page.Items[i]
			if item.DeletionTimestamp == nil && tenant.IDOf(item) == tenantID {
				total++
			}
		}
		opts.Continue = page.Continue
		if opts.Continue == "" {
			return total, nil
		}
	}
}
