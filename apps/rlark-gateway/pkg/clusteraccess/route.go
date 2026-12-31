// Package clusteraccess resolves a single transport for an authorized operation.
package clusteraccess

import (
	"context"
	"errors"
	"time"
)

// Mode identifies the administrator's transport choice.
type Mode string

const (
	Relay  Mode = "relay"
	Direct Mode = "direct"
)

// ErrConflict indicates stale or inconsistent instance metadata.
var ErrConflict = errors.New("cluster access binding or revision changed")

// ErrBusy indicates that every client slot is currently building.
var ErrBusy = errors.New("cluster access client capacity exhausted")

// Binding identifies a management Cluster instance and its authoritative scope.
type Binding struct{ Name, UID, Namespace string }

// Profile is a credential-free snapshot. An empty ID denotes absence.
type Profile struct {
	Binding
	ID       string
	Revision int64
	Mode     Mode
}

// Store fences every credential read and mutation with the observed snapshot.
type Store interface {
	Lookup(context.Context, string) (Profile, error)
	Credential(context.Context, Profile) ([]byte, error)
	Save(context.Context, Profile, Mode, []byte) (Profile, error)
	Delete(context.Context, Profile) error
}

// Route reports a lookup outage independently of the chosen transport.
type Route struct {
	Profile
	Unavailable bool
}

// Resolve permits Relay on initial lookup outage only. The returned snapshot
// must be retained for all operations on this cluster within the request.
func Resolve(ctx context.Context, store Store, b Binding) (Route, error) {
	fallback := Route{Profile: Profile{Binding: b, Mode: Relay}}
	if err := ctx.Err(); err != nil {
		return Route{}, err
	}
	if store == nil {
		return fallback, nil
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, err := store.Lookup(lookup, b.UID)
	if ctx.Err() != nil {
		return Route{}, ctx.Err()
	}
	if errors.Is(err, ErrConflict) {
		return Route{}, ErrConflict
	}
	if err != nil {
		fallback.Unavailable = true
		return fallback, nil
	}
	if p == (Profile{}) {
		return fallback, nil
	}
	if p.Binding != b || p.ID == "" || p.Revision < 1 || (p.Mode != Relay && p.Mode != Direct) {
		return Route{}, ErrConflict
	}
	return Route{Profile: p}, nil
}
