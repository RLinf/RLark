package kubernetesstoreshim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
)

const storeMarker = "rlark.io/shared-execution-store"
const storeFormat = "v2"

// KubernetesStore persists private control records in a dedicated namespace.
// It is an internal storage format, not a public resource contract. ConfigMaps
// must never contain credential material. Node clients must not receive this
// namespace's CRUD credentials. Constructor performs no I/O.
type KubernetesStore struct {
	client    kubernetes.Interface
	namespace string
}

func NewKubernetesStore(client kubernetes.Interface, namespace string) (*KubernetesStore, error) {
	if client == nil || namespace == "" {
		return nil, fmt.Errorf("shared execution store requires client and dedicated namespace")
	}
	return &KubernetesStore{client: client, namespace: namespace}, nil
}

func recordName(key string) string {
	digest := sha256.Sum256([]byte(key))
	return "execution-" + hex.EncodeToString(digest[:])
}

func decodeRecord(cm *corev1.ConfigMap) (distributed.Assignment, error) {
	var record distributed.Assignment
	if cm.Labels[storeMarker] != storeFormat {
		return record, fault.New(fault.Conflict, "foreign shared execution record")
	}
	if err := json.Unmarshal([]byte(cm.Data["assignment.json"]), &record); err != nil {
		return record, fault.Wrap(fault.FailedPrecondition, "decode shared execution record", err)
	}
	if record.Key == "" || recordName(record.Key) != cm.Name || record.Ref.UID == "" || record.NodeID == "" || record.Version < 1 || record.Task.ObjectUID == "" {
		return distributed.Assignment{}, fault.New(fault.FailedPrecondition, "invalid shared execution record identity")
	}
	if err := record.Validate(); err != nil {
		return distributed.Assignment{}, fault.Wrap(fault.FailedPrecondition, "validate execution record", err)
	}
	record.ResourceVersion = cm.ResourceVersion
	return record, nil
}

func (s *KubernetesStore) Get(ctx context.Context, key string) (distributed.Assignment, error) {
	cm, err := s.client.CoreV1().ConfigMaps(s.namespace).Get(ctx, recordName(key), metav1.GetOptions{})
	if err != nil {
		return distributed.Assignment{}, fmt.Errorf("get execution record: %w", err)
	}
	return decodeRecord(cm)
}

func (s *KubernetesStore) List(ctx context.Context) ([]distributed.Assignment, error) {
	var records []distributed.Assignment
	// Include unsupported versions so a format mismatch cannot disappear from
	// inventory and be mistaken for successful absence.
	options := metav1.ListOptions{LabelSelector: storeMarker, Limit: 500}
	for {
		page, err := s.client.CoreV1().ConfigMaps(s.namespace).List(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("list execution records: %w", err)
		}
		for i := range page.Items {
			record, err := decodeRecord(&page.Items[i])
			if err != nil {
				return nil, err // Never return a successful partial snapshot.
			}
			records = append(records, record)
		}
		if page.Continue == "" {
			return records, nil
		}
		options.Continue = page.Continue
	}
}

func (s *KubernetesStore) Create(ctx context.Context, record distributed.Assignment) (distributed.Assignment, error) {
	return s.write(ctx, record, true)
}

func (s *KubernetesStore) Update(ctx context.Context, record distributed.Assignment) (distributed.Assignment, error) {
	return s.write(ctx, record, false)
}

func (s *KubernetesStore) write(ctx context.Context, record distributed.Assignment, create bool) (distributed.Assignment, error) {
	var cm *corev1.ConfigMap
	if create {
		if record.ResourceVersion != "" {
			return distributed.Assignment{}, fault.New(fault.InvalidArgument, "create requires no resource version")
		}
		cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: recordName(record.Key), Namespace: s.namespace, Labels: map[string]string{storeMarker: storeFormat}}}
	} else {
		var err error
		cm, err = s.client.CoreV1().ConfigMaps(s.namespace).Get(ctx, recordName(record.Key), metav1.GetOptions{})
		if err != nil {
			return distributed.Assignment{}, fmt.Errorf("read execution record before update: %w", err)
		}
		current, err := decodeRecord(cm)
		if err != nil {
			return distributed.Assignment{}, err
		}
		if record.ResourceVersion == "" || current.ResourceVersion != record.ResourceVersion {
			return distributed.Assignment{}, fault.New(fault.Conflict, "execution record changed")
		}
		if err := distributed.ValidateTransition(current, record); err != nil {
			return distributed.Assignment{}, fault.Wrap(fault.Conflict, "invalid execution transition", err)
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		return distributed.Assignment{}, fmt.Errorf("encode execution record: %w", err)
	}
	cm.Data = map[string]string{"assignment.json": string(data)}
	if _, err := decodeRecord(cm); err != nil {
		return distributed.Assignment{}, err
	}
	if create {
		cm, err = s.client.CoreV1().ConfigMaps(s.namespace).Create(ctx, cm, metav1.CreateOptions{})
	} else {
		cm, err = s.client.CoreV1().ConfigMaps(s.namespace).Update(ctx, cm, metav1.UpdateOptions{})
	}
	if err != nil {
		return distributed.Assignment{}, fmt.Errorf("persist execution record: %w", err)
	}
	return decodeRecord(cm)
}
