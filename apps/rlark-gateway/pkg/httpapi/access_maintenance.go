package httpapi

import (
	"context"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"time"
)

func (g *Gateway) reconcileAccess(ctx context.Context, store ca.Inventory) error {
	profiles, err := store.Profiles(ctx)
	if err != nil || len(profiles) == 0 {
		return err
	}
	// Read profiles first. A concurrent creation cannot be marked by an older list.
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, meta.ListOptions{})
	if err != nil {
		return err
	}
	if clusters.Continue != "" {
		return ca.ErrConflict
	}
	live := make(map[string]bool, len(clusters.Items))
	for i := range clusters.Items {
		uid := string(clusters.Items[i].UID)
		if uid == "" {
			return ca.ErrConflict
		}
		live[uid] = true
	}
	for _, p := range profiles {
		removed, err := store.ObserveProfile(ctx, p, live[p.UID])
		if err != nil {
			return err
		}
		if removed {
			g.accessService.Invalidate(p)
		}
	}
	return nil
}

// RunAccessMaintenance owns cache expiry and periodic orphan reconciliation.
func (g *Gateway) RunAccessMaintenance(ctx context.Context) {
	if g.accessService == nil {
		return
	}
	defer g.accessService.Close()
	store, ok := g.clusterAccess.(ca.Inventory)
	expire := time.NewTicker(time.Minute)
	defer expire.Stop()
	sweep := time.NewTimer(0)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-expire.C:
			g.accessService.Expire()
		case <-sweep.C:
			if ok {
				probe, stop := context.WithTimeout(ca.WithAuditIdentity(ctx, "gateway:maintenance", ""), 30*time.Second)
				err := g.reconcileAccess(probe, store)
				stop()
				if err != nil && ctx.Err() == nil {
					log.FromContext(ctx).Info("cluster access cleanup deferred", "reason", "inventory_unavailable")
				}
			}
			sweep.Reset(15 * time.Minute)
		}
	}
}
