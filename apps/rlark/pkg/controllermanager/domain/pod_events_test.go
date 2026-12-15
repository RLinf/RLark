package domain

import (
	"testing"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestPodEventsEnqueueDomainIncludingBothSidesOfMove(t *testing.T) {
	for _, kind := range []string{"create", "delete", "status", "move", "terminating"} {
		t.Run(kind, func(t *testing.T) {
			q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
			defer q.ShutDown()
			h := handler.EnqueueRequestsFromMapFunc(domainsForPod)
			old := &rlark.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}, Spec: rlark.PodSpec{Domain: "old"}}
			updated := old.DeepCopy()
			switch kind {
			case "create":
				h.Create(t.Context(), event.CreateEvent{Object: old}, q)
			case "delete":
				h.Delete(t.Context(), event.DeleteEvent{Object: old}, q)
			default:
				if kind == "move" {
					updated.Spec.Domain = "new"
				}
				if kind == "status" {
					updated.Status.Phase = rlark.PodPhaseRunning
					updated.Status.Node = "node"
					updated.Status.IP = "192.168.0.1"
				}
				if kind == "terminating" {
					now := metav1.Now()
					updated.DeletionTimestamp = &now
				}
				h.Update(t.Context(), event.UpdateEvent{ObjectOld: old, ObjectNew: updated}, q)
			}
			var domains []string
			for q.Len() > 0 {
				req, shutdown := q.Get()
				require.False(t, shutdown)
				domains = append(domains, req.Name)
				q.Done(req)
			}
			if kind == "move" {
				require.ElementsMatch(t, []string{"old", "new"}, domains)
			} else {
				require.Equal(t, []string{"old"}, domains)
			}
		})
	}
}
