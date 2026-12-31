package domain

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/event"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestDefaultDomainRecoveryAndConflict(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	k := fake.NewClientBuilder().WithScheme(scheme).Build()
	d, err := NewDefaults(k, k, "", "10.240.0.0/24")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := d.ensure(ctx, "default", "default", d.global); err != nil {
		t.Fatal(err)
	}
	var first api.Domain
	if err := k.Get(ctx, client.ObjectKey{Name: "default"}, &first); err != nil {
		t.Fatal(err)
	}
	if err := d.ensure(ctx, "default", "default", d.global); err != nil {
		t.Fatal(err)
	}
	var domains api.DomainList
	if err := k.List(ctx, &domains); err != nil || len(domains.Items) != 1 {
		t.Fatalf("repeated bootstrap: %v, count %d", err, len(domains.Items))
	}
	if err := d.ensure(ctx, "default", "default", netip.MustParsePrefix("10.246.0.0/24")); err == nil {
		t.Fatal("different platform prefix accepted")
	}
	if err := d.ensure(ctx, "dm-default-te-1234567890abcdef", "te-1234567890abcdef", d.global); err == nil {
		t.Fatal("overlapping prefix accepted")
	}
	var platform api.Domain
	if err := k.Get(ctx, client.ObjectKey{Name: "default"}, &platform); err != nil || platform.Spec.CIDR != d.global.String() || first.ResourceVersion != platform.ResourceVersion {
		t.Fatal("platform domain modified", err)
	}
	owner := "te-1234567890abcdef"
	name := "dm-default-" + owner
	p := netip.MustParsePrefix("10.246.1.0/24")
	for i := 0; i < 2; i++ {
		if err := d.ensure(ctx, name, owner, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.ensure(ctx, name, "other", p); err == nil {
		t.Fatal("incorrect owner accepted")
	}
	for _, label := range []string{owner, ""} {
		parent := &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "instance", Labels: map[string]string{tenant.IDLabel: label}}}
		peer := &api.DomainPeer{}
		r := Reconciler{Scheme: scheme}
		if changed, err := r.setPeerOwnership(parent, peer); err != nil || !changed || peer.Labels[tenant.IDLabel] != tenant.IDOf(parent) {
			t.Fatal("peer ownership", err, peer.Labels)
		}
		if changed, err := r.setPeerOwnership(parent, peer); err != nil || changed {
			t.Fatal("unstable peer ownership", err)
		}
	}
}

func TestDefaultDomainIsolatesMalformedCIDRs(t *testing.T) {
	ctx := t.Context()
	broken := &api.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: "broken", Generation: 2},
		Spec:       api.DomainSpec{CIDR: " 10.241.0.17/24 "},
		Status:     api.DomainStatus{ObservedGeneration: 1, IPAllocations: []api.DomainIPAllocation{{IP: "10.241.1.8"}}},
	}
	k := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(broken).Build()
	d, err := NewDefaults(k, k, "", "10.240.0.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ensure(ctx, "default", "default", d.global); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"10.241.0.0/24", "10.241.1.0/24"} {
		if err := d.ensure(ctx, "dm-default-te-a", "te-a", netip.MustParsePrefix(raw)); err == nil {
			t.Fatalf("admitted overlapping subnet %s", raw)
		}
	}
	free := netip.MustParsePrefix("10.241.2.0/24")
	if err := d.ensure(ctx, "broken", "te-a", free); err == nil {
		t.Fatal("adopted a malformed target")
	}
	if err := d.ensure(ctx, "dm-default-te-a", "te-a", free); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyDomainReportsIDMigrationOnConvergedStatus(t *testing.T) {
	d := &api.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy-lab", UID: "old-instance", Generation: 5, Finalizers: []string{CleanupFinalizer}},
		Spec:       api.DomainSpec{CIDR: "10.250.0.0/24"},
		Status: api.DomainStatus{ObservedGeneration: 5, Conditions: []metav1.Condition{
			{Type: api.ConditionTypeValidated, Status: metav1.ConditionTrue, Reason: domainReasonCIDRValid, ObservedGeneration: 5},
			{Type: api.ConditionTypeCredentialPolicyReady, Status: metav1.ConditionTrue, Reason: "PolicyApplied", ObservedGeneration: 5},
		}},
	}
	got, _ := doReconcile(t, d)
	condition := apimeta.FindStatusCondition(got.Status.Conditions, "IDMigrationRequired")
	if got.Spec.ID != "" || condition == nil || condition.Status != metav1.ConditionTrue || condition.ObservedGeneration != d.Generation {
		t.Fatalf("legacy ID = %q, condition = %#v", got.Spec.ID, condition)
	}
}

func TestDomainPeerKeepsInstanceAcrossDisplayNameAndTenantChanges(t *testing.T) {
	const id = "dm-1234567890abcdef"
	parent := &api.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: id, UID: "domain-instance", Annotations: map[string]string{"rlark.io/display-name": "Lab"}},
		Spec:       api.DomainSpec{ID: id, CIDR: "10.246.1.0/24"},
	}
	tenant.SetIdentity(parent, "te-1234567890abcdef", "u-lab", "lab")
	certPEM, keyPEM := validCertPEM(t, id)
	signer := &recordingSigner{cert: certPEM, key: keyPEM}
	client := newTestClientBuilder(t).Build()
	recorder := record.NewFakeRecorder(4)
	r := &Reconciler{Client: client, Scheme: newTestScheme(t), Shell: controller.Shell{Recorder: recorder}}
	ctx := t.Context()
	logger := logr.Discard()
	namespaces := []string{"agent-a", "agent-b"}
	var originalPeers []api.DomainPeer
	for _, ns := range namespaces {
		if err := r.writeDomainPeer(ctx, logger, parent, ns, nil, signer, 24); err != nil {
			t.Fatal(err)
		}
		var peer api.DomainPeer
		if err := client.Get(ctx, types.NamespacedName{Name: id, Namespace: ns}, &peer); err != nil {
			t.Fatal(err)
		}
		if !sameTenantIdentity(&peer, parent) || !domainParentRef(parent).Controls(&peer) || peer.Labels[domainPeerLabel] != utils.ParentLabelValue(id) {
			t.Fatalf("peer %s lost parent identity", ns)
		}
		originalPeers = append(originalPeers, peer)
	}
	renamed := parent.DeepCopy()
	renamed.Annotations["rlark.io/display-name"] = "Field lab"
	for i, ns := range namespaces {
		if err := r.writeDomainPeer(ctx, logger, renamed, ns, nil, signer, 24); err != nil {
			t.Fatal(err)
		}
		var peer api.DomainPeer
		if err := client.Get(ctx, types.NamespacedName{Name: id, Namespace: ns}, &peer); err != nil {
			t.Fatal(err)
		}
		if peer.ResourceVersion != originalPeers[i].ResourceVersion {
			t.Fatalf("display name change rewrote peer %s", ns)
		}
	}
	moved := renamed.DeepCopy()
	tenant.SetIdentity(moved, "te-0000000000000001", "u-field", "field")
	if !domainChangedPredicate().Update(event.UpdateEvent{ObjectOld: renamed, ObjectNew: moved}) {
		t.Fatal("tenant update ignored")
	}
	for _, ns := range namespaces {
		if err := r.writeDomainPeer(ctx, logger, moved, ns, nil, signer, 24); err != nil {
			t.Fatal(err)
		}
		var peer api.DomainPeer
		if err := client.Get(ctx, types.NamespacedName{Name: id, Namespace: ns}, &peer); err != nil {
			t.Fatal(err)
		}
		if !sameTenantIdentity(&peer, moved) {
			t.Fatalf("peer %s lost tenant or creator", ns)
		}
		select {
		case ev := <-recorder.Events:
			if !strings.Contains(ev, "Warning DomainPeerTenantCorrected") {
				t.Fatalf("unexpected event: %s", ev)
			}
		default:
			t.Fatalf("missing warning for %s", ns)
		}
	}
	replacement := moved.DeepCopy()
	replacement.UID = "different-domain-instance"
	for _, ns := range namespaces {
		if err := r.writeDomainPeer(ctx, logger, replacement, ns, nil, signer, 24); err == nil {
			t.Fatalf("replacement Domain adopted peer %s", ns)
		}
	}
	if err := r.cleanupStaleDomainPeers(ctx, logger, replacement, nil); err != nil {
		t.Fatal(err)
	}
	var remaining api.DomainPeerList
	if err := client.List(ctx, &remaining); err != nil || len(remaining.Items) != len(namespaces) {
		t.Fatalf("foreign cleanup: %v, count %d", err, len(remaining.Items))
	}
	for _, peer := range remaining.Items {
		if !domainParentRef(moved).Controls(&peer) {
			t.Fatal("owner UID changed")
		}
	}
	if err := r.cleanupStaleDomainPeers(ctx, logger, moved, nil); err != nil {
		t.Fatal(err)
	}
	if err := client.List(ctx, &remaining); err != nil || len(remaining.Items) != 0 {
		t.Fatalf("owned cleanup: %v, count %d", err, len(remaining.Items))
	}
}
