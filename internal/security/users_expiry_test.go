package security

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestUserExpiryAndActive(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)
	open := User{Enabled: true}
	if open.Expired(now) || !open.Active(now) {
		t.Fatal("a user without a deadline must be active")
	}
	expired := User{Enabled: true, ExpiresAt: &past}
	if !expired.Expired(now) || expired.Active(now) {
		t.Fatal("a past deadline must be inactive")
	}
	exact := User{Enabled: true, ExpiresAt: &now}
	if !exact.Expired(now) {
		t.Fatal("the deadline instant itself is expired")
	}
	later := User{Enabled: true, ExpiresAt: &future}
	if later.Expired(now) || !later.Active(now) {
		t.Fatal("a future deadline must stay active")
	}
	if (User{Enabled: false, ExpiresAt: &future}).Active(now) {
		t.Fatal("a disabled user is not active")
	}
}

func TestExpiredUserHasNoFingerprint(t *testing.T) {
	hash, err := HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	u := User{Enabled: true, Hash: hash, ExpiresAt: &past}
	if u.Fingerprint() != "" {
		t.Fatal("an expired user must not keep a session fingerprint")
	}
	if got := (User{Enabled: true, Hash: hash}).Fingerprint(); got == "" {
		t.Fatal("an open user must keep a fingerprint")
	}
}

func TestUserCloneCopiesExpiry(t *testing.T) {
	at := time.Now().UTC().Add(time.Hour)
	u := User{Login: "a", Type: UserRegular, Enabled: true, ExpiresAt: &at, Access: Access{Grants: map[string]Grant{}}}
	cp := u.clone()
	*cp.ExpiresAt = cp.ExpiresAt.Add(time.Hour)
	if u.ExpiresAt.Equal(*cp.ExpiresAt) {
		t.Fatal("clone shares the expiry instant")
	}
}

func TestExpiredAdminIsNotTheLastAdmin(t *testing.T) {
	s := NewUserSet()
	hash, err := HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if err := s.Add(User{
		Login: "a", Type: UserAdmin, Enabled: true, Hash: hash, ExpiresAt: &past,
		Access: Access{Grants: map[string]Grant{}},
	}); err != nil {
		t.Fatal(err)
	}
	u, _ := s.ByLogin("a")
	if s.CountEnabledAdmins() != 0 {
		t.Fatal("an expired administrator still counts")
	}
	if err := s.Remove(u.ID); err != nil {
		t.Fatalf("removing an expired administrator: %v", err)
	}
}

func TestAccessBlankSeesFlags(t *testing.T) {
	if !(Access{}).blank() {
		t.Fatal("empty access is blank")
	}
	if (Access{ReadOnly: true}).blank() || (Access{NoStats: true}).blank() {
		t.Fatal("a flag on its own is access")
	}
	if (Access{ManagePartnerAccounts: true}).blank() || (Access{ManageNetworkTemplates: true}).blank() || (Access{EditStreams: true}).blank() {
		t.Fatal("a privilege on its own is access")
	}
}

// TestFutureExpiryLocksOnlyTheLastActiveAdmin checks that a future deadline
// cannot be placed on the last administrator who can still sign in, that a
// past deadline does not count as that lock, and that an unchanged deadline
// does not block a later edit. An administrator counted outside the set
// (the environment owner) leaves the stored administrator free to take a deadline.
func TestFutureExpiryLocksOnlyTheLastActiveAdmin(t *testing.T) {
	s := NewUserSet()
	hash, err := HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	add := func(login string, exp *time.Time) User {
		t.Helper()
		if err := s.Add(User{
			Login: login, Type: UserAdmin, Enabled: true, Hash: hash, ExpiresAt: exp,
			Access: Access{Grants: map[string]Grant{}},
		}); err != nil {
			t.Fatal(err)
		}
		got, ok := s.ByLogin(login)
		if !ok {
			t.Fatalf("missing %s", login)
		}
		return got
	}
	add("past", &past)
	if s.CountEnabledAdmins() != 0 {
		t.Fatal("a past deadline still counts as active")
	}
	if err := s.Add(User{
		Login: "solo", Type: UserAdmin, Enabled: true, Hash: hash, ExpiresAt: &future,
		Access: Access{Grants: map[string]Grant{}},
	}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("future deadline on the only administrator: %v", err)
	}
	open := add("open", nil)
	if err := s.Update(open.ID, func(u *User) error {
		u.ExpiresAt = &future
		return nil
	}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("future deadline on the last active administrator: %v", err)
	}
	other := add("other", nil)
	if err := s.Update(open.ID, func(u *User) error {
		u.ExpiresAt = &future
		return nil
	}); err != nil {
		t.Fatalf("deadline while another administrator remains: %v", err)
	}
	if err := s.Remove(other.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(open.ID, func(u *User) error {
		u.Login = "open2"
		return nil
	}); err != nil {
		t.Fatalf("edit that keeps the same deadline: %v", err)
	}
	later := future.Add(time.Hour)
	if err := s.Update(open.ID, func(u *User) error {
		u.ExpiresAt = &later
		return nil
	}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("moving the deadline of the last administrator: %v", err)
	}
	s.SetOutsideAdmins(1)
	if err := s.Update(open.ID, func(u *User) error {
		u.ExpiresAt = &later
		return nil
	}); err != nil {
		t.Fatalf("deadline while an outside administrator remains: %v", err)
	}
}

func TestUserFlagsAndExpiryReload(t *testing.T) {
	s := NewUserSet()
	hash, err := HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	if err := s.Add(User{
		Login: "guest", Type: UserRegular, Enabled: true, Hash: hash, ExpiresAt: &at,
		Access: Access{Sections: []string{"logs"}, Grants: map[string]Grant{}, ReadOnly: true, NoStats: true},
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "users.json")
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadUserSet(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := loaded.ByLogin("guest")
	if !ok || !got.Access.ReadOnly || !got.Access.NoStats || got.ExpiresAt == nil || !got.ExpiresAt.Equal(at) {
		t.Fatalf("reloaded user: %+v", got)
	}
}
