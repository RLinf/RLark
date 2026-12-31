package universalpod

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/workload"
	corev1 "k8s.io/api/core/v1"
)

func compileRequest() workload.CompileRequest {
	return workload.CompileRequest{Runtime: runtime.Info{ID: "docker", Kind: RuntimeDocker}, Task: coordination.TaskSnapshot{
		Identity:         runtime.TaskIdentity{Logical: runtime.LogicalTaskID{Namespace: "rlark-c", Name: "task"}, ObjectUID: "task-uid", Generation: 1},
		WorkloadSelector: coordination.WorkloadSelector{Type: WorkloadType, Version: Version}, CarrierSelector: coordination.CarrierSelector{Type: CarrierType, Version: Version},
		Configuration: coordination.WorkloadConfiguration{Carrier: coordination.VersionedConfiguration{Type: CarrierType, Version: Version, Parameters: json.RawMessage(`{"replicas":2}`)}, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "main", Image: "busybox"}, {Name: "sidecar", Image: "busybox"}}}}},
	}}
}

func TestOldConfigurationCannotSatisfyNewTask(t *testing.T) {
	a := &Adapter{}
	p, err := a.Compile(context.Background(), compileRequest())
	if err != nil {
		t.Fatal(err)
	}
	var req workload.ObserveRequest
	req.Plan.Objects = p.Objects
	req.Instances.Instances = []runtime.Instance{{Phase: "Succeeded", Reason: "TerminalConfigurationConflict", Message: "new run required"}, {Phase: "Succeeded"}}
	if o, err := a.Observe(context.Background(), req); err != nil || o.Phase != "Pending" || o.Message == "" {
		t.Fatalf("old success satisfied changed Task: %+v %v", o, err)
	}
	req.Instances.Instances[1].Phase = "Failed"
	if o, err := a.Observe(context.Background(), req); err != nil || o.Phase != "Failed" {
		t.Fatalf("failure hidden by pending replica: %+v %v", o, err)
	}
}

func TestCompileGroupsDeterministically(t *testing.T) {
	a := &Adapter{}
	req := compileRequest()
	p, err := a.Compile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := a.Compile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p, again) || len(p.Objects) != 2 || p.CompiledHash == "" {
		t.Fatalf("unstable or incomplete plan: %+v", p)
	}
	for _, object := range p.Objects {
		_, _, def, err := ParseDefinition(object.Manifest)
		if err != nil {
			t.Fatal(err)
		}
		if len(def.Template.Spec.Containers) != 2 || def.Template.Spec.NodeName != "node-a" || object.Ownership.OwnerKey != "task-uid" {
			t.Fatalf("lost group definition: %+v", def)
		}
	}
	req.Task.Configuration.Template.Spec.Containers[0].Image = "different"
	changed, err := a.Compile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if changed.CompiledHash == p.CompiledHash {
		t.Fatal("template change did not affect digest")
	}
	_, name, _, _ := ParseDefinition(p.Objects[0].Manifest)
	_, changedName, _, _ := ParseDefinition(changed.Objects[0].Manifest)
	if name != changedName {
		t.Fatal("template update changed stable unit name")
	}
	req.Task.Identity.ObjectUID = "replacement"
	replaced, err := a.Compile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, replacementName, _, _ := ParseDefinition(replaced.Objects[0].Manifest)
	if name == replacementName {
		t.Fatal("replacement Task reused old unit identity")
	}
}

func TestCompileRejectsUnsupportedConfiguration(t *testing.T) {
	for _, parameters := range []string{`{}`, `null`, `{"replicas":-1}`, `{"replicas":1001}`, `{"replicas":1.5}`, `{"replicas":2,"extra":true}`, `{"replicas":2} {}`} {
		t.Run(parameters, func(t *testing.T) {
			req := compileRequest()
			req.Task.Configuration.Carrier.Parameters = json.RawMessage(parameters)
			if _, err := (&Adapter{}).Compile(context.Background(), req); err == nil {
				t.Fatal("accepted invalid carrier")
			}
		})
	}
	for _, tc := range []struct {
		name   string
		modify func(*workload.CompileRequest)
	}{
		{"runtime", func(r *workload.CompileRequest) { r.Runtime.Kind = "Raw" }},
		{"workload", func(r *workload.CompileRequest) { r.Task.WorkloadSelector.Type = "Ray" }},
		{"environment", func(r *workload.CompileRequest) {
			r.Task.LocalEnvironments = []coordination.LocalEnvironmentDeclaration{{Type: "ssh"}}
		}},
		{"parameters", func(r *workload.CompileRequest) {
			r.Task.Configuration.Parameters = json.RawMessage(`{"ignored":true}`)
		}},
		{"empty", func(r *workload.CompileRequest) { r.Task.Configuration.Template.Spec.Containers = nil }},
		{"duplicate", func(r *workload.CompileRequest) { r.Task.Configuration.Template.Spec.Containers[1].Name = "main" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := compileRequest()
			tc.modify(&r)
			if _, err := (&Adapter{}).Compile(context.Background(), r); err == nil {
				t.Fatal("unsupported input accepted")
			}
		})
	}
}

func TestInventoryDoesNotDependOnReplicaConfiguration(t *testing.T) {
	r := compileRequest()
	a := &Adapter{}
	i, err := a.Inventory(context.Background(), workload.InventoryRequest{Task: r.Task.Identity, Runtime: r.Runtime, Carrier: r.Task.CarrierSelector})
	if err != nil {
		t.Fatal(err)
	}
	if len(i.Candidates) != int(MaxReplicas) {
		t.Fatal("incomplete bounded identity inventory")
	}
	seen := map[string]bool{}
	for _, c := range i.Candidates {
		if seen[c.Name] || c.Name == "" || c.Ownership.OwnerKey != r.Task.Identity.ObjectUID {
			t.Fatal("invalid cleanup candidate")
		}
		seen[c.Name] = true
	}
}

func TestZeroReplicasAndEmptyParameters(t *testing.T) {
	r := compileRequest()
	r.Task.Configuration.Parameters = json.RawMessage("{ \n }")
	r.Task.Configuration.Carrier.Parameters = json.RawMessage(`{"replicas":0}`)
	p, err := (&Adapter{}).Compile(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Objects) != 0 {
		t.Fatal("zero replicas created groups")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&Adapter{}).Compile(ctx, r); err != context.Canceled {
		t.Fatalf("cancellation not preserved: %v", err)
	}
}
