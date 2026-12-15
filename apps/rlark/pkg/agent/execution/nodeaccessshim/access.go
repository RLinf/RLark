// Package nodeaccessshim binds node-facing execution access to a trusted,
// currently authenticated session. It does not implement node enrollment.
package nodeaccessshim

import (
	"context"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// Session is returned by a trusted adapter, never decoded from a node request.
// Read/observe access requires an active session; start and cleanup additionally
// require their independent grants. RuntimeID is a control registration ID.
type Session struct {
	ID        string
	Node      distributed.NodeIdentity
	RuntimeID runtime.ID
	Execute   bool
	Cleanup   bool
}

// SessionResolver validates the bound credential and active session against
// current authoritative state on every call. Expired/replaced sessions fail.
// The production node-service adapter must reuse existing certificate/Lease
// validation and obtain grants from control policy, not node request fields.
type SessionResolver interface {
	Resolve(context.Context) (Session, error)
}

type Access struct {
	store    distributed.Store
	subject  Session
	sessions SessionResolver
	now      func() time.Time
}

func New(store distributed.Store, subject Session, sessions SessionResolver, now func() time.Time) (*Access, error) {
	if store == nil || sessions == nil || now == nil || subject.ID == "" || subject.RuntimeID == "" {
		return nil, fmt.Errorf("node access requires store, session identity, resolver and server clock")
	}
	if err := subject.Node.Validate(); err != nil {
		return nil, err
	}
	return &Access{store: store, subject: subject, sessions: sessions, now: now}, nil
}

func (a *Access) session(ctx context.Context) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	current, err := a.sessions.Resolve(ctx)
	if err != nil {
		return Session{}, err
	}
	if current.ID != a.subject.ID || current.Node != a.subject.Node || current.RuntimeID != a.subject.RuntimeID {
		return Session{}, fault.New(fault.PermissionDenied, "execution session identity changed")
	}
	return current, nil
}

func (a *Access) owns(record distributed.Assignment) bool {
	return record.NodeIdentity() == a.subject.Node && record.Ref.RuntimeID == a.subject.RuntimeID
}

func (a *Access) List(ctx context.Context) ([]distributed.Assignment, error) {
	if _, err := a.session(ctx); err != nil {
		return nil, err
	}
	records, err := a.store.List(ctx)
	if err != nil {
		return nil, err
	}
	var result []distributed.Assignment
	for _, record := range records {
		if a.owns(record) {
			if err := record.Validate(); err != nil {
				return nil, fault.Wrap(fault.FailedPrecondition, "validate node target", err)
			}
			result = append(result, record)
		}
	}
	if _, err := a.session(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

func (a *Access) Get(ctx context.Context, key string) (distributed.Assignment, error) {
	if _, err := a.session(ctx); err != nil {
		return distributed.Assignment{}, err
	}
	record, err := a.store.Get(ctx, key)
	if err != nil {
		return distributed.Assignment{}, err
	}
	if !a.owns(record) {
		return distributed.Assignment{}, fault.New(fault.PermissionDenied, "execution target belongs to another node scope")
	}
	if err := record.Validate(); err != nil {
		return distributed.Assignment{}, fault.Wrap(fault.FailedPrecondition, "validate node target", err)
	}
	if _, err := a.session(ctx); err != nil {
		return distributed.Assignment{}, err
	}
	return record, nil
}

// Check implements distributed.Authority using current grants, not the grants
// captured when access was constructed. It is cooperative, not backend fencing.
func (a *Access) Check(ctx context.Context, record distributed.Assignment, cleanup bool) error {
	session, err := a.session(ctx)
	if err != nil {
		return err
	}
	if !a.owns(record) || cleanup != record.Stopped {
		return fault.New(fault.PermissionDenied, "execution action scope mismatch")
	}
	if (cleanup && !session.Cleanup) || (!cleanup && !session.Execute) {
		return fault.New(fault.PermissionDenied, "execution action not granted")
	}
	return nil
}

func (a *Access) Publish(ctx context.Context, publication distributed.ObservationPublication) error {
	record, err := a.Get(ctx, publication.Key)
	if err != nil {
		return err
	}
	if publication.ExpectedVersion == "" || publication.ExpectedVersion != record.ResourceVersion || publication.AssignmentUID != record.Ref.UID || publication.Version != record.Version {
		return fault.New(fault.Conflict, "execution publication target changed")
	}
	if err := a.Check(ctx, record, record.Stopped); err != nil {
		return err
	}
	o := publication.Observation
	if o.AssignmentUID != record.Ref.UID || o.Version != record.Version {
		return fault.New(fault.Conflict, "observation target identity mismatch")
	}
	// Ignore all caller timestamps. Receive time belongs to the trusted server.
	o.ReceivedAt = a.now()
	record.Observation = &o
	if err := record.Validate(); err != nil {
		return fault.Wrap(fault.FailedPrecondition, "validate node observation", err)
	}
	_, err = a.store.Update(ctx, record)
	return err
}

var _ distributed.NodeAccess = (*Access)(nil)
var _ distributed.Authority = (*Access)(nil)
