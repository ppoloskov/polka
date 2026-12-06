package auth

import (
	"context"
	"database/sql"
	"encoding/hex"
	"time"
)

// Guest accounts for demo mode: every browser session gets an
// ephemeral user so ratings, lists and progress work, and a cleanup
// job wipes the account (with all its data) when it gets stale.

const guestPrefix = "guest-"

// CreateGuest creates an ephemeral demo user with a ready session.
// Returns the session token to be set as a cookie. Guests never log in
// with a password (only the session cookie), so we store a disabled
// hash placeholder instead of running argon2 — that keeps guest
// creation cheap and unusable for password login.
func (s *Service) CreateGuest(ctx context.Context) (string, *User, error) {
	login := guestPrefix + hex.EncodeToString(randomBytes(8))
	var token string
	var u *User
	err := withTx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO users (login, password_hash, display_name, role, is_guest)
			VALUES (?, '!', 'Guest', ?, 1)`,
			login, RoleUser)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		u, err = getByIDTx(ctx, tx, id)
		if err != nil {
			return err
		}
		token, err = createSessionTx(ctx, tx, u.ID, 24*time.Hour)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	return token, u, nil
}

// CleanupGuests deletes guest accounts older than maxAge together with
// their sessions, progress, ratings and lists (FK cascade). Returns the
// number of accounts removed.
func (s *Service) CleanupGuests(ctx context.Context, maxAge time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-maxAge).Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM users WHERE is_guest = 1 AND datetime(created_at) <= datetime(?)`,
		cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
