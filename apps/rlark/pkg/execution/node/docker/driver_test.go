package docker

import (
	"context"
	"errors"
	"net/http"
	"testing"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type memoryEngine struct {
	containers               map[string]*Container
	serial                   int
	creates, starts, removes int
	failRemove               bool
	afterInspect             func(string)
}

func (e *memoryEngine) ListOwned(_ context.Context, owner string) ([]string, error) {
	var ids []string
	for _, c := range e.containers {
		if c.Config.Labels[groupLabel] == owner {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}
func (e *memoryEngine) Inspect(_ context.Context, id string) (*Container, error) {
	for name, c := range e.containers {
		if id == name || id == c.ID {
			copy := *c
			if e.afterInspect != nil {
				e.afterInspect(id)
			}
			return &copy, nil
		}
	}
	return nil, &HTTPError{Status: http.StatusNotFound}
}
func (e *memoryEngine) Create(_ context.Context, name string, config ContainerConfig) (string, error) {
	if e.containers[name] != nil {
		return "", &HTTPError{Status: http.StatusConflict}
	}
	e.serial++
	c := &Container{ID: name + "-id", Name: "/" + name}
	c.Config.Labels = config.Labels
	c.State.Status = "created"
	e.containers[name] = c
	e.creates++
	return c.ID, nil
}
func (e *memoryEngine) Start(_ context.Context, id string) error {
	for _, c := range e.containers {
		if c.ID == id {
			c.State.Running = true
			c.State.Status = "running"
			e.starts++
			return nil
		}
	}
	return &HTTPError{Status: 404}
}
func (e *memoryEngine) Remove(_ context.Context, id string) error {
	if e.failRemove {
		return errors.New("remove unavailable")
	}
	for name, c := range e.containers {
		if c.ID == id {
			delete(e.containers, name)
			e.removes++
			return nil
		}
	}
	return &HTTPError{Status: 404}
}

func driverPod() *api.UniversalPod {
	controller := true
	return &api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Name: "unit", Namespace: "scope", UID: "pod", Generation: 1, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: "task", UID: "task", Controller: &controller}}}, Spec: api.UniversalPodSpec{Task: api.UniversalPodTaskReference{Namespace: "scope", Name: "task", UID: "task", Generation: 1}, Unit: "replica-0", Runtime: api.UniversalPodRuntimeReference{ID: "docker", Kind: "Docker", Workload: "rlinf.io/universal-pod", Version: "v1"}, Node: api.UniversalPodNodeReference{TenantID: "tenant", ClusterID: "cluster", ClusterUID: "cluster", NodeID: "node", NodeUID: "node"}, Execution: api.UniversalPodExecution{ID: "run", Version: 1}, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: "local:test"}}, RestartPolicy: corev1.RestartPolicyNever}}}}
}

func TestGroupConflictBlocksNewMember(t *testing.T) {
	for _, order := range []string{"main-first", "helper-first"} {
		t.Run(order, func(t *testing.T) {
			p := driverPod()
			e := &memoryEngine{containers: map[string]*Container{}}
			d := &Driver{Engine: e, OwnerToken: "secret"}
			if _, err := d.Reconcile(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			name := containerName(p, "main")
			original := e.containers[name]
			main := p.Spec.Template.Spec.Containers[0]
			main.Args = []string{"updated"}
			helper := corev1.Container{Name: "helper", Image: main.Image}
			p.Spec.Template.Spec.Containers = []corev1.Container{main, helper}
			if order == "helper-first" {
				p.Spec.Template.Spec.Containers = []corev1.Container{helper, main}
			}
			p.Generation++
			p.Spec.Execution.Version++
			for range 2 {
				o, err := d.Reconcile(t.Context(), p)
				if err != nil || o.Reason != "DockerConfigurationConflict" || o.Phase != api.PodPhaseUnknown || o.Terminal {
					t.Fatalf("expected group conflict: %+v %v", o, err)
				}
				if len(e.containers) != 1 || e.containers[name] != original || !original.State.Running || e.creates != 1 || e.starts != 1 || e.removes != 0 {
					t.Fatalf("conflicting update mutated group: %+v", e)
				}
			}
		})
	}
}

func TestTerminalConflictRefreshRequiresOriginalMembers(t *testing.T) {
	p := driverPod()
	e := &memoryEngine{containers: map[string]*Container{}}
	d := &Driver{Engine: e, OwnerToken: "secret"}
	if _, err := d.Reconcile(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	name := containerName(p, "main")
	c := e.containers[name]
	c.State.Running, c.State.Status, c.State.ExitCode = false, "exited", 7
	p.Generation++
	p.Spec.Execution.Version++
	main := p.Spec.Template.Spec.Containers[0]
	main.Args = []string{"exit 0"}
	p.Spec.Template.Spec.Containers = []corev1.Container{{Name: "helper", Image: main.Image}, main}
	for range 3 {
		o, err := d.Reconcile(t.Context(), p)
		if err != nil || !o.Terminal || o.Reason != "TerminalConfigurationConflict" || o.Phase != api.PodPhaseFailed || len(o.Members) != 1 || o.Members[0].ID != c.ID || o.Members[0].ExitCode == nil || *o.Members[0].ExitCode != 7 {
			t.Fatalf("lost original failure: %+v %v", o, err)
		}
		o.ReceivedAt = metav1.Now()
		p.Status.Observation = &o
	}
	c.ID = "replacement"
	if _, err := d.Reconcile(t.Context(), p); err == nil {
		t.Fatal("accepted replacement with same name and exit code")
	}
	delete(e.containers, name)
	if _, err := d.Reconcile(t.Context(), p); err == nil {
		t.Fatal("accepted missing recorded member")
	}
	if e.starts != 1 || e.creates != 1 || e.removes != 0 {
		t.Fatalf("terminal verification mutated group: %+v", e)
	}
}

func TestExitDuringTemplateUpdate(t *testing.T) {
	p := driverPod()
	e := &memoryEngine{containers: map[string]*Container{}}
	d := &Driver{Engine: e, OwnerToken: "secret"}
	if _, err := d.Reconcile(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	c := e.containers[containerName(p, "main")]
	p.Generation++
	p.Spec.Execution.Version++
	p.Spec.Template.Spec.Containers[0].Args = []string{"exit 0"}
	// The member inspection returns a running snapshot, but the process
	// exits before any replacement could be authorized or sent to Docker.
	e.afterInspect = func(id string) {
		if id == containerName(p, "main") {
			c.State.Running, c.State.Status, c.State.ExitCode = false, "exited", 7
			e.afterInspect = nil
		}
	}
	o, err := d.Reconcile(t.Context(), p)
	if err != nil || o.Reason != "DockerConfigurationConflict" || o.Phase != api.PodPhaseUnknown {
		t.Fatalf("running conflict: %+v %v", o, err)
	}
	for range 2 {
		o, err = d.Reconcile(t.Context(), p)
		if err != nil || !o.Terminal || o.Phase != api.PodPhaseFailed || len(o.Members) != 1 || o.Members[0].ExitCode == nil || *o.Members[0].ExitCode != 7 || e.starts != 1 || e.creates != 1 || e.removes != 0 {
			t.Fatalf("lost or repeated failed run: %+v %v engine=%+v", o, err, e)
		}
	}
}

func TestExitBeforeTemplateUpdate(t *testing.T) {
	for _, exit := range []int32{0, 7} {
		p := driverPod()
		e := &memoryEngine{containers: map[string]*Container{}}
		d := &Driver{Engine: e, OwnerToken: "secret"}
		if _, err := d.Reconcile(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		c := e.containers[containerName(p, "main")]
		c.State.Running, c.State.Status, c.State.ExitCode = false, "exited", exit
		p.Generation++
		p.Spec.Execution.Version++
		p.Spec.Template.Spec.Containers[0].Args = []string{"updated"}
		o, err := d.Reconcile(context.Background(), p)
		if err != nil || !o.Terminal || o.Reason != "TerminalConfigurationConflict" || len(o.Members) != 1 || *o.Members[0].ExitCode != exit || (o.Phase == api.PodPhaseFailed) != (exit != 0) || e.starts != 1 || e.removes != 0 {
			t.Fatalf("lost or replayed exit: %+v %v", o, err)
		}
	}
}

func TestNoStartOnDeletionOrUnsupportedAffinity(t *testing.T) {
	p := driverPod()
	e := &memoryEngine{containers: map[string]*Container{}}
	d := &Driver{Engine: e, OwnerToken: "secret"}
	p.Spec.Template.Spec.Affinity = &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{TopologyKey: "kubernetes.io/hostname"}}}}
	if o, err := d.Reconcile(context.Background(), p); err != nil || o.Reason != "UnsupportedDockerTemplate" || e.creates != 0 {
		t.Fatalf("unsupported placement: %+v %v", o, err)
	}
	p.Spec.Template.Spec.Affinity = nil
	now := metav1.Now()
	p.DeletionTimestamp = &now
	if o, err := d.Reconcile(context.Background(), p); err == nil || o.Absent || e.creates != 0 {
		t.Fatal("deletion without stopped intent must wait")
	}
}

func TestDriverRecoveryOwnershipAndCleanup(t *testing.T) {
	ctx := context.Background()
	p := driverPod()
	e := &memoryEngine{containers: map[string]*Container{}}
	d := &Driver{Engine: e, OwnerToken: "secret"}
	if _, err := d.Reconcile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Reconcile(ctx, p); err != nil || e.creates != 1 || e.starts != 1 {
		t.Fatalf("duplicate effects: %v %+v", err, e)
	}
	foreign := &Driver{Engine: e, OwnerToken: "other"}
	p.Spec.Execution.Stopped = true
	if o, err := foreign.Reconcile(ctx, p); err == nil || o.Absent || e.removes != 0 {
		t.Fatalf("foreign cleanup: %+v %v", o, err)
	}
	e.failRemove = true
	if o, err := d.Reconcile(ctx, p); err == nil || o.Absent {
		t.Fatalf("failed cleanup: %+v %v", o, err)
	}
	e.failRemove = false
	// Clearing the template cannot hide the previously created owned member.
	p.Spec.Template.Spec.Containers = nil
	if o, err := d.Reconcile(ctx, p); err != nil || !o.Absent || len(e.containers) != 0 {
		t.Fatalf("whole-run cleanup: %+v %v", o, err)
	}
}

func TestDriverAuthorizationBeforeEffects(t *testing.T) {
	p := driverPod()
	e := &memoryEngine{containers: map[string]*Container{}}
	calls := 0
	d := &Driver{Engine: e, OwnerToken: "secret", Authorize: func(context.Context, *api.UniversalPod) error {
		calls++
		if calls == 2 {
			return errors.New("session revoked")
		}
		return nil
	}}
	if _, err := d.Reconcile(context.Background(), p); err == nil || e.creates != 1 || e.starts != 0 {
		t.Fatalf("authorization fence: %v %+v", err, e)
	}
	d.Authorize = nil
	if _, err := d.Reconcile(context.Background(), p); err != nil || e.creates != 1 || e.starts != 1 {
		t.Fatalf("recover accepted create: %v %+v", err, e)
	}
}

func TestDriverRejectsUnsupportedFields(t *testing.T) {
	for _, change := range []func(*corev1.PodSpec){func(s *corev1.PodSpec) { s.Volumes = []corev1.Volume{{Name: "data"}} }, func(s *corev1.PodSpec) { s.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 80}} }, func(s *corev1.PodSpec) { s.RestartPolicy = corev1.RestartPolicyAlways }, func(s *corev1.PodSpec) {
		s.Containers[0].Env = []corev1.EnvVar{{Name: "SECRET", ValueFrom: &corev1.EnvVarSource{}}}
	}} {
		p := driverPod()
		change(&p.Spec.Template.Spec)
		if ValidateTemplate(p.Spec.Template) == nil {
			t.Fatal("unsupported capability accepted")
		}
	}
}

func TestDriverTerminalEvidenceSurvivesDesiredGeneration(t *testing.T) {
	p := driverPod()
	e := &memoryEngine{containers: map[string]*Container{}}
	d := &Driver{Engine: e, OwnerToken: "secret"}
	if _, err := d.Reconcile(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.containers {
		c.State.Running = false
		c.State.Status = "exited"
	}
	o, err := d.Reconcile(context.Background(), p)
	if err != nil || !o.Terminal {
		t.Fatalf("terminal evidence: %+v %v", o, err)
	}
	o.ReceivedAt = metav1.Now()
	p.Status.Observation = &o
	p.Generation++
	p.Spec.Execution.Version++
	e.containers = map[string]*Container{}
	if _, err := d.Reconcile(context.Background(), p); err == nil || e.creates != 1 {
		t.Fatal("new desired generation implicitly reran terminal execution")
	}
}
