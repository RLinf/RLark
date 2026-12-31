package clusteraccess

import "context"

type auditKey struct{}
type identity struct{ actor, request string }

// WithAuditIdentity attaches the authenticated caller for transactional audit.
func WithAuditIdentity(ctx context.Context, actor, request string) context.Context {
	return context.WithValue(ctx, auditKey{}, identity{actor, request})
}

// AuditIdentity returns only safe correlation fields, not the request payload.
func AuditIdentity(ctx context.Context) (string, string) {
	id, _ := ctx.Value(auditKey{}).(identity)
	return id.actor, id.request
}

// Inventory supports reconciliation independently from interactive requests.
type Inventory interface {
	Profiles(context.Context) ([]Profile, error)
	ObserveProfile(context.Context, Profile, bool) (bool, error)
}
