package tenantstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func mustInsertUser(t *testing.T, s *TenancyStore, id, username, role string) {
	t.Helper()
	now := time.Now().UTC()
	u := &UserModel{
		ID:           id,
		Username:     username,
		PlatformRole: role,
		Status:       string(tenant.UserStatusActive),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if _, err := s.db.NewInsert().Model(u).Exec(context.Background()); err != nil {
		t.Fatalf("insert user %s: %v", username, err)
	}
}

func TestTenancyStoreUsersAndCredentials(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()

	if _, err := s.GetUserByUsername(ctx, "ghost"); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("missing user error = %v, want ErrNotFound", err)
	}

	mustInsertUser(t, s, "u-1111111111111111", "alice", "user")
	mustInsertUser(t, s, "u-2222222222222222", "bob", "admin")

	byID, err := s.GetUserByID(ctx, "u-1111111111111111")
	if err != nil || byID.Username != "alice" {
		t.Fatalf("get user by ID: %v, %v", byID, err)
	}
	if _, err := s.GetUserByID(ctx, "alice"); !errors.Is(err, tenant.ErrNotFound) {
		t.Fatalf("login name used as an ID: %v", err)
	}
	got, err := s.GetUserByUsername(ctx, "alice")
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if got.ID != "u-1111111111111111" || got.PlatformRole != "user" {
		t.Errorf("user = %+v", got)
	}

	users, err := s.ListUsers(ctx)
	if err != nil {
		t.Fatalf("list users: %v", err)
	}
	// The migration seeds u-admin/u-user; the listing is ordered by username.
	names := make([]string, 0, len(users))
	for _, u := range users {
		names = append(names, u.Username)
	}
	if len(users) != 4 || names[0] != "admin" || names[1] != "alice" || names[2] != "bob" || names[3] != "user" {
		t.Errorf("usernames = %v, want [admin alice bob user]", names)
	}

	// Credentials: missing row, then upsert twice.
	if _, err := s.GetCredential(ctx, "u-1111111111111111"); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("missing credential error = %v, want ErrNotFound", err)
	}
	if err := s.SetCredential(ctx, "u-1111111111111111", "hash-1", true); err != nil {
		t.Fatalf("set credential (insert): %v", err)
	}
	if err := s.SetCredential(ctx, "u-1111111111111111", "hash-2", false); err != nil {
		t.Fatalf("set credential (update): %v", err)
	}
	cred, err := s.GetCredential(ctx, "u-1111111111111111")
	if err != nil {
		t.Fatalf("get credential: %v", err)
	}
	if cred.PasswordHash != "hash-2" || cred.MustChangePassword {
		t.Errorf("credential = %+v, want hash-2 mustChange=false", cred)
	}
}

func TestSetCredentialRequiresActiveUser(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	const id = "u-inactive"
	checkMissing := func() {
		t.Helper()
		if err := s.SetCredential(ctx, id, "test-hash", true); !errors.Is(err, tenant.ErrNotFound) {
			t.Fatalf("set inactive credential: %v", err)
		}
		if _, err := s.GetCredential(ctx, id); !errors.Is(err, tenant.ErrNotFound) {
			t.Fatalf("credential after rejected reset: %v", err)
		}
	}
	checkMissing()
	mustInsertUser(t, s, id, "alice", "user")
	for _, status := range []string{"Disabled", "Deleted"} {
		if _, err := s.db.ExecContext(ctx, "UPDATE users SET status = ? WHERE id = ?", status, id); err != nil {
			t.Fatal(err)
		}
		checkMissing()
	}
}

func TestTenancyStoreListTenantIDsBySubject(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()

	t1 := mustCreateTenant(t, s, "One", "u-alice")
	t2 := mustCreateTenant(t, s, "Two", "u-alice")
	mustCreateTenant(t, s, "Other", "u-bob")

	ids, err := s.ListTenantIDsBySubject(ctx, "u-alice")
	if err != nil {
		t.Fatalf("list tenant ids: %v", err)
	}
	if len(ids) != 2 || ids[0] != t1.ID || ids[1] != t2.ID {
		t.Errorf("tenant ids = %v, want [%s %s]", ids, t1.ID, t2.ID)
	}
	ids, err = s.ListTenantIDsBySubject(ctx, "u-nobody")
	if err != nil || len(ids) != 0 {
		t.Errorf("tenant ids of stranger = %v, %v, want empty", ids, err)
	}
}

func TestTenancyStoreSetDefaultTenant(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()

	if err := s.SetDefaultTenant(ctx, "u-alice", "te-0123456789abcdef"); err != nil {
		t.Fatalf("set default tenant (insert): %v", err)
	}
	if err := s.SetLastTenant(ctx, "u-alice", tenant.DefaultID); err != nil {
		t.Fatalf("set last tenant: %v", err)
	}
	if err := s.SetDefaultTenant(ctx, "u-alice", tenant.DefaultID); err != nil {
		t.Fatalf("set default tenant (update): %v", err)
	}
	prefs, err := s.Preferences(ctx, "u-alice")
	if err != nil {
		t.Fatalf("get preferences: %v", err)
	}
	if prefs.DefaultTenantID != tenant.DefaultID || prefs.LastTenantID != tenant.DefaultID {
		t.Errorf("preferences = %+v", prefs)
	}
}

func TestTenancyStoreEventsAndOverview(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()

	created := mustCreateTenant(t, s, "Acme", "u-alice")
	if _, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID:    created.ID,
		SubjectID:   "u-bob",
		SubjectType: tenant.SubjectTypeUser,
		Roles:       []string{tenant.RoleMember},
	}, "u-alice"); err != nil {
		t.Fatalf("upsert membership: %v", err)
	}

	events, err := s.ListTenantEvents(ctx, created.ID, 10)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2 (TenantCreated + MemberAdded)", len(events))
	}
	if events[0].OccurredAt.Before(events[1].OccurredAt) {
		t.Errorf("events not newest-first: %+v", events)
	}
	if limited, err := s.ListTenantEvents(ctx, created.ID, 1); err != nil || len(limited) != 1 {
		t.Errorf("limited events = %v, %v, want 1 event", limited, err)
	}

	if overview, err := s.TenantOverview(ctx, created.ID); err == nil || overview != nil {
		t.Fatalf("unconfigured workload counter returned an overview: %v, %v", overview, err)
	}
	overview, err := s.WithWorkloadCounter(fakeWorkloadCounter{}).TenantOverview(ctx, created.ID)
	if err != nil {
		t.Fatalf("tenant overview: %v", err)
	}
	if overview.MembersTotal != 2 ||
		overview.MembersByRole[tenant.RoleTenantOwner] != 1 ||
		overview.MembersByRole[tenant.RoleMember] != 1 {
		t.Errorf("overview members = %+v", overview)
	}
	if overview.Jobs != 0 || overview.Workflows != 0 {
		t.Errorf("overview workloads = %+v, want zero", overview)
	}
	if len(overview.RecentEvents) != 2 {
		t.Errorf("overview recent events = %d, want 2", len(overview.RecentEvents))
	}

	// A configured workload counter supplies the counts; the store never reads
	// the core resource tables itself.
	counted, err := s.WithWorkloadCounter(fakeWorkloadCounter{jobs: 3, workflows: 1}).
		TenantOverview(ctx, created.ID)
	if err != nil {
		t.Fatalf("tenant overview with counter: %v", err)
	}
	if counted.Jobs != 3 || counted.Workflows != 1 {
		t.Errorf("overview workloads = %d jobs / %d workflows, want 3 / 1", counted.Jobs, counted.Workflows)
	}
	if _, err := s.TenantOverview(ctx, "te-0000000000000000"); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("overview of missing tenant error = %v, want ErrNotFound", err)
	}
}

// fakeWorkloadCounter is a WorkloadCounter returning fixed counts.
type fakeWorkloadCounter struct {
	jobs, workflows int
	err             error
}

func (f fakeWorkloadCounter) CountTenantWorkloads(context.Context, string) (int, int, error) {
	return f.jobs, f.workflows, f.err
}

func TestConcurrentCredentialSeedPreservesPasswordChange(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	const id = tenant.ReservedUserUserID
	start := make(chan struct{})
	done := make(chan error, 5)
	for range 4 {
		go func() {
			<-start
			done <- s.SeedCredential(ctx, id, "imported")
		}()
	}
	go func() {
		<-start
		done <- s.SetCredential(ctx, id, "changed", true)
	}()
	close(start)
	for range 5 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetCredential(ctx, id)
	if err != nil || got.PasswordHash != "changed" || !got.MustChangePassword {
		t.Fatalf("credential after concurrent initialization: %v, %v", got, err)
	}
}
