package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

var errRegistryTargetUnavailable = errors.New("selected registry distribution cluster is unavailable to this tenant")

func (g *Gateway) authorizeRegistryTargets(c *gin.Context, tenantID string, selection clusterSelection) (clusterSelection, bool) {
	if g.tenancy == nil || selection.Mode == clusterSelectionNone {
		return selection, true
	}
	inventory, err := g.allocatedNodeInventory(c.Request.Context(), tenantID)
	if err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeServiceUnavailable, "tenant cluster allocations are temporarily unavailable")
		return clusterSelection{}, false
	}
	targets, err := effectiveRegistryTargets(selection, inventory, true)
	if err != nil {
		respondError(c, http.StatusForbidden, CodeForbidden, err.Error())
		return clusterSelection{}, false
	}
	return targets, true
}

// The stored selection is the user's intent. The replication selector contains
// only concrete agent namespaces authorized by the current allocation.
func effectiveRegistryTargets(selection clusterSelection, inventory *allocatedInventory, rejectUnavailable bool) (clusterSelection, error) {
	var clusters []string
	switch selection.Mode {
	case clusterSelectionNone:
	case clusterSelectionAll:
		for _, cluster := range inventory.clusters {
			if id := clusterClientID(cluster); id != "" {
				clusters = append(clusters, id)
			}
		}
	case clusterSelectionSelected:
		for _, id := range selection.Clusters {
			if cluster, ok := inventory.clusters[imageRegistryNamespacePrefix+id]; ok && clusterClientID(cluster) == id {
				clusters = append(clusters, id)
			} else if rejectUnavailable {
				return clusterSelection{}, errRegistryTargetUnavailable
			}
		}
	default:
		return clusterSelection{}, fmt.Errorf("invalid registry distribution mode %q", selection.Mode)
	}
	if len(clusters) == 0 {
		return clusterSelection{Mode: clusterSelectionNone}, nil
	}
	slices.Sort(clusters)
	return clusterSelection{Mode: clusterSelectionSelected, Clusters: clusters}, nil
}

// RunRegistryTargetSync reconciles stored choices after upgrades, allocation
// changes and Gateway restarts. Disabling the editing UI does not stop delivery.
func (g *Gateway) RunRegistryTargetSync(ctx context.Context) error {
	if g.tenancy != nil {
		wait.UntilWithContext(ctx, func(ctx context.Context) {
			if err := g.syncRegistryTargets(ctx); err != nil && ctx.Err() == nil {
				log.FromContext(ctx).Error(err, "failed to reconcile image registry distribution targets")
			}
		}, 30*time.Second)
	}
	return nil
}

func (g *Gateway) syncRegistryTargets(ctx context.Context) error {
	secrets := g.rawClient.CoreV1().Secrets(g.managementNamespace())
	list, err := secrets.List(ctx, metav1.ListOptions{LabelSelector: labels.Set{common.ImageRegistryReplicationLabel: "true"}.String()})
	if err != nil {
		return err
	}
	inventories := make(map[string]*allocatedInventory)
	var errs []error
	for i := range list.Items {
		secret := &list.Items[i]
		if _, ok := parseImageRegistryID(secret.Name); !ok || secret.Type != distribution.ReplicationSecretType || secret.DeletionTimestamp != nil {
			continue
		}
		desired, err := imageRegistryItemFromSecret(secret)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: invalid registry declaration: %w", secret.Name, err))
			continue
		}
		owner := desired.TenantID
		inventory := inventories[owner]
		if inventory == nil && desired.ClusterSelection.Mode != clusterSelectionNone {
			inventory, err = g.allocatedNodeInventory(ctx, owner)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: list allocated clusters: %w", secret.Name, err))
				continue
			}
			inventories[owner] = inventory
		}
		targets, err := effectiveRegistryTargets(desired.ClusterSelection, inventory, false)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", secret.Name, err))
			continue
		}
		config, err := registryReplicationConfig(targets)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if bytes.Equal(secret.Data["config"], config) {
			continue
		}
		// Update with the listed resourceVersion. A concurrent edit or object
		// recreation is picked up with fresh state on the next pass.
		secret.Data["config"] = config
		if _, err := secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
			errs = append(errs, fmt.Errorf("%s: update registry targets: %w", secret.Name, err))
		}
	}
	return errors.Join(errs...)
}
