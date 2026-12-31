package appdata

import (
	"errors"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"testing"
)

func TestAccessCASAndCleanup(t *testing.T) {
	s := postgresStore(t)
	ctx := t.Context()
	for range 2 {
		if err := s.InitializeClusterAccess(ctx); err != nil {
			t.Fatal(err)
		}
	}
	seed := ca.Profile{Binding: ca.Binding{UID: "uid", Name: "a", Namespace: "agent-a"}, Mode: ca.Relay}
	p, err := s.Save(ctx, seed, ca.Relay, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(ctx, seed, ca.Relay, []byte("duplicate")); !errors.Is(err, ca.ErrConflict) {
		t.Fatal(err)
	}
	q, err := s.Save(ctx, p, ca.Direct, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, p); !errors.Is(err, ca.ErrConflict) {
		t.Fatal(err)
	}
	r, err := s.Save(ctx, q, ca.Direct, []byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Credential(ctx, q); !errors.Is(err, ca.ErrConflict) {
		t.Fatal(err)
	}
	if got, err := s.Credential(ctx, r); err != nil || string(got) != "second" {
		t.Fatalf("credential read: %v", err)
	}
	if err = s.Delete(ctx, r); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM cluster_access_credentials").Scan(&n); err != nil || n != 0 {
		t.Fatalf("remaining %d: %v", n, err)
	}
}

func TestOrphanRecoveryAndAudit(t *testing.T) {
	s := postgresStore(t)
	ctx := ca.WithAuditIdentity(t.Context(), "admin", "request")
	if err := s.InitializeClusterAccess(ctx); err != nil {
		t.Fatal(err)
	}
	create := func(uid string) ca.Profile {
		p, err := s.Save(ctx, ca.Profile{Binding: ca.Binding{Name: "shared", Namespace: "agent-a", UID: uid}}, ca.Relay, []byte("fixture"))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	old, current := create("old"), create("current")
	observe := func(p ca.Profile, present, removed bool) {
		t.Helper()
		got, err := s.ObserveProfile(ctx, p, present)
		if err != nil || got != removed {
			t.Fatalf("removed=%v err=%v", got, err)
		}
	}
	age := func() {
		if _, err := s.db.ExecContext(ctx, `UPDATE cluster_access_profiles SET orphaned_at=now()-interval '25 hours' WHERE id=$1`, old.ID); err != nil {
			t.Fatal(err)
		}
	}
	observe(old, false, false)
	age()
	observe(old, true, false)
	observe(old, false, false)
	age()
	changed, err := s.Save(ctx, old, ca.Relay, []byte("replacement"))
	if err != nil {
		t.Fatal(err)
	}
	observe(old, false, false)
	observe(changed, false, false)
	age()
	observe(changed, false, true)
	observe(changed, false, false)
	ps, err := s.Profiles(ctx)
	if err != nil || len(ps) != 1 || ps[0] != current {
		t.Fatal(ps, err)
	}
	var count int
	if err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM cluster_access_changes WHERE operation='reap' AND cluster_uid='old' AND request_id='request'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err = s.db.ExecContext(ctx, `DROP TABLE cluster_access_changes`); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, current); err == nil {
		t.Fatal("mutation committed without audit")
	}
	if got, err := s.Lookup(ctx, current.UID); err != nil || got != current {
		t.Fatal("audit failure did not roll back", err)
	}
}
