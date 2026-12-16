package resources

import (
	"context"
	"encoding/json"

	jsonpatch "github.com/evanphx/json-patch/v5"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Client contains the typed Kubernetes operations for one resource.
type Client[T any] struct {
	List   func(context.Context, string, metav1.ListOptions) (any, error)
	Get    func(context.Context, string, string, metav1.GetOptions) (*T, error)
	Create func(context.Context, string, *T, metav1.CreateOptions) (*T, error)
	Update func(context.Context, string, *T, metav1.UpdateOptions) (*T, error)
	Patch  func(context.Context, string, string, types.PatchType, []byte, metav1.PatchOptions, ...string) (*T, error)
	Delete func(context.Context, string, string, metav1.DeleteOptions) error
}

// Accessor supplies the existing resource CRUD operations to HTTP adapters.
type Accessor struct {
	List   func(context.Context, string, metav1.ListOptions) (any, error)
	Get    func(context.Context, string, string, metav1.GetOptions) (any, error)
	Create func(context.Context, string, json.RawMessage) (any, error)
	Update func(context.Context, string, string, json.RawMessage) (any, error)
	Patch  func(context.Context, string, string, []byte) (any, error)
	Delete func(context.Context, string, string) error
}

// Accessor binds typed clients without I/O. Update re-reads the resource version;
// patch retains merge-patch semantics and default Kubernetes options.
func (c Client[T]) Accessor() *Accessor {
	return &Accessor{
		List: c.List,
		Get: func(ctx context.Context, ns, name string, opts metav1.GetOptions) (any, error) {
			return c.Get(ctx, ns, name, opts)
		},
		Create: func(ctx context.Context, ns string, body json.RawMessage) (any, error) {
			obj, err := DecodeCreate[T](body)
			if err != nil {
				return nil, err
			}
			return c.Create(ctx, ns, obj, metav1.CreateOptions{})
		},
		Update: func(ctx context.Context, ns, name string, body json.RawMessage) (any, error) {
			current, err := c.Get(ctx, ns, name, metav1.GetOptions{})
			if err != nil {
				return nil, err
			}
			obj, err := DecodeUpdate(body, current)
			if err != nil {
				return nil, err
			}
			return c.Update(ctx, ns, obj, metav1.UpdateOptions{})
		},
		Patch: func(ctx context.Context, ns, name string, data []byte) (any, error) {
			if _, isNode := any(new(T)).(*rlarkiov1alpha1.Node); isNode {
				current, err := c.Get(ctx, ns, name, metav1.GetOptions{})
				if err != nil {
					return nil, err
				}
				// Validate the complete merge result, including null-key removal.
				body, err := json.Marshal(current)
				if err != nil {
					return nil, err
				}
				merged, err := jsonpatch.MergePatch(body, data)
				if err != nil {
					return nil, err
				}
				validated, err := DecodeUpdate(merged, current)
				if err != nil {
					return nil, err
				}
				// Bind validation to the exact object read. Preserve explicit caller
				// preconditions rather than refreshing a stale version silently.
				var patch map[string]json.RawMessage
				if err := json.Unmarshal(data, &patch); err != nil {
					return nil, err
				}
				var metadata map[string]any
				if raw := patch["metadata"]; raw != nil && string(raw) != "null" {
					if err := json.Unmarshal(raw, &metadata); err != nil {
						return nil, err
					}
				}
				if metadata == nil {
					metadata = map[string]any{}
				}
				object := any(validated).(*rlarkiov1alpha1.Node)
				metadata["uid"] = object.UID
				metadata["resourceVersion"] = object.ResourceVersion
				patch["metadata"], err = json.Marshal(metadata)
				if err != nil {
					return nil, err
				}
				data, err = json.Marshal(patch)
				if err != nil {
					return nil, err
				}
			}
			return c.Patch(ctx, ns, name, types.MergePatchType, data, metav1.PatchOptions{})
		},
		Delete: func(ctx context.Context, ns, name string) error {
			return c.Delete(ctx, ns, name, metav1.DeleteOptions{})
		},
	}
}
