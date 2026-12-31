package access

import (
	"context"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestHashAndCheckPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword("Abcdef1!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if hash == "Abcdef1!" {
		t.Fatal("password stored in clear text")
	}
	if !CheckPassword(hash, "Abcdef1!") {
		t.Fatal("correct password rejected")
	}
	if CheckPassword(hash, "Abcdef1?") {
		t.Fatal("wrong password accepted")
	}
}

func TestPasswordHashFormatCompatibility(t *testing.T) {
	long := strings.Repeat("long-password", 10)
	hash, err := HashPassword(long)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "bcrypt-sha256:") || !CheckPassword(hash, long) || CheckPassword(hash, long[:72]) {
		t.Fatal("versioned credential did not preserve the full password")
	}
	raw, err := bcrypt.GenerateFromPassword([]byte("legacy"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(string(raw), "legacy") || CheckPassword(string(raw), "different") {
		t.Fatal("raw bcrypt credential verification failed")
	}
}

func TestGenerateTemporaryPasswordSatisfiesPolicyAndDiffers(t *testing.T) {
	first, err := GenerateTemporaryPassword()
	if err != nil {
		t.Fatalf("GenerateTemporaryPassword: %v", err)
	}
	if err := ValidatePassword(first); err != nil {
		t.Fatalf("generated password %q violates policy: %v", first, err)
	}
	second, err := GenerateTemporaryPassword()
	if err != nil {
		t.Fatalf("GenerateTemporaryPassword: %v", err)
	}
	if first == second {
		t.Fatal("two generated passwords are identical")
	}
}

// fakeUserStore implements tenant.UserStore for the provider tests.
type fakeUserStore struct {
	users     []tenant.User
	tenantIDs map[string][]string
	err       error
}

func (f *fakeUserStore) GetUserByID(_ context.Context, id string) (*tenant.User, error) {
	if f.err != nil {
		return nil, f.err
	}
	for _, u := range f.users {
		if u.ID == id {
			return &u, nil
		}
	}
	return nil, tenant.ErrNotFound
}

func (f *fakeUserStore) GetUserByUsername(_ context.Context, username string) (*tenant.User, error) {
	if f.err != nil {
		return nil, f.err
	}
	for i := range f.users {
		if f.users[i].Username == username {
			u := f.users[i]
			return &u, nil
		}
	}
	return nil, tenant.ErrNotFound
}

func (f *fakeUserStore) GetTenantLoginUser(ctx context.Context, username, qualifier string) (*tenant.User, string, error) {
	u, err := f.GetUserByUsername(ctx, username)
	if err != nil {
		return nil, "", err
	}
	for _, id := range f.tenantIDs[u.ID] {
		if id == qualifier {
			return u, id, nil
		}
	}
	return nil, "", tenant.ErrNotFound
}

func (f *fakeUserStore) ListUsers(context.Context) ([]tenant.User, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.users, nil
}

func (f *fakeUserStore) ListTenantIDsBySubject(_ context.Context, subjectID string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.tenantIDs[subjectID], nil
}

// fakeCredentialStore implements tenant.CredentialStore for the provider tests.
type fakeCredentialStore struct {
	creds map[string]tenant.Credential
	err   error
}

func (f *fakeCredentialStore) GetCredential(_ context.Context, subjectID string) (*tenant.Credential, error) {
	if f.err != nil {
		return nil, f.err
	}
	c, ok := f.creds[subjectID]
	if !ok {
		return nil, tenant.ErrNotFound
	}
	return &c, nil
}

func (f *fakeCredentialStore) SetCredential(_ context.Context, subjectID, passwordHash string, mustChange bool) error {
	if f.err != nil {
		return f.err
	}
	f.creds[subjectID] = tenant.Credential{SubjectID: subjectID, PasswordHash: passwordHash, MustChangePassword: mustChange}
	return nil
}

func newProviderFixture(t *testing.T) (*StoreUserProvider, *fakeUserStore, *fakeCredentialStore) {
	t.Helper()
	hash, err := HashPassword("Abcdef1!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	users := &fakeUserStore{
		users: []tenant.User{
			{ID: "u-alice", Username: "alice", DisplayName: "Alice", PlatformRole: "admin", Status: tenant.UserStatusActive},
			{ID: "u-bob", Username: "bob", DisplayName: "Bob", PlatformRole: "user", Status: tenant.UserStatusActive},
			{ID: "u-carol", Username: "carol", DisplayName: "Carol", PlatformRole: "user", Status: tenant.UserStatusDisabled},
		},
		tenantIDs: map[string][]string{"u-alice": {"t-1", "t-2"}, "u-bob": {"t-2"}},
	}
	creds := &fakeCredentialStore{creds: map[string]tenant.Credential{
		"u-alice": {SubjectID: "u-alice", PasswordHash: hash},
		"u-bob":   {SubjectID: "u-bob", PasswordHash: hash, MustChangePassword: true},
	}}
	return NewStoreUserProvider(users, creds), users, creds
}

func TestStoreUserProviderListResolvesTenantIDs(t *testing.T) {
	p, _, _ := newProviderFixture(t)
	list, err := p.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("List length = %d, want 3", len(list))
	}
	byUsername := map[string]User{}
	for _, u := range list {
		byUsername[u.Username] = u
	}
	if got := byUsername["alice"].TenantIDs; len(got) != 2 || got[0] != "t-1" {
		t.Fatalf("alice tenantIDs = %v, want [t-1 t-2]", got)
	}
	if !byUsername["carol"].Disabled || byUsername["bob"].Disabled {
		t.Fatal("provider lost account status")
	}
	if byUsername["bob"].Role != "user" {
		t.Fatalf("bob role = %q, want user", byUsername["bob"].Role)
	}
}

func TestStoreUserProviderGetResolvesByUsernameOrSubjectID(t *testing.T) {
	p, _, _ := newProviderFixture(t)
	ctx := context.Background()

	byName, err := p.Get(ctx, "bob")
	if err != nil || byName.ID != "u-bob" {
		t.Fatalf("Get by username = %+v, %v", byName, err)
	}
	byID, err := p.Get(ctx, "u-bob")
	if err != nil || byID.Username != "bob" {
		t.Fatalf("Get by subject ID = %+v, %v", byID, err)
	}
	if _, err := p.Get(ctx, "ghost"); err == nil {
		t.Fatal("unknown user resolved")
	}
}

func TestStoreUserProviderGetPropagatesStoreOutage(t *testing.T) {
	p, users, _ := newProviderFixture(t)
	users.err = errors.New("outage")
	if _, err := p.List(context.Background()); err == nil {
		t.Fatal("List hid the store outage")
	}
	if _, err := p.Get(context.Background(), "ghost"); err == nil {
		t.Fatal("Get hid the store outage")
	}
}

func TestStoreUserProviderAuthenticate(t *testing.T) {
	p, _, credStore := newProviderFixture(t)
	ctx := context.Background()

	ok, err := p.Authenticate(ctx, "alice", "Abcdef1!")
	if err != nil {
		t.Fatalf("Authenticate valid: %v", err)
	}
	if ok.Role != "admin" || ok.MustChangePassword {
		t.Fatalf("unexpected user: %+v", ok)
	}

	mustChange, err := p.Authenticate(ctx, "bob", "Abcdef1!")
	if err != nil {
		t.Fatalf("Authenticate must-change: %v", err)
	}
	if !mustChange.MustChangePassword {
		t.Fatal("must-change flag not surfaced")
	}

	for name, creds := range map[string]struct{ username, password string }{
		"wrong password": {"alice", "Wrong1!aa"},
		"unknown user":   {"ghost", "Abcdef1!"},
		"disabled user":  {"carol", "Abcdef1!"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := p.Authenticate(ctx, creds.username, creds.password); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("Authenticate(%s) error = %v, want ErrInvalidCredentials", creds.username, err)
			}
		})
	}

	// A user without a stored credential must not authenticate.
	delete(credStore.creds, "u-alice")
	if _, err := p.Authenticate(ctx, "alice", "Abcdef1!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("missing credential error = %v, want ErrInvalidCredentials", err)
	}
}

// A denied login must stay distinguishable from an unavailable store: the
// login handler answers 401 for the former and 503 for the latter.
func TestStoreUserProviderAuthenticateSeparatesDenialFromOutage(t *testing.T) {
	ctx := context.Background()

	p, users, _ := newProviderFixture(t)
	users.err = errors.New("directory outage")
	if _, err := p.Authenticate(ctx, "alice", "Abcdef1!"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("directory outage error = %v, want a non-sentinel error", err)
	}

	p, _, creds := newProviderFixture(t)
	creds.err = errors.New("credential outage")
	if _, err := p.Authenticate(ctx, "alice", "Abcdef1!"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("credential outage error = %v, want a non-sentinel error", err)
	}
}

func TestPasswordStorageCompatibility(t *testing.T) {
	const password = "Compatible1?"
	current, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredential(Credential{User: User{ID: "u-test", Username: "sample", Role: "user", TenantIDs: []string{"default"}}, PasswordHash: current}); err != nil {
		t.Fatal(err)
	}
	provider, _, creds := newProviderFixture(t)
	creds.creds["u-alice"] = tenant.Credential{SubjectID: "u-alice", PasswordHash: current}
	if _, err := provider.Authenticate(context.Background(), "alice", password); err != nil {
		t.Fatalf("login with a stored password outside the new alphabet: %v", err)
	}
	legacy, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(string(legacy), password) || CheckPassword(string(legacy), "wrong") {
		t.Fatal("legacy credential comparison failed")
	}
}
