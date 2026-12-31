package clusteraccess

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Service owns the clients for one immutable endpoint policy. Profile revision
// fences both credential and mode changes. No routing decisions are cached.
type Service struct {
	store    Store
	build    func(context.Context, Profile) (*Client, error)
	now      func() time.Time
	mu       sync.Mutex
	entries  map[Profile]*entry
	closed   bool
	shutdown chan struct{}
}

const clientLifetime = 10 * time.Minute

type entry struct {
	ready   chan struct{}
	client  *Client
	last    time.Time // LRU only; cache hits must not extend the address pin.
	expires time.Time
}

// NewService creates a cache scoped to this Gateway and its fixed policy.
func NewService(store Store, endpoints []string) *Service {
	policy := slices.Clone(endpoints)
	return &Service{store: store, now: time.Now, shutdown: make(chan struct{}), entries: make(map[Profile]*entry), build: func(ctx context.Context, p Profile) (*Client, error) {
		data, err := store.Credential(ctx, p)
		if err != nil {
			return nil, err
		}
		return NewClient(ctx, data, policy)
	}}
}

// Select reads the current route and drops clients from superseded revisions.
func (s *Service) Select(ctx context.Context, b Binding) (Route, error) {
	r, err := Resolve(ctx, s.store, b)
	if err == nil && !r.Unavailable {
		s.mu.Lock()
		for p := range s.entries {
			if p.UID == b.UID && p != r.Profile && (p.ID != r.ID || p.Revision < r.Revision) {
				s.drop(p)
			}
		}
		s.mu.Unlock()
	}
	return r, err
}

// DirectClient coalesces builds only for identical snapshots. Callers must
// authorize the target independently and must not close the shared client.
func (s *Service) DirectClient(ctx context.Context, p Profile) (*Client, error) {
	if p.Mode != Direct || p.ID == "" || p.UID == "" || p.Revision <= 0 {
		return nil, ErrConflict
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, context.Canceled
		}
		now := s.now()
		if e := s.entries[p]; e != nil {
			if e.client == nil {
				wait := e.ready
				s.mu.Unlock()
				select {
				case <-s.shutdown:
					return nil, context.Canceled
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-wait:
					continue
				}
			}
			if now.Before(e.expires) {
				e.last = now
				s.mu.Unlock()
				return e.client, nil
			}
			s.drop(p)
		}
		if len(s.entries) >= 128 {
			var oldest Profile
			var last time.Time
			for key, e := range s.entries {
				if e.client != nil && (last.IsZero() || e.last.Before(last)) {
					oldest, last = key, e.last
				}
			}
			if last.IsZero() {
				s.mu.Unlock()
				return nil, ErrBusy
			}
			s.drop(oldest)
		}
		e := &entry{ready: make(chan struct{})}
		s.entries[p] = e
		s.mu.Unlock()
		client, err := s.build(ctx, p)
		if err == nil {
			var current Profile
			current, err = s.store.Lookup(ctx, p.UID)
			if err == nil && current != p {
				err = ErrConflict
			}
		}
		s.mu.Lock()
		if s.entries[p] != e {
			err = ErrConflict
		} else if err != nil {
			delete(s.entries, p)
		} else {
			e.client = client
			e.last = s.now()
			e.expires = e.last.Add(clientLifetime)
		}
		close(e.ready)
		s.mu.Unlock()
		if err != nil {
			if client != nil {
				client.Close()
			}
			return nil, err
		}
		return client, nil
	}
}

func (s *Service) drop(p Profile) {
	if e := s.entries[p]; e != nil {
		delete(s.entries, p)
		if e.client != nil {
			e.client.Close()
		}
	}
}

// Invalidate retires a particular revision without disrupting active streams.
func (s *Service) Invalidate(p Profile) { s.mu.Lock(); defer s.mu.Unlock(); s.drop(p) }

// Expire releases idle transports even when no requests arrive.
func (s *Service) Expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for p, e := range s.entries {
		if e.client != nil && !now.Before(e.expires) {
			s.drop(p)
		}
	}
}

// Close prevents further builds and releases idle connections.
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.shutdown)
	for p := range s.entries {
		s.drop(p)
	}
}

// Done closes when the Gateway stops accepting direct sessions.
func (s *Service) Done() <-chan struct{} { return s.shutdown }
