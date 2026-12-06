package auth

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

func newService(t *testing.T) *Service {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestLoginLogout(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	admin, err := s.CreateUser(ctx, "admin", "secret123", "Админ", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if !admin.IsAdmin() {
		t.Error("role lost")
	}

	if _, _, err := s.Login(ctx, "admin", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("wrong password: %v", err)
	}
	if _, _, err := s.Login(ctx, "nobody", "x"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("unknown user: %v", err)
	}

	token, u, err := s.Login(ctx, "admin", "secret123")
	if err != nil || u.Login != "admin" {
		t.Fatalf("login: %v %v", err, u)
	}

	got, err := s.GetByToken(ctx, token)
	if err != nil || got.ID != admin.ID {
		t.Fatalf("GetByToken: %v %v", err, got)
	}

	if err := s.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetByToken(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Errorf("token must be dead after logout: %v", err)
	}
}

func TestPasswordFormatAndBackwardsCompat(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	if _, err := s.CreateUser(ctx, "shortpw", "1234567", "", RoleUser); !errors.Is(err, ErrPasswordTooShort) {
		t.Errorf("short password create: %v, want ErrPasswordTooShort", err)
	}
	u, err := s.CreateUser(ctx, "alice", "secret123", "", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	short := "1234567"
	if err := s.UpdateUser(ctx, u.ID, &short, nil, nil, nil); !errors.Is(err, ErrPasswordTooShort) {
		t.Errorf("short password update: %v, want ErrPasswordTooShort", err)
	}

	var stored string
	if err := s.db.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, u.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "argon2id$m=65536,t=1,p=4$") || len(strings.Split(stored, "$")) != 4 {
		t.Errorf("unexpected parameterized hash format: %q", stored)
	}

	// Legacy 3-part hash format must still verify.
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("legacy123"), salt, 1, 64*1024, 4, 32)
	legacyHash := "argon2id$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(key)
	if _, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, legacyHash, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, "alice", "legacy123"); err != nil {
		t.Errorf("legacy 3-part hash verify failed: %v", err)
	}
	if _, err := s.Verify(ctx, "alice", "wrongpass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("legacy hash wrong password: %v", err)
	}
}

func TestLastAdminProtection(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	admin, _ := s.CreateUser(ctx, "admin", "pass1234", "", RoleAdmin)
	user, _ := s.CreateUser(ctx, "reader", "pass1234", "", RoleUser)

	if err := s.DeleteUser(ctx, admin.ID); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("delete last admin: %v", err)
	}
	demote := RoleUser
	if err := s.UpdateUser(ctx, admin.ID, nil, nil, &demote, nil); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("demote last admin: %v", err)
	}
	off := true
	if err := s.UpdateUser(ctx, admin.ID, nil, nil, nil, &off); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("disable last admin: %v", err)
	}

	// The second admin removes the protection
	promote := RoleAdmin
	if err := s.UpdateUser(ctx, user.ID, nil, nil, &promote, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, admin.ID); err != nil {
		t.Errorf("delete admin with another present: %v", err)
	}
}

func TestDisabledUserAndPasswordChange(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	u, _ := s.CreateUser(ctx, "reader", "pass1234", "", RoleUser)
	token, _, err := s.Login(ctx, "reader", "pass1234")
	if err != nil {
		t.Fatal(err)
	}

	// Disabling kills the session and forbids login
	off := true
	if err := s.UpdateUser(ctx, u.ID, nil, nil, nil, &off); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetByToken(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Error("session must die on disable")
	}
	if _, _, err := s.Login(ctx, "reader", "pass1234"); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("disabled user must not log in")
	}

	// Re-enabling + password change resets sessions
	on := false
	s.UpdateUser(ctx, u.ID, nil, nil, nil, &on)
	token, _, _ = s.Login(ctx, "reader", "pass1234")
	newPass := "newpass99"
	if err := s.UpdateUser(ctx, u.ID, &newPass, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetByToken(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Error("session must die on password change")
	}
	if _, _, err := s.Login(ctx, "reader", "newpass99"); err != nil {
		t.Errorf("new password must work: %v", err)
	}
}

func TestDuplicateLogin(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	s.CreateUser(ctx, "reader", "pass1234", "", RoleUser)
	if _, err := s.CreateUser(ctx, "Reader", "pass1234", "", RoleUser); !errors.Is(err, ErrLoginTaken) {
		t.Errorf("case-insensitive duplicate: %v", err)
	}
}

func TestUpsertExternalUser(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	if _, err := s.UpsertExternalUser(ctx, ExternalIdentity{Provider: "", Subject: "sub1"}); err == nil {
		t.Error("empty provider must fail")
	}
	if _, err := s.UpsertExternalUser(ctx, ExternalIdentity{Provider: "oidc", Subject: ""}); err == nil {
		t.Error("empty subject must fail")
	}

	// Existing local admin must NOT be hijacked when AutoLinkLogin=false.
	localAdmin, err := s.CreateUser(ctx, "admin", "secret123", "Local Admin", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}

	nonHijack, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider:      "oidc",
		Subject:       "sub-hijack",
		Login:         "admin",
		DisplayName:   "Attacker",
		Email:         "attacker@example.com",
		AutoLinkLogin: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if nonHijack.ID == localAdmin.ID || nonHijack.Login != "admin-2" || nonHijack.Role != RoleUser {
		t.Errorf("unexpected non-hijack user: %+v", nonHijack)
	}
	// External user has no local password.
	if _, err := s.Verify(ctx, nonHijack.Login, ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("external user must not verify empty local password: %v", err)
	}

	// Repeated login by (provider, subject) returns same user and updates display name & email.
	again, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider:    "oidc",
		Subject:     "sub-hijack",
		Login:       "admin",
		DisplayName: "Updated Name",
		Email:       "new@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != nonHijack.ID || again.DisplayName != "Updated Name" {
		t.Errorf("repeated login mismatch: %+v", again)
	}
	var storedEmail string
	if err := s.db.QueryRow(`SELECT email FROM user_identities WHERE provider = 'oidc' AND subject = 'sub-hijack'`).Scan(&storedEmail); err != nil {
		t.Fatal(err)
	}
	if storedEmail != "new@example.com" {
		t.Errorf("stored email = %q, want new@example.com", storedEmail)
	}

	// AdminGroups promotion & demotion (with localAdmin still present).
	promoted, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider:    "oidc",
		Subject:     "sub-hijack",
		Groups:      []string{"readers", "polka-admins"},
		AdminGroups: []string{"polka-admins"},
	})
	if err != nil || promoted.Role != RoleAdmin {
		t.Fatalf("promote via AdminGroups: %+v, %v", promoted, err)
	}
	demoted, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider:    "oidc",
		Subject:     "sub-hijack",
		Groups:      []string{"readers"},
		AdminGroups: []string{"polka-admins"},
	})
	if err != nil || demoted.Role != RoleUser {
		t.Fatalf("demote via AdminGroups: %+v, %v", demoted, err)
	}

	// AutoLinkLogin=true links to existing local account, and protects last admin from demotion.
	linked, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider:      "proxy",
		Subject:       "proxy-admin",
		Login:         "ADMIN",
		Email:         "admin@example.com",
		Groups:        []string{"readers"},
		AdminGroups:   []string{"polka-admins"},
		AutoLinkLogin: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if linked.ID != localAdmin.ID {
		t.Errorf("AutoLinkLogin did not link to localAdmin: got %d want %d", linked.ID, localAdmin.ID)
	}
	if linked.Role != RoleAdmin {
		t.Errorf("last admin must not be demoted by AdminGroups: got role %q", linked.Role)
	}

	// Disabled external user is rejected.
	off := true
	if err := s.UpdateUser(ctx, nonHijack.ID, nil, nil, nil, &off); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider: "oidc",
		Subject:  "sub-hijack",
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("disabled external user: %v, want ErrInvalidCredentials", err)
	}

	// Email local-part fallback and subject fallback for login derivation.
	fromEmail, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider: "oidc",
		Subject:  "sub-email",
		Email:    "alice.smith@example.com",
	})
	if err != nil || fromEmail.Login != "alice.smith" {
		t.Errorf("email fallback: %+v, %v", fromEmail, err)
	}
	fromSub, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider: "oidc",
		Subject:  "https://idp.example/users/42",
	})
	if err != nil || fromSub.Login == "" || strings.Contains(fromSub.Login, "/") {
		t.Errorf("subject fallback: %+v, %v", fromSub, err)
	}
}

func TestAppPasswordsAndVerifyBasic(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	localUser, err := s.CreateUser(ctx, "reader", "localpass99", "Reader", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	extUser, err := s.UpsertExternalUser(ctx, ExternalIdentity{
		Provider: "oidc",
		Subject:  "ext-1",
		Login:    "extreader",
	})
	if err != nil {
		t.Fatal(err)
	}

	ap, secret, err := s.CreateAppPassword(ctx, extUser.ID, "Moon+ Reader")
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 24 || ap.Label != "Moon+ Reader" {
		t.Errorf("CreateAppPassword: ap=%+v len(secret)=%d", ap, len(secret))
	}

	list, err := s.ListAppPasswords(ctx, extUser.ID)
	if err != nil || len(list) != 1 || list[0].ID != ap.ID {
		t.Fatalf("ListAppPasswords: %+v, %v", list, err)
	}

	// VerifyBasic accepts local password for localUser.
	if u, err := s.VerifyBasic(ctx, "reader", "localpass99"); err != nil || u.ID != localUser.ID {
		t.Errorf("VerifyBasic local password: %+v, %v", u, err)
	}
	// VerifyBasic rejects wrong secret.
	if _, err := s.VerifyBasic(ctx, "extreader", "wrongsecret"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("VerifyBasic wrong secret: %v", err)
	}
	// VerifyBasic accepts app password for external user and updates last_used_at.
	if u, err := s.VerifyBasic(ctx, "extreader", secret); err != nil || u.ID != extUser.ID {
		t.Fatalf("VerifyBasic app password: %+v, %v", u, err)
	}
	list, err = s.ListAppPasswords(ctx, extUser.ID)
	if err != nil || list[0].LastUsedAt == "" {
		t.Errorf("last_used_at must be populated: %+v, %v", list, err)
	}

	// Disabled user rejected even with valid app password.
	off := true
	if err := s.UpdateUser(ctx, extUser.ID, nil, nil, nil, &off); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyBasic(ctx, "extreader", secret); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("disabled user VerifyBasic: %v", err)
	}

	// DeleteAppPassword enforces user ownership.
	if err := s.DeleteAppPassword(ctx, localUser.ID, ap.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-user delete app password: %v, want ErrNotFound", err)
	}
	if err := s.DeleteAppPassword(ctx, extUser.ID, ap.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListAppPasswords(ctx, extUser.ID); err != nil || len(list) != 0 {
		t.Errorf("app password not deleted: %+v, %v", list, err)
	}
}

func TestSessionRenewalAndCleanup(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	u, err := s.CreateUser(ctx, "alice", "secret123", "", RoleUser)
	if err != nil {
		t.Fatal(err)
	}

	tok, err := s.CreateSessionForUser(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Fresh session does not renew.
	got, renewed, err := s.GetByTokenWithRenewal(ctx, tok)
	if err != nil || got.ID != u.ID || renewed {
		t.Fatalf("fresh GetByTokenWithRenewal: got=%+v renewed=%v err=%v", got, renewed, err)
	}

	// Session with < half TTL left renews.
	nearExpiry := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	if _, err := s.db.Exec(`UPDATE sessions SET expires_at = ? WHERE token_hash = ?`, nearExpiry, tokenHash(tok)); err != nil {
		t.Fatal(err)
	}
	got, renewed, err = s.GetByTokenWithRenewal(ctx, tok)
	if err != nil || got.ID != u.ID || !renewed {
		t.Fatalf("half-life GetByTokenWithRenewal: got=%+v renewed=%v err=%v", got, renewed, err)
	}
	var updatedExp string
	if err := s.db.QueryRow(`SELECT expires_at FROM sessions WHERE token_hash = ?`, tokenHash(tok)).Scan(&updatedExp); err != nil {
		t.Fatal(err)
	}
	if updatedExp <= nearExpiry {
		t.Errorf("expires_at not extended: %q <= %q", updatedExp, nearExpiry)
	}

	// Expired session is cleaned up by CleanupExpiredSessions.
	expiredTok, err := s.CreateSessionForUser(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339)
	if _, err := s.db.Exec(`UPDATE sessions SET expires_at = ? WHERE token_hash = ?`, past, tokenHash(expiredTok)); err != nil {
		t.Fatal(err)
	}
	if err := s.CleanupExpiredSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetByToken(ctx, expiredTok); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired token should be removed: %v", err)
	}
	if _, err := s.GetByToken(ctx, tok); err != nil {
		t.Errorf("active token should remain: %v", err)
	}
}

func TestGuestIsGuestAndMigration(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	// Real user starting with "guest-" must NOT be treated as a guest.
	realUser, err := s.CreateUser(ctx, "guest-alice", "secret123", "Alice", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	_, guestUser, err := s.CreateGuest(ctx)
	if err != nil {
		t.Fatal(err)
	}

	old := time.Now().UTC().Add(-48 * time.Hour).Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`UPDATE users SET created_at = ? WHERE id IN (?, ?)`, old, realUser.ID, guestUser.ID); err != nil {
		t.Fatal(err)
	}

	removed, err := s.CleanupGuests(ctx, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}
	if _, err := s.GetByID(ctx, realUser.ID); err != nil {
		t.Errorf("real user guest-alice must survive cleanup: %v", err)
	}
	if _, err := s.GetByID(ctx, guestUser.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("guest user should be deleted: %v", err)
	}

	// Simulate legacy DB without is_guest column and verify migrateAuth backfills only on upgrade.
	legacyPath := filepath.Join(t.TempDir(), "legacy.db")
	ls, err := Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ls.db.Exec(`ALTER TABLE users DROP COLUMN is_guest`); err != nil {
		t.Fatal(err)
	}
	if _, err := ls.db.Exec(`INSERT INTO users (login, password_hash, display_name, role) VALUES ('guest-old', '!', 'Guest', 'user')`); err != nil {
		t.Fatal(err)
	}
	ls.Close()

	ls, err = Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	var isGuest int
	if err := ls.db.QueryRow(`SELECT is_guest FROM users WHERE login = 'guest-old'`).Scan(&isGuest); err != nil || isGuest != 1 {
		t.Errorf("legacy backfill is_guest = %d, err=%v", isGuest, err)
	}
	// Creating a new real user named guest-bob after migration keeps is_guest=0 across reopen.
	bob, err := ls.CreateUser(ctx, "guest-bob", "secret123", "Bob", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	ls.Close()
	ls, err = Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := ls.db.QueryRow(`SELECT is_guest FROM users WHERE id = ?`, bob.ID).Scan(&isGuest); err != nil || isGuest != 0 {
		t.Errorf("guest-bob is_guest after reopen = %d, err=%v", isGuest, err)
	}
}

func TestKosyncKeyHashingAndVerification(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	u, err := s.CreateUser(ctx, "reader", "secret123", "", RoleUser)
	if err != nil {
		t.Fatal(err)
	}

	sum := md5.Sum([]byte("devicepass"))
	rawLower := hex.EncodeToString(sum[:])
	rawUpper := strings.ToUpper(rawLower)

	if err := s.SetKosyncKey(ctx, u.ID, rawUpper); err != nil {
		t.Fatal(err)
	}
	stored := s.KosyncKey(ctx, u.ID)
	if !strings.HasPrefix(stored, "sha256:") || stored == rawLower || stored == rawUpper {
		t.Errorf("SetKosyncKey must store sha256 hash, got %q", stored)
	}
	if !s.VerifyKosyncKey(ctx, u.ID, rawLower) {
		t.Error("VerifyKosyncKey lower failed")
	}
	if !s.VerifyKosyncKey(ctx, u.ID, rawUpper) {
		t.Error("VerifyKosyncKey upper failed")
	}
	if s.VerifyKosyncKey(ctx, u.ID, strings.Repeat("0", 32)) {
		t.Error("VerifyKosyncKey accepted wrong key")
	}

	// Legacy raw 32-hex key stored directly in settings remains verifiable.
	if err := s.SetSetting(ctx, kosyncKeySetting(u.ID), rawLower); err != nil {
		t.Fatal(err)
	}
	if !s.VerifyKosyncKey(ctx, u.ID, rawUpper) {
		t.Error("VerifyKosyncKey legacy raw key upper failed")
	}
	if s.VerifyKosyncKey(ctx, u.ID, strings.Repeat("f", 32)) {
		t.Error("VerifyKosyncKey legacy raw key accepted wrong key")
	}

	// Empty key disables sync.
	if err := s.SetKosyncKey(ctx, u.ID, ""); err != nil {
		t.Fatal(err)
	}
	if s.VerifyKosyncKey(ctx, u.ID, rawLower) {
		t.Error("VerifyKosyncKey must reject after disabling")
	}
}

func TestTransactionalMutations(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	admin, err := s.CreateUser(ctx, "admin", "secret123", "Admin", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}

	// Failed UpdateUser (ErrLastAdmin) leaves display_name untouched.
	newName := "Changed"
	demote := RoleUser
	if err := s.UpdateUser(ctx, admin.ID, nil, &newName, &demote, nil); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin, got %v", err)
	}
	got, err := s.GetByID(ctx, admin.ID)
	if err != nil || got.DisplayName != "Admin" {
		t.Errorf("UpdateUser partial mutation on error: %+v, %v", got, err)
	}

	// Wishlist is idempotent.
	w1, err := s.Wishlist(ctx, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := s.Wishlist(ctx, admin.ID)
	if err != nil || w1.ID != w2.ID {
		t.Errorf("Wishlist not idempotent: %+v vs %+v, %v", w1, w2, err)
	}

	// Failed MergeState rolls back earlier progress/ratings in the same call.
	err = s.MergeState(ctx, admin.ID, &SyncState{
		Progress: []ProgressState{{BookID: 777, Chapter: 3, UpdatedAt: "2025-01-01 00:00:00"}},
		Lists:    []ListState{{Name: ""}}, // fails createListTx ("list name is required")
	})
	if err == nil {
		t.Fatal("expected MergeState failure on empty list name")
	}
	if _, err := s.GetProgress(ctx, admin.ID, 777); !errors.Is(err, ErrNotFound) {
		t.Errorf("MergeState was not atomic: GetProgress(777) = %v, want ErrNotFound", err)
	}
}
