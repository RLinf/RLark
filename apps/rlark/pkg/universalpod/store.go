package universalpod

import (
	"context"
	"fmt"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Store exposes the resource itself, not a parallel assignment representation.
// Callers supply explicit namespaces; node-facing authorization belongs at the
// Server boundary and must not expose this trusted management client.
type Store interface {
	Get(context.Context, string, string) (*api.UniversalPod, error)
	List(context.Context, string) ([]api.UniversalPod, error)
	Create(context.Context, *api.UniversalPod) (*api.UniversalPod, error)
	Update(context.Context, *api.UniversalPod) (*api.UniversalPod, error)
	UpdateStatus(context.Context, *api.UniversalPod) (*api.UniversalPod, error)
	Delete(context.Context, *api.UniversalPod) error
}

type APIStore struct{ client versioned.Interface }

func NewStore(client versioned.Interface) (*APIStore, error) {
	if client == nil {
		return nil, fmt.Errorf("UniversalPod store requires a management API client")
	}
	return &APIStore{client: client}, nil
}

var _ Store = (*APIStore)(nil)

func (s *APIStore) Get(ctx context.Context, namespace, name string) (*api.UniversalPod, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("UniversalPod namespace and name are required")
	}
	return s.client.RlinfV1alpha1().UniversalPods(namespace).Get(ctx, name, metav1.GetOptions{})
}

// List returns a complete snapshot or an error, including when a later page fails.
func (s *APIStore) List(ctx context.Context, namespace string) ([]api.UniversalPod, error) {
	if namespace == "" {
		return nil, fmt.Errorf("UniversalPod namespace is required")
	}
	var result []api.UniversalPod
	options := metav1.ListOptions{Limit: 500}
	for {
		page, err := s.client.RlinfV1alpha1().UniversalPods(namespace).List(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("list UniversalPods: %w", err)
		}
		result = append(result, page.Items...)
		if page.Continue == "" {
			return result, nil
		}
		options.Continue = page.Continue
	}
}

func (s *APIStore) Create(ctx context.Context, pod *api.UniversalPod) (*api.UniversalPod, error) {
	if pod == nil || pod.Namespace == "" || pod.Name == "" || pod.UID != "" || pod.ResourceVersion != "" {
		return nil, fmt.Errorf("create requires a named UniversalPod without persisted identity")
	}
	if err := Validate(pod); err != nil {
		return nil, err
	}
	return s.client.RlinfV1alpha1().UniversalPods(pod.Namespace).Create(ctx, pod.DeepCopy(), metav1.CreateOptions{})
}

func persisted(pod *api.UniversalPod) error {
	if pod == nil || pod.Namespace == "" || pod.Name == "" || pod.UID == "" || pod.ResourceVersion == "" {
		return fmt.Errorf("UniversalPod mutation requires namespace, name, UID and resourceVersion")
	}
	return nil
}

func (s *APIStore) Update(ctx context.Context, pod *api.UniversalPod) (*api.UniversalPod, error) {
	if err := persisted(pod); err != nil {
		return nil, err
	}
	current, err := s.Get(ctx, pod.Namespace, pod.Name)
	if err != nil {
		return nil, err
	}
	if current.UID != pod.UID || current.ResourceVersion != pod.ResourceVersion {
		return nil, apierrors.NewConflict(api.GroupVersion.WithResource("universalpods").GroupResource(), pod.Name, fmt.Errorf("UniversalPod changed before desired-state update"))
	}
	if err := ValidateTransition(current, pod); err != nil {
		return nil, err
	}
	return s.client.RlinfV1alpha1().UniversalPods(pod.Namespace).Update(ctx, pod.DeepCopy(), metav1.UpdateOptions{})
}

func (s *APIStore) UpdateStatus(ctx context.Context, pod *api.UniversalPod) (*api.UniversalPod, error) {
	if err := persisted(pod); err != nil {
		return nil, err
	}
	current, err := s.Get(ctx, pod.Namespace, pod.Name)
	if err != nil {
		return nil, err
	}
	if current.UID != pod.UID || current.ResourceVersion != pod.ResourceVersion {
		return nil, apierrors.NewConflict(api.GroupVersion.WithResource("universalpods").GroupResource(), pod.Name, fmt.Errorf("UniversalPod changed before observation publication"))
	}
	if pod.Status.Observation == nil {
		return nil, fmt.Errorf("UniversalPod observation required")
	}
	if err := ValidateObservation(current, *pod.Status.Observation); err != nil {
		return nil, err
	}
	return s.client.RlinfV1alpha1().UniversalPods(pod.Namespace).UpdateStatus(ctx, pod.DeepCopy(), metav1.UpdateOptions{})
}

// Delete fences both the object incarnation and the snapshot being deleted.
// Acceptance does not establish backend absence or authorize finalizer removal.
func (s *APIStore) Delete(ctx context.Context, pod *api.UniversalPod) error {
	if err := persisted(pod); err != nil {
		return err
	}
	uid, rv := types.UID(pod.UID), pod.ResourceVersion
	return s.client.RlinfV1alpha1().UniversalPods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv},
	})
}
