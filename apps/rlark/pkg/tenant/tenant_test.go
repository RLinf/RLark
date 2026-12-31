package tenant

import (
	"context"
	"errors"
	"maps"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestIDOfLabeledResource(t *testing.T) {
	labeled := &metav1.ObjectMeta{Labels: map[string]string{IDLabel: "te-e55f134d72aa4da6"}}
	if got := IDOf(labeled); got != "te-e55f134d72aa4da6" {
		t.Fatalf("IDOf() = %q, want %q", got, "te-e55f134d72aa4da6")
	}
}

func TestIDOfDefaultsLegacyResources(t *testing.T) {
	legacy := &metav1.ObjectMeta{Name: "legacy"}
	if got := IDOf(legacy); got != DefaultID {
		t.Fatalf("IDOf() = %q, want %q", got, DefaultID)
	}
}

func TestInheritTenantMetadata(t *testing.T) {
	parent := &metav1.ObjectMeta{Labels: map[string]string{IDLabel: "team"}, Annotations: map[string]string{CreatedByAnnotation: "u-1", CreatedByUsernameAnnotation: "alice"}}
	child := &metav1.ObjectMeta{Labels: map[string]string{"keep": "true"}}
	Inherit(parent, child)
	if child.Labels[IDLabel] != "team" || child.Labels["keep"] != "true" {
		t.Fatalf("unexpected child labels: %v", child.Labels)
	}
	if child.Annotations[CreatedByAnnotation] != "u-1" || child.Annotations[CreatedByUsernameAnnotation] != "alice" {
		t.Fatalf("unexpected child annotations: %v", child.Annotations)
	}
}

func TestInheritReplacesChildCreatorAnnotations(t *testing.T) {
	for _, tt := range []struct {
		name   string
		parent map[string]string
	}{
		{name: "unrecorded"},
		{name: "ID only", parent: map[string]string{CreatedByAnnotation: "u-1"}},
		{name: "username only", parent: map[string]string{CreatedByUsernameAnnotation: "alice"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parent := &metav1.ObjectMeta{Annotations: tt.parent}
			original := map[string]string{CreatedByAnnotation: "stale-id", CreatedByUsernameAnnotation: "stale-name", "keep": "true"}
			child := &metav1.ObjectMeta{Annotations: original}
			want := map[string]string{"keep": "true"}
			maps.Copy(want, tt.parent)
			for range 2 {
				Inherit(parent, child)
				if !maps.Equal(child.Annotations, want) {
					t.Fatalf("child annotations = %v, want %v", child.Annotations, want)
				}
			}
			if original[CreatedByAnnotation] != "stale-id" || original[CreatedByUsernameAnnotation] != "stale-name" {
				t.Fatal("Inherit mutated the original annotation map")
			}
		})
	}
}

func TestSetIdentityRecordsUsernameSnapshot(t *testing.T) {
	object := &metav1.ObjectMeta{}
	SetIdentity(object, "", "u-1", " alice ")
	if object.Labels[IDLabel] != DefaultID {
		t.Fatalf("tenant label = %q, want %q", object.Labels[IDLabel], DefaultID)
	}
	if object.Annotations[CreatedByAnnotation] != "u-1" {
		t.Fatalf("created-by = %q", object.Annotations[CreatedByAnnotation])
	}
	if object.Annotations[CreatedByUsernameAnnotation] != "alice" {
		t.Fatalf("created-by-username = %q, want the trimmed snapshot", object.Annotations[CreatedByUsernameAnnotation])
	}
}

func TestSetIdentityLeavesAnnotationsAloneWhenNoCreator(t *testing.T) {
	// A system created object carries no creator. Writing an empty annotation
	// would make "unrecorded" indistinguishable from "created by an empty id".
	object := &metav1.ObjectMeta{Annotations: map[string]string{"keep": "true"}}
	SetIdentity(object, "team", " ", "")
	if object.Labels[IDLabel] != "team" {
		t.Fatalf("tenant label = %q, want team", object.Labels[IDLabel])
	}
	if len(object.Annotations) != 1 || object.Annotations["keep"] != "true" {
		t.Fatalf("annotations = %v, want them untouched", object.Annotations)
	}
}

func TestStaticProviderDefaults(t *testing.T) {
	provider := StaticProvider{}
	namespace, err := provider.ResolveNamespace(context.Background(), "", "cluster")
	if err != nil || namespace != DefaultNamespace {
		t.Fatalf("ResolveNamespace() = %q, %v", namespace, err)
	}
}

func TestStaticProviderClusterOverride(t *testing.T) {
	provider := StaticProvider{}
	namespace, err := provider.ResolveNamespace(context.Background(), "", "cluster")
	if err != nil {
		t.Fatalf("ResolveNamespace() error: %v", err)
	}
	if namespace != DefaultNamespace {
		t.Fatalf("ResolveNamespace() = %q, want %q", namespace, DefaultNamespace)
	}
	tenant, err := provider.Get(context.Background(), DefaultID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if tenant.Name != "Default" {
		t.Fatalf("Get().Name = %q, want Default", tenant.Name)
	}
	if _, err := provider.Get(context.Background(), "te-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := provider.ResolveNamespace(context.Background(), "te-missing", "cluster"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ResolveNamespace(missing) error = %v, want ErrNotFound", err)
	}
}

func TestResolveNamespaceFor(t *testing.T) {
	cases := []struct {
		name    string
		tenant  Tenant
		cluster string
		want    string
	}{
		{"business tenant workload namespace", Tenant{ID: "te-e55f134d72aa4da6"}, "c1", "ns-te-e55f134d72aa4da6"},
		{"cluster override wins", Tenant{DefaultNamespace: "team", ClusterNamespaces: map[string]string{"c1": "team-c1"}}, "c1", "team-c1"},
		{"other cluster falls back to default", Tenant{DefaultNamespace: "team", ClusterNamespaces: map[string]string{"c1": "team-c1"}}, "c2", "team"},
		{"default tenant workload namespace", Tenant{ID: DefaultID, ClusterNamespaces: map[string]string{"c1": "team-c1"}}, "c2", DefaultNamespace},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ResolveNamespaceFor(tc.tenant, tc.cluster); err != nil || got != tc.want {
				t.Fatalf("ResolveNamespaceFor() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestResolveNamespaceForInvalidFallback(t *testing.T) {
	if ns, err := ResolveNamespaceFor(Tenant{ID: "invalid"}, "c1"); ns != "" || err == nil {
		t.Fatalf("ResolveNamespaceFor() = %q, %v; want an error", ns, err)
	}
}

func TestWorkloadNamespaceUsesEntireStableID(t *testing.T) {
	for id, want := range map[string]string{
		"default": "ns-default", "te-0123456789abcdef": "ns-te-0123456789abcdef",
		"": "", "te-short": "", "te-0123456789abcdeF": "", "rlark-system": "", "DEFAULT": "",
	} {
		got, err := WorkloadNamespace(id)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("WorkloadNamespace(%q)=%q,%v; want %q", id, got, err, want)
		}
	}
}
