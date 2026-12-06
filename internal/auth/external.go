package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ExternalIdentity describes an authenticated user from OIDC or a trusted reverse proxy.
type ExternalIdentity struct {
	Provider      string
	Subject       string
	Login         string
	DisplayName   string
	Email         string
	Groups        []string
	AdminGroups   []string
	AutoLinkLogin bool
}

// UpsertExternalUser resolves or provisions a local account for an external
// identity without granting a local password.
func (s *Service) UpsertExternalUser(ctx context.Context, ext ExternalIdentity) (*User, error) {
	provider := strings.TrimSpace(ext.Provider)
	subject := strings.TrimSpace(ext.Subject)
	if provider == "" || subject == "" {
		return nil, errors.New("external identity provider and subject are required")
	}

	displayName := strings.TrimSpace(ext.DisplayName)
	email := strings.TrimSpace(ext.Email)
	loginHint := strings.TrimSpace(ext.Login)

	var out *User
	err := withTx(ctx, s.db, func(tx *sql.Tx) error {
		var userID int64
		err := tx.QueryRowContext(ctx,
			`SELECT user_id FROM user_identities WHERE provider = ? AND subject = ?`,
			provider, subject).Scan(&userID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		if err == nil {
			u, err := getByIDTx(ctx, tx, userID)
			if err != nil {
				return err
			}
			if u.Disabled {
				return ErrInvalidCredentials
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE user_identities SET email = ? WHERE provider = ? AND subject = ?`,
				email, provider, subject); err != nil {
				return err
			}
			if err := syncExternalUserTx(ctx, tx, u, displayName, ext.Groups, ext.AdminGroups); err != nil {
				return err
			}
			out = u
			return nil
		}

		if ext.AutoLinkLogin && loginHint != "" {
			var u User
			err := tx.QueryRowContext(ctx, `
				SELECT id, login, display_name, role, disabled, created_at
				FROM users WHERE login = ? AND is_guest = 0`, loginHint).
				Scan(&u.ID, &u.Login, &u.DisplayName, &u.Role, &u.Disabled, &u.CreatedAt)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				if u.Disabled {
					return ErrInvalidCredentials
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO user_identities (provider, subject, user_id, email)
					VALUES (?, ?, ?, ?)`,
					provider, subject, u.ID, email); err != nil {
					return err
				}
				if err := syncExternalUserTx(ctx, tx, &u, displayName, ext.Groups, ext.AdminGroups); err != nil {
					return err
				}
				out = &u
				return nil
			}
		}

		base := deriveCandidateLogin(loginHint, email, subject)
		login, err := findFreeLoginTx(ctx, tx, base)
		if err != nil {
			return err
		}
		role := RoleUser
		if len(ext.AdminGroups) > 0 {
			role = roleFromGroups(ext.Groups, ext.AdminGroups)
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO users (login, password_hash, display_name, role, is_guest)
			VALUES (?, '', ?, ?, 0)`,
			login, displayName, role)
		if err != nil {
			return err
		}
		newID, _ := res.LastInsertId()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_identities (provider, subject, user_id, email)
			VALUES (?, ?, ?, ?)`,
			provider, subject, newID, email); err != nil {
			return err
		}
		u, err := getByIDTx(ctx, tx, newID)
		if err != nil {
			return err
		}
		out = u
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func syncExternalUserTx(ctx context.Context, tx *sql.Tx, u *User, displayName string, groups, adminGroups []string) error {
	if displayName != "" && displayName != u.DisplayName {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET display_name = ? WHERE id = ?`, displayName, u.ID); err != nil {
			return err
		}
		u.DisplayName = displayName
	}
	if len(adminGroups) == 0 {
		return nil
	}
	desired := roleFromGroups(groups, adminGroups)
	if desired == u.Role {
		return nil
	}
	if desired == RoleUser && u.Role == RoleAdmin {
		n, err := adminsBesideTx(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			// Never demote the last active administrator.
			return nil
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET role = ? WHERE id = ?`, desired, u.ID); err != nil {
		return err
	}
	u.Role = desired
	return nil
}

func roleFromGroups(groups, adminGroups []string) string {
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		for _, ag := range adminGroups {
			if g == strings.TrimSpace(ag) {
				return RoleAdmin
			}
		}
	}
	return RoleUser
}

func deriveCandidateLogin(loginHint, email, subject string) string {
	if loginHint != "" {
		return sanitizeLogin(loginHint)
	}
	if email != "" {
		if local, _, ok := strings.Cut(email, "@"); ok && strings.TrimSpace(local) != "" {
			return sanitizeLogin(local)
		}
	}
	return sanitizeLogin(subject)
}

func sanitizeLogin(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(s) {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' || r == '@'
		if ok {
			b.WriteRune(r)
			prevDash = r == '-'
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "-")
	}
	if out == "" {
		return "user"
	}
	return out
}

func findFreeLoginTx(ctx context.Context, tx *sql.Tx, base string) (string, error) {
	candidate := base
	for i := 2; ; i++ {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE login = ?`, candidate).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}
