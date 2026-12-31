package clusteraccess

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestDirectClientRefreshesDNSUnderContinuousUse(t *testing.T) {
	p := Profile{Binding: Binding{UID: "cluster"}, ID: "p", Revision: 1, Mode: Direct}
	s := NewService(testStore{p: p}, []string{"*"})
	defer s.Close()
	now := time.Now()
	s.now = func() time.Time { return now }
	ip := "192.0.2.5"
	lookups := 0
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	s.build = func(ctx context.Context, _ Profile) (*Client, error) {
		addr, err := resolveEndpoint(ctx, "api.example.test", "6443", []string{"*"}, lookup)
		if err != nil {
			return nil, err
		}
		return &Client{http: &http.Client{}, cfg: &rest.Config{Host: "https://" + addr}}, nil
	}
	check := func(want string) {
		t.Helper()
		client, err := s.DirectClient(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if client.cfg.Host != "https://"+want+":6443" {
			t.Fatalf("got %s, want %s", client.cfg.Host, want)
		}
	}
	check(ip)
	ip = "192.0.2.6"
	for minute := 5; minute <= 60; minute += 5 {
		now = now.Add(5 * time.Minute)
		if minute == 5 {
			check("192.0.2.5")
		} else {
			check(ip)
		}
	}
	if lookups != 7 {
		t.Fatalf("got %d lookups, want initial plus six refreshes", lookups)
	}
}

func TestClientReuseExpiryAndShutdown(t *testing.T) {
	p := Profile{Binding: Binding{UID: "cluster"}, ID: "p", Revision: 1, Mode: Direct}
	store := &testStore{p: p}
	s := NewService(store, nil)
	defer s.Close()
	now := time.Now()
	s.now = func() time.Time { return now }
	var builds atomic.Int32
	s.build = func(context.Context, Profile) (*Client, error) {
		builds.Add(1)
		return &Client{http: &http.Client{}}, nil
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if _, err := s.DirectClient(t.Context(), p); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if builds.Load() != 1 {
		t.Fatal("concurrent loads built multiple clients")
	}
	now = now.Add(11 * time.Minute)
	s.Expire()
	if _, err := s.DirectClient(t.Context(), p); err != nil || builds.Load() != 2 {
		t.Fatal("expired client reused", err)
	}
	store.p.Revision++
	store.p.Mode = Relay
	if r, err := s.Select(t.Context(), p.Binding); err != nil || r.Mode != Relay {
		t.Fatal(r, err)
	}
	if _, err := s.DirectClient(t.Context(), p); !errors.Is(err, ErrConflict) {
		t.Fatal("stale client survived mode change", err)
	}
	s.Close()
	if _, err := s.DirectClient(t.Context(), p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInvalidationDuringBuild(t *testing.T) {
	p := Profile{Binding: Binding{UID: "cluster"}, ID: "p", Revision: 1, Mode: Direct}
	s := NewService(testStore{p: p}, nil)
	defer s.Close()
	start, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	s.build = func(context.Context, Profile) (*Client, error) {
		close(start)
		<-release
		return &Client{http: &http.Client{}}, nil
	}
	go func() { _, err := s.DirectClient(t.Context(), p); result <- err }()
	<-start
	s.Invalidate(p)
	close(release)
	if err := <-result; !errors.Is(err, ErrConflict) {
		t.Fatal("invalidated build published", err)
	}
}
