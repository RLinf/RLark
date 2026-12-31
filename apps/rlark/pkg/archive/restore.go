package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// JobClient creates restored Jobs in the authoritative management API.
type JobClient interface {
	Create(context.Context, *api.Job) (*api.Job, error)
}
type kubeJobs struct{ client versioned.Interface }

func NewJobClient(c versioned.Interface) JobClient { return kubeJobs{c} }
func (c kubeJobs) Create(ctx context.Context, job *api.Job) (*api.Job, error) {
	if !job.Spec.Suspended {
		if err := nodeplacement.ValidateJob(ctx, c.client, job); err != nil {
			var placement *nodeplacement.JobPlacementError
			if errors.As(err, &placement) {
				return nil, fmt.Errorf("restore placement: %w: %w", ErrConflict, err)
			}
			return nil, err
		}
	}
	return c.client.RlinfV1alpha1().Jobs().Create(ctx, job, metav1.CreateOptions{})
}

// RestoreJob synchronously recreates a Job from its latest saved state. It does
// not record an operation, adopt an existing target, or retry external effects.
func (s *Postgres) RestoreJob(ctx context.Context, req archiveapi.RestoreRequest, name string, jobs JobClient) (*api.Job, error) {
	if len(validation.IsDNS1123Subdomain(name)) > 0 || req.SourceUID == "" || req.SourceRevision == "" {
		return nil, ErrInvalid
	}
	source, err := s.Get(ctx, Lookup{Scope: req.Scope, Ref: Ref{Kind: "jobs", Name: name}})
	if err != nil {
		return nil, err
	}
	// Build from this same in-memory snapshot. A concurrent archive update
	// cannot substitute new placement or a different Job after this check.
	if source.Ref.UID != req.SourceUID || source.Revision != req.SourceRevision {
		return nil, ErrConflict
	}
	job, err := buildJob(source, name, req.ReplacementSpec)
	if err != nil {
		return nil, err
	}
	return jobs.Create(ctx, job)
}

// buildJob copies workload intent without replaying runtime identity or status.
func buildJob(source *Snapshot, name string, replacement *api.JobSpec) (*api.Job, error) {
	var archived api.Job
	if err := json.Unmarshal(source.Object, &archived); err != nil {
		return nil, fmt.Errorf("decode saved Job: %w", err)
	}
	var envelope struct {
		Spec json.RawMessage `json:"spec"`
	}
	if json.Unmarshal(source.Object, &envelope) != nil {
		return nil, ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(envelope.Spec))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&archived.Spec); err != nil {
		return nil, fmt.Errorf("unsupported saved Job intent: %w", ErrInvalid)
	}
	if len(archived.OwnerReferences) > 0 {
		return nil, fmt.Errorf("owned Jobs require parent restoration: %w", ErrConflict)
	}
	if replacement != nil {
		archived.Spec = *replacement.DeepCopy()
	}
	if len(archived.Spec.Tasks) == 0 {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, task := range archived.Spec.Tasks {
		if task.Name == "" || seen[task.Name] {
			return nil, ErrInvalid
		}
		seen[task.Name] = true
		if err := nodemetadata.ValidateSelector(task.Placement.NodeSelector); err != nil {
			return nil, fmt.Errorf("saved Task placement: %w: %w", err, ErrInvalid)
		}
	}
	for i := range archived.Spec.Tasks {
		archived.Spec.Tasks[i].DownstreamName = ""
		archived.Spec.Tasks[i].DrainRequests = nil
	}
	labels := map[string]string{tenant.IDLabel: source.Tenant}
	annotations := map[string]string{}
	for key, value := range archived.Labels {
		if !systemMetadata(key) {
			labels[key] = value
		}
	}
	for key, value := range archived.Annotations {
		if key == tenant.CreatedByAnnotation || key == tenant.CreatedByUsernameAnnotation || !systemMetadata(key) {
			annotations[key] = value
		}
	}
	if original := archived.Annotations[api.JobOriginalCreatedAtAnnotation]; original != "" {
		annotations[api.JobOriginalCreatedAtAnnotation] = original
	} else if !archived.CreationTimestamp.IsZero() {
		annotations[api.JobOriginalCreatedAtAnnotation] = archived.CreationTimestamp.UTC().Format(time.RFC3339)
	}
	job := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels, Annotations: annotations}, Spec: archived.Spec}
	// Restore the template without dispatching it before the caller's write.
	job.Spec.Suspended = true
	return job, nil
}

func systemMetadata(key string) bool {
	switch key {
	case "rlark.io/display-name", "rlark.io/job-type":
		return false
	}
	if key == nodemetadata.SkipSync {
		return true
	}
	domain, _, qualified := strings.Cut(key, "/")
	if !qualified {
		return false
	}
	for _, reserved := range []string{"rlark.io", "rlinf.io", "kubernetes.io", "k8s.io"} {
		if domain == reserved || strings.HasSuffix(domain, "."+reserved) {
			return true
		}
	}
	return false
}
