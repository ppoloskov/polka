// Package auth — users, passwords and sessions. Stored in a separate
// users.db database so that re-importing the collection does not affect accounts.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vestigiumincaligne/polka/internal/sqlitedrv"
	"golang.org/x/crypto/argon2"
)

const (
	RoleUser  = "user"
	RoleAdmin = "admin"

	MinPasswordLen = 8

	sessionTTL = 7 * 24 * time.Hour

	argonMemory  uint32 = 64 * 1024
	argonTime    uint32 = 1
	argonThreads uint8  = 4
	argonKeyLen  uint32 = 32
)

var (
	ErrInvalidCredentials = errors.New("invalid login or password")
	ErrNotFound           = errors.New("user not found")
	ErrLoginTaken         = errors.New("login already exists")
	ErrLastAdmin          = errors.New("cannot remove the last administrator")
	ErrPasswordTooShort   = errors.New("password must be at least 8 characters")
)

// dummyPasswordHash is precomputed at init so failed/missing/disabled lookups
// still pay the Argon2id cost and do not leak account state via timing.
var dummyPasswordHash = hashPassword("polka-dummy-timing-guard")

type User struct {
	ID          int64
	Login       string
	DisplayName string
	Role        string
	Disabled    bool
	CreatedAt   string
}

func (u *User) IsAdmin() bool { return u.Role == RoleAdmin }

type AppPassword struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"userId"`
	Label      string `json:"label"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
}

type Service struct {
	db *sql.DB
}

type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func withTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id            INTEGER PRIMARY KEY,
	login         TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT NOT NULL,
	display_name  TEXT NOT NULL DEFAULT '',
	role          TEXT NOT NULL DEFAULT 'user',
	disabled      INTEGER NOT NULL DEFAULT 0,
	is_guest      INTEGER NOT NULL DEFAULT 0,
	created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	expires_at TEXT NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions (user_id);
CREATE TABLE IF NOT EXISTS user_identities (
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	email      TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	PRIMARY KEY (provider, subject)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_user_identities_user ON user_identities (user_id);
CREATE TABLE IF NOT EXISTS app_passwords (
	id           INTEGER PRIMARY KEY,
	user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	label        TEXT NOT NULL DEFAULT '',
	secret_hash  TEXT NOT NULL,
	created_at   TEXT NOT NULL DEFAULT (datetime('now')),
	last_used_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_app_passwords_user ON app_passwords (user_id);
`

func Open(path string) (*Service, error) {
	db, err := sqlitedrv.Open(path, sqlitedrv.Options{
		WAL: true, BusyTimeout: 10000, ForeignKeys: true, SyncNormal: true,
	})
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + progressSchema + settingsSchema + listsSchema + kosyncSchema + bookmarksSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("auth schema: %w", err)
	}
	if err := migrateProgress(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("auth migration: %w", err)
	}
	if err := migrateAuth(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("auth migration: %w", err)
	}
	return &Service{db: db}, nil
}

func migrateAuth(db *sql.DB) error {
	return withTx(context.Background(), db, func(tx *sql.Tx) error {
		rows, err := tx.Query(`PRAGMA table_info(users)`)
		if err != nil {
			return err
		}
		hasIsGuest := false
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, kind string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
				rows.Close()
				return err
			}
			if name == "is_guest" {
				hasIsGuest = true
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if !hasIsGuest {
			if _, err := tx.Exec(`ALTER TABLE users ADD COLUMN is_guest INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE users SET is_guest = 1 WHERE login LIKE 'guest-%'`); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`
			CREATE TABLE IF NOT EXISTS user_identities (
				provider   TEXT NOT NULL,
				subject    TEXT NOT NULL,
				user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
				email      TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (provider, subject)
			) WITHOUT ROWID;
			CREATE INDEX IF NOT EXISTS idx_user_identities_user ON user_identities (user_id);
			CREATE TABLE IF NOT EXISTS app_passwords (
				id           INTEGER PRIMARY KEY,
				user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
				label        TEXT NOT NULL DEFAULT '',
				secret_hash  TEXT NOT NULL,
				created_at   TEXT NOT NULL DEFAULT (datetime('now')),
				last_used_at TEXT NOT NULL DEFAULT ''
			);
			CREATE INDEX IF NOT EXISTS idx_app_passwords_user ON app_passwords (user_id);
		`); err != nil {
			return err
		}
		return nil
	})
}

func (s *Service) Close() error { return s.db.Close() }

// --- Passwords: argon2id, parameters embedded in the hash ---

func hashPassword(password string) string {
	salt := randomBytes(16)
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("argon2id$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads, hex.EncodeToString(salt), hex.EncodeToString(key))
}

func verifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if parts[0] != "argon2id" {
		return false
	}
	mem, timeCost, threads := argonMemory, argonTime, argonThreads
	var saltHex, keyHex string
	switch len(parts) {
	case 3:
		saltHex, keyHex = parts[1], parts[2]
	case 4:
		if _, err := fmt.Sscanf(parts[1], "m=%d,t=%d,p=%d", &mem, &timeCost, &threads); err != nil {
			return false
		}
		if fmt.Sprintf("m=%d,t=%d,p=%d", mem, timeCost, threads) != parts[1] ||
			mem == 0 || timeCost == 0 || threads == 0 {
			return false
		}
		saltHex, keyHex = parts[2], parts[3]
	default:
		return false
	}
	salt, err1 := hex.DecodeString(saltHex)
	want, err2 := hex.DecodeString(keyHex)
	if err1 != nil || err2 != nil || len(salt) == 0 || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, mem, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand must not fail
	}
	return b
}

func randomToken(length int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	const maxByte = 256 - (256 % len(alphabet))
	out := make([]byte, 0, length)
	buf := make([]byte, length*2)
	for len(out) < length {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		for _, v := range buf {
			if int(v) >= maxByte {
				continue
			}
			out = append(out, alphabet[int(v)%len(alphabet)])
			if len(out) == length {
				break
			}
		}
	}
	return string(out)
}

// RandomPassword returns a random password for initial setup.
func RandomPassword() string {
	return randomToken(14)
}

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// --- Sessions ---

// EnsureLogin returns the user by login, creating it if
// missing (for desktop mode with auto-login).
func (s *Service) EnsureLogin(ctx context.Context, login, displayName, role string) (*User, error) {
	var u User
	err := s.db.QueryRowContext(ctx, `
		SELECT id, login, display_name, role, disabled, created_at
		FROM users WHERE login = ?`, login).
		Scan(&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt)
	if err == nil {
		return &u, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return s.CreateUser(ctx, login, RandomPassword(), displayName, role)
}

// Verify checks login/password without opening a session.
func (s *Service) Verify(ctx context.Context, login, password string) (*User, error) {
	var u User
	var hash string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, login, password_hash, display_name, role, disabled, created_at
		FROM users WHERE login = ?`, strings.TrimSpace(login)).
		Scan(&u.ID, &u.Login, &hash, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		verifyPassword(password, dummyPasswordHash)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	targetHash := hash
	if targetHash == "" || targetHash == "!" {
		targetHash = dummyPasswordHash
	}
	ok := verifyPassword(password, targetHash)
	if u.Disabled || hash == "" || hash == "!" || !ok {
		return nil, ErrInvalidCredentials
	}
	return &u, nil
}

// CreateSessionForUser opens a new session for userID and returns the raw token.
func (s *Service) CreateSessionForUser(ctx context.Context, userID int64) (string, error) {
	return createSessionTx(ctx, s.db, userID, sessionTTL)
}

func createSessionTx(ctx context.Context, q dbtx, userID int64, ttl time.Duration) (string, error) {
	token := hex.EncodeToString(randomBytes(32))
	expires := time.Now().UTC().Add(ttl)
	if _, err := q.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		tokenHash(token), userID, expires.Format(time.RFC3339)); err != nil {
		return "", err
	}
	return token, nil
}

// Login verifies credentials and opens a session.
func (s *Service) Login(ctx context.Context, login, password string) (string, *User, error) {
	u, err := s.Verify(ctx, login, password)
	if err != nil {
		return "", nil, err
	}
	token, err := s.CreateSessionForUser(ctx, u.ID)
	if err != nil {
		return "", nil, err
	}
	return token, u, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash(token))
	return err
}

// GetByTokenWithRenewal returns the session's user and whether sliding renewal
// extended the session expiry.
func (s *Service) GetByTokenWithRenewal(ctx context.Context, token string) (*User, bool, error) {
	if token == "" {
		return nil, false, ErrNotFound
	}
	var u User
	var expiresStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.login, u.display_name, u.role, u.disabled, u.created_at, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?`, tokenHash(token)).
		Scan(&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt, &expiresStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, err
	}

	expires, err := time.Parse(time.RFC3339, expiresStr)
	if err != nil || time.Now().UTC().After(expires) || u.Disabled {
		if _, derr := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash(token)); derr != nil {
			return nil, false, derr
		}
		return nil, false, ErrNotFound
	}

	if time.Until(expires) < sessionTTL/2 {
		newExpires := time.Now().UTC().Add(sessionTTL)
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET expires_at = ? WHERE token_hash = ?`,
			newExpires.Format(time.RFC3339), tokenHash(token)); err != nil {
			return nil, false, err
		}
		return &u, true, nil
	}
	return &u, false, nil
}

// GetByToken returns the session's user. A session past half of its
// lifetime gets extended (sliding renewal).
func (s *Service) GetByToken(ctx context.Context, token string) (*User, error) {
	u, _, err := s.GetByTokenWithRenewal(ctx, token)
	return u, err
}

// CleanupExpiredSessions deletes sessions whose expiration timestamp is in the past.
func (s *Service) CleanupExpiredSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE expires_at < ?`,
		time.Now().UTC().Format(time.RFC3339))
	return err
}

// --- App passwords & HTTP Basic ---

// CreateAppPassword generates a 24-character app password for userID and stores
// its Argon2id hash. The plaintext secret is returned once.
func (s *Service) CreateAppPassword(ctx context.Context, userID int64, label string) (*AppPassword, string, error) {
	if _, err := s.GetByID(ctx, userID); err != nil {
		return nil, "", err
	}
	secret := randomToken(24)
	hash := hashPassword(secret)
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO app_passwords (user_id, label, secret_hash) VALUES (?, ?, ?)`,
		userID, strings.TrimSpace(label), hash)
	if err != nil {
		return nil, "", err
	}
	id, _ := res.LastInsertId()
	var ap AppPassword
	err = s.db.QueryRowContext(ctx, `
		SELECT id, user_id, label, created_at, last_used_at
		FROM app_passwords WHERE id = ?`, id).
		Scan(&ap.ID, &ap.UserID, &ap.Label, &ap.CreatedAt, &ap.LastUsedAt)
	if err != nil {
		return nil, "", err
	}
	return &ap, secret, nil
}

// ListAppPasswords lists all app passwords for userID without their secret hashes.
func (s *Service) ListAppPasswords(ctx context.Context, userID int64) ([]AppPassword, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, label, created_at, last_used_at
		FROM app_passwords WHERE user_id = ?
		ORDER BY created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppPassword
	for rows.Next() {
		var ap AppPassword
		if err := rows.Scan(&ap.ID, &ap.UserID, &ap.Label, &ap.CreatedAt, &ap.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

// DeleteAppPassword removes an app password owned by userID.
func (s *Service) DeleteAppPassword(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM app_passwords WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// VerifyBasic checks HTTP Basic credentials against the user's password or any
// of their app passwords. Always runs Argon2id on failure to mitigate timing attacks.
func (s *Service) VerifyBasic(ctx context.Context, login, secret string) (*User, error) {
	var u User
	var hash string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, login, password_hash, display_name, role, disabled, created_at
		FROM users WHERE login = ?`, strings.TrimSpace(login)).
		Scan(&u.ID, &u.Login, &hash, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		verifyPassword(secret, dummyPasswordHash)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}

	ranArgon := false
	if hash != "" && hash != "!" {
		ranArgon = true
		ok := verifyPassword(secret, hash)
		if u.Disabled {
			return nil, ErrInvalidCredentials
		}
		if ok {
			return &u, nil
		}
	}
	if u.Disabled {
		verifyPassword(secret, dummyPasswordHash)
		return nil, ErrInvalidCredentials
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, secret_hash FROM app_passwords WHERE user_id = ? ORDER BY id`, u.ID)
	if err != nil {
		return nil, err
	}
	type apRow struct {
		id   int64
		hash string
	}
	var aps []apRow
	for rows.Next() {
		var r apRow
		if err := rows.Scan(&r.id, &r.hash); err != nil {
			rows.Close()
			return nil, err
		}
		aps = append(aps, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, ap := range aps {
		ranArgon = true
		if verifyPassword(secret, ap.hash) {
			if _, err := s.db.ExecContext(ctx,
				`UPDATE app_passwords SET last_used_at = datetime('now') WHERE id = ?`, ap.id); err != nil {
				return nil, err
			}
			return &u, nil
		}
	}
	if !ranArgon {
		verifyPassword(secret, dummyPasswordHash)
	}
	return nil, ErrInvalidCredentials
}

// --- User management ---

func (s *Service) UsersCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

func adminsBesideTx(ctx context.Context, q dbtx, excludeID int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT count(*) FROM users WHERE role = ? AND disabled = 0 AND id != ?`,
		RoleAdmin, excludeID).Scan(&n)
	return n, err
}

func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, login, display_name, role, disabled, created_at
		FROM users ORDER BY login`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Service) CreateUser(ctx context.Context, login, password, displayName, role string) (*User, error) {
	login = strings.TrimSpace(login)
	if login == "" || password == "" {
		return nil, errors.New("login and password are required")
	}
	if len(password) < MinPasswordLen {
		return nil, ErrPasswordTooShort
	}
	if role != RoleAdmin {
		role = RoleUser
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO users (login, password_hash, display_name, role) VALUES (?, ?, ?, ?)`,
		login, hashPassword(password), strings.TrimSpace(displayName), role)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, ErrLoginTaken
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetByID(ctx, id)
}

func getByIDTx(ctx context.Context, q dbtx, id int64) (*User, error) {
	var u User
	err := q.QueryRowContext(ctx, `
		SELECT id, login, display_name, role, disabled, created_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Service) GetByID(ctx context.Context, id int64) (*User, error) {
	return getByIDTx(ctx, s.db, id)
}

// UpdateUser changes the provided fields (nil — leave as is). Demoting
// or disabling the last administrator is forbidden.
func (s *Service) UpdateUser(ctx context.Context, id int64, password, displayName, role *string, disabled *bool) error {
	if password != nil && *password != "" && len(*password) < MinPasswordLen {
		return ErrPasswordTooShort
	}
	return withTx(ctx, s.db, func(tx *sql.Tx) error {
		u, err := getByIDTx(ctx, tx, id)
		if err != nil {
			return err
		}

		demoting := role != nil && *role != RoleAdmin && u.Role == RoleAdmin
		disabling := disabled != nil && *disabled && !u.Disabled
		if u.Role == RoleAdmin && (demoting || disabling) {
			if n, err := adminsBesideTx(ctx, tx, id); err != nil {
				return err
			} else if n == 0 {
				return ErrLastAdmin
			}
		}

		if password != nil && *password != "" {
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET password_hash = ? WHERE id = ?`, hashPassword(*password), id); err != nil {
				return err
			}
			// A password change resets the user's other sessions.
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
				return err
			}
		}
		if displayName != nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET display_name = ? WHERE id = ?`, strings.TrimSpace(*displayName), id); err != nil {
				return err
			}
		}
		if role != nil {
			r := RoleUser
			if *role == RoleAdmin {
				r = RoleAdmin
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET role = ? WHERE id = ?`, r, id); err != nil {
				return err
			}
		}
		if disabled != nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET disabled = ? WHERE id = ?`, boolToInt(*disabled), id); err != nil {
				return err
			}
			if *disabled {
				if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Service) DeleteUser(ctx context.Context, id int64) error {
	return withTx(ctx, s.db, func(tx *sql.Tx) error {
		u, err := getByIDTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if u.Role == RoleAdmin {
			if n, err := adminsBesideTx(ctx, tx, id); err != nil {
				return err
			} else if n == 0 {
				return ErrLastAdmin
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		return err
	})
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
