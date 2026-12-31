package workflow

import (
	"context"
	"errors"
	"fmt"
	"testing"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// fakeGate answers the single question the Workflow controller asks. It records
// the tenant it was asked about so a test can prove the gate is evaluated for
// the Workflow's own tenant rather than a fixed default.
type fakeGate struct {
	stop     bool
	err      error
	askedFor string
}

func (g *fakeGate) StopNewWorkloads(_ context.Context, tenantID string) (bool, error) {
	g.askedFor = tenantID
	if g.err != nil {
		return false, g.err
	}
	return g.stop, nil
}

// runningWorkflow is a Workflow that has already entered Running and has not
// derived its only Job yet, which is exactly the state the gate has to act on.
func runningWorkflow(tenantID string) *rlarkv1alpha1.Workflow {
	wf := &rlarkv1alpha1.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: "wf", UID: types.UID("wf-uid"), Generation: 2},
		Spec: rlarkv1alpha1.WorkflowSpec{
			JobTemplates: []rlarkv1alpha1.WorkflowJobTemplate{{Name: "train"}},
		},
		Status: rlarkv1alpha1.WorkflowStatus{Phase: rlarkv1alpha1.WorkflowPhaseRunning},
	}
	if tenantID != "" {
		wf.Labels = map[string]string{tenant.IDLabel: tenantID}
	}
	return wf
}

func workflowCondition(t *testing.T, wf *rlarkv1alpha1.Workflow, conditionType string) *metav1.Condition {
	t.Helper()
	return apimeta.FindStatusCondition(wf.Status.Conditions, conditionType)
}

// assertNoJobDerived checks the derivation result, not the status snapshot: a
// Workflow always carries one status entry per template, so the observable
// difference is that no entry ever received a phase from a created Job.
func assertNoJobDerived(t *testing.T, wf *rlarkv1alpha1.Workflow) {
	t.Helper()
	for _, status := range wf.Status.Jobs {
		if status.Phase != "" {
			t.Fatalf("gate derived Job %q with phase %q", status.Name, status.Phase)
		}
	}
}

// A gate that forbids new workloads must stop Job derivation, and the Workflow
// must say why rather than looking like an ordinary stalled run.
func TestWorkloadGateBlocksJobDerivation(t *testing.T) {
	wf := runningWorkflow("acme")
	scheme := workflowTestScheme(t)
	c := workflowTestClientBuilder(scheme).Build()
	gate := &fakeGate{stop: true}
	r := &Reconciler{Client: c, Scheme: scheme, WorkloadGate: gate}

	changed, err := r.ReconcileStateMachine(context.Background(), wf)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected the gate to record a status change")
	}
	assertNoJobDerived(t, wf)
	if gate.askedFor != "acme" {
		t.Fatalf("gate asked about tenant %q, want acme", gate.askedFor)
	}

	condition := workflowCondition(t, wf, workflowConditionTenantSuspended)
	if condition == nil {
		t.Fatalf("expected a %s condition, got %#v", workflowConditionTenantSuspended, wf.Status.Conditions)
	}
	if condition.Status != metav1.ConditionTrue || condition.Reason != workflowReasonTenantSuspended {
		t.Fatalf("unexpected TenantSuspended condition: %#v", condition)
	}
	if condition.ObservedGeneration != wf.Generation {
		t.Fatalf("condition observed generation %d, want %d", condition.ObservedGeneration, wf.Generation)
	}

	var jobs rlarkv1alpha1.JobList
	if err := c.List(context.Background(), &jobs); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 0 {
		t.Fatalf("gate created Jobs: %#v", jobs.Items)
	}
}

// The gate reconciles from current state, so repeating a pass while the tenant
// stays blocked must not create anything and must converge to no change.
func TestTenantSuspendedGateIsIdempotent(t *testing.T) {
	wf := runningWorkflow("acme")
	scheme := workflowTestScheme(t)
	c := workflowTestClientBuilder(scheme).Build()
	r := &Reconciler{Client: c, Scheme: scheme, WorkloadGate: &fakeGate{stop: true}}

	if _, err := r.ReconcileStateMachine(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	changed, err := r.ReconcileStateMachine(context.Background(), wf)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatalf("second pass changed an already gated Workflow: %#v", wf.Status)
	}
	if assert := workflowCondition(t, wf, workflowConditionTenantSuspended); assert == nil {
		t.Fatal("second pass withdrew the TenantSuspended condition")
	}
}

// Allowing workloads again lets the same Spec continue: derivation is restored
// and the gate condition is withdrawn rather than flipped to False.
func TestTenantResumeRestoresJobDerivation(t *testing.T) {
	wf := runningWorkflow("acme")
	scheme := workflowTestScheme(t)
	c := workflowTestClientBuilder(scheme).Build()
	r := &Reconciler{Client: c, Scheme: scheme, WorkloadGate: &fakeGate{stop: true}}

	if _, err := r.ReconcileStateMachine(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	r.WorkloadGate = &fakeGate{stop: false}
	if _, err := r.ReconcileStateMachine(context.Background(), wf); err != nil {
		t.Fatal(err)
	}

	if len(wf.Status.Jobs) != 1 || wf.Status.Jobs[0].Name != "train" {
		t.Fatalf("resume did not derive the Job: %#v", wf.Status.Jobs)
	}
	if condition := workflowCondition(t, wf, workflowConditionTenantSuspended); condition != nil {
		t.Fatalf("resume left the gate condition behind: %#v", condition)
	}
}

// Without a gate, gating is not configured. This is the case for deployments
// without tenant administration, so it must keep deriving Jobs.
func TestNilWorkloadGateDoesNotGate(t *testing.T) {
	wf := runningWorkflow("acme")
	scheme := workflowTestScheme(t)
	c := workflowTestClientBuilder(scheme).Build()
	r := &Reconciler{Client: c, Scheme: scheme}

	if _, err := r.ReconcileStateMachine(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	if len(wf.Status.Jobs) != 1 {
		t.Fatalf("nil gate blocked derivation: %#v", wf.Status.Jobs)
	}
}

// A workflow without a tenant label belongs to the default tenant. When the gate
// cannot answer the question the controller must fail open: one store outage
// must not freeze derivation for every unlabeled Workflow.
func TestUnreadableTenantDoesNotGate(t *testing.T) {
	for name, gate := range map[string]*fakeGate{
		"not found":  {err: fmt.Errorf("tenant %q not found", tenant.DefaultID)},
		"store down": {err: errors.New("connection refused")},
	} {
		t.Run(name, func(t *testing.T) {
			wf := runningWorkflow("")
			scheme := workflowTestScheme(t)
			c := workflowTestClientBuilder(scheme).Build()
			r := &Reconciler{Client: c, Scheme: scheme, WorkloadGate: gate}

			if _, err := r.ReconcileStateMachine(context.Background(), wf); err != nil {
				t.Fatal(err)
			}
			if len(wf.Status.Jobs) != 1 {
				t.Fatalf("unreadable tenant blocked derivation: %#v", wf.Status.Jobs)
			}
			if condition := workflowCondition(t, wf, workflowConditionTenantSuspended); condition != nil {
				t.Fatalf("unreadable tenant set the gate condition: %#v", condition)
			}
			if gate.askedFor != tenant.DefaultID {
				t.Fatalf("gate asked about tenant %q, want %q", gate.askedFor, tenant.DefaultID)
			}
		})
	}
}
