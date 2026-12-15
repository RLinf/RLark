package sharedcontrolshim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// NewRunRequest is a trusted control-plane operation, not a node-facing action
// or a Runtime Apply capability. The caller must authorize current Task intent.
type NewRunRequest struct {
	OperationID     string
	Previous        runtime.ObjectRef
	ExpectedVersion string
	Apply           runtime.ApplyRequest
}

// StartNewRun commits an explicit new execution only after predecessor cleanup
// and at a newer Task generation. The previous UID prevents late operations
// from being applied to another run; retry of the current operation is idempotent.
func (p *Provider) StartNewRun(ctx context.Context, req NewRunRequest) (runtime.ApplyResult, error) {
	if req.OperationID == "" || req.ExpectedVersion == "" || req.Apply.Current != nil {
		return runtime.ApplyResult{}, fault.New(fault.InvalidArgument, "new run requires operation ID, predecessor CAS and no current Apply reference")
	}
	if err := validateTask(req.Apply.Task); err != nil {
		return runtime.ApplyResult{}, err
	}
	if err := distributed.ValidateDesired(req.Apply.Task, req.Apply.Desired); err != nil {
		return runtime.ApplyResult{}, fault.Wrap(fault.FailedPrecondition, "validate new-run target", err)
	}
	namespace, name, err := distributed.ManifestIdentity(req.Apply.Desired.Manifest)
	if err != nil {
		return runtime.ApplyResult{}, fault.Wrap(fault.InvalidArgument, "validate new-run manifest", err)
	}
	key := p.objectKey(req.Apply.Desired.Kind, namespace, name)
	if req.Previous.ID != key || req.Previous.RuntimeID != p.info.ID {
		return runtime.ApplyResult{}, fault.New(fault.Conflict, "new-run predecessor scope changed")
	}
	data, err := json.Marshal(struct {
		Task     runtime.TaskIdentity
		Desired  runtime.DesiredObject
		Revision runtime.ExecutionRevision
	}{req.Apply.Task, req.Apply.Desired, req.Apply.Revision})
	if err != nil {
		return runtime.ApplyResult{}, fmt.Errorf("encode new-run request: %w", err)
	}
	digest := sha256.Sum256(data)
	requestDigest := hex.EncodeToString(digest[:])
	a, err := p.store.Get(ctx, key)
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	if a.Scope != p.scope || !owned(a, req.Apply.Task) {
		return runtime.ApplyResult{}, fault.New(fault.PermissionDenied, "new-run ownership changed")
	}
	if op := a.RunOperation; op != nil && op.ID == req.OperationID && op.PreviousUID == req.Previous.UID {
		if op.RequestDigest != requestDigest {
			return runtime.ApplyResult{}, fault.New(fault.Conflict, "operation ID reused with different target")
		}
		return runtime.ApplyResult{Ref: a.Ref, Object: controlObject(a)}, nil
	}
	if a.Ref != req.Previous || a.ResourceVersion != req.ExpectedVersion {
		return runtime.ApplyResult{}, fault.New(fault.Conflict, "new-run predecessor changed")
	}
	if !distributed.CleanupConfirmed(a) || req.Apply.Task.Generation <= a.Task.Generation {
		return runtime.ApplyResult{}, fault.New(fault.FailedPrecondition, "new run requires confirmed cleanup and a newer Task generation")
	}
	node, err := p.placement.Node(ctx, req.Apply)
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	if node != a.NodeIdentity() {
		return runtime.ApplyResult{}, fault.New(fault.Conflict, "new run cannot move to another node")
	}
	uid, err := newUID()
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	a.RunOperation = &distributed.RunOperation{ID: req.OperationID, PreviousUID: a.Ref.UID, RequestDigest: requestDigest}
	a.Ref.UID = uid
	a.Version++
	a.Task, a.Desired, a.Revision = req.Apply.Task, req.Apply.Desired, req.Apply.Revision
	a.Stopped, a.Compacted, a.Observation = false, false, nil
	a, err = p.store.Update(ctx, a)
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	return runtime.ApplyResult{Ref: a.Ref, Object: controlObject(a)}, nil
}

// CompactCleaned reclaims manifest payload while keeping the replay barrier.
// It never deletes the key, identities, operation receipt or cleanup evidence.
func (p *Provider) CompactCleaned(ctx context.Context, ref runtime.ObjectRef, expectedVersion string) error {
	a, err := p.store.Get(ctx, ref.ID)
	if err != nil {
		return err
	}
	if a.Scope != p.scope || a.Ref != ref || ref.RuntimeID != p.info.ID {
		return fault.New(fault.Conflict, "compaction identity changed")
	}
	if a.Compacted {
		return nil
	}
	if a.ResourceVersion != expectedVersion || expectedVersion == "" {
		return fault.New(fault.Conflict, "compaction record changed")
	}
	if !distributed.CleanupConfirmed(a) {
		return fault.New(fault.FailedPrecondition, "compaction requires confirmed cleanup")
	}
	a.Desired = distributed.CompactDesired(a)
	a.Compacted = true
	_, err = p.store.Update(ctx, a)
	return err
}

// RecoverControlState validates a complete scoped snapshot after reconstruction.
// It does not adopt local backend objects or infer absent records as cleanup.
func (p *Provider) RecoverControlState(ctx context.Context) ([]distributed.Assignment, error) {
	records, err := p.store.List(ctx)
	if err != nil {
		return nil, err
	}
	var scoped []distributed.Assignment
	for _, a := range records {
		if a.Scope != p.scope || a.Ref.RuntimeID != p.info.ID {
			continue
		}
		if err := a.Validate(); err != nil {
			return nil, fault.Wrap(fault.FailedPrecondition, "recover shared target", err)
		}
		scoped = append(scoped, a)
	}
	return scoped, nil
}
