package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/vestigiumincaligne/polka/internal/auth"
	"github.com/vestigiumincaligne/polka/internal/config"
)

const sessionCookie = "polka_session"

type userCtxKey struct{}

// authRequired is fail-closed: any mode other than explicit public/demo/desktop
// requires authentication.
func (s *Server) authRequired() bool {
	return s.cfg.Auth != config.AuthPublic && s.cfg.Auth != config.AuthDemo && s.cfg.Auth != config.AuthDesktop
}

// authenticate resolves the user once per request and stores it in r.Context().
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := s.resolveUser(w, r)
		if u != nil {
			r = r.WithContext(context.WithValue(r.Context(), userCtxKey{}, u))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) currentUser(r *http.Request) *auth.User {
	if u, ok := r.Context().Value(userCtxKey{}).(*auth.User); ok && u != nil {
		return u
	}
	return s.resolveUser(nil, r)
}

func (s *Server) resolveUser(w http.ResponseWriter, r *http.Request) *auth.User {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		if u, renewed, err := s.users.GetByTokenWithRenewal(r.Context(), c.Value); err == nil {
			if renewed && w != nil {
				s.setSessionCookie(w, r, c.Value, int((7 * 24 * time.Hour).Seconds()))
			}
			return u
		}
	}
	if u := s.proxyAuthUser(r); u != nil {
		return u
	}
	if login, password, ok := r.BasicAuth(); ok {
		if u := s.basicUser(r, login, password); u != nil {
			return u
		}
	}
	if s.desktop != nil {
		return s.desktop
	}
	return nil
}

// basicCache avoids recomputing Argon2id on every OPDS/sync request, using an
// expirable LRU with a per-user credential epoch so password resets or
// app-password revocations invalidate cached Basic credentials immediately.
type basicCache struct {
	mu      sync.Mutex
	entries *expirable.LRU[string, basicEntry]
	epochs  map[int64]uint64
}

type basicEntry struct {
	userID int64
	epoch  uint64
}

const basicCacheTTL = 10 * time.Minute

func newBasicCache() *basicCache {
	return &basicCache{
		entries: expirable.NewLRU[string, basicEntry](256, nil, basicCacheTTL),
		epochs:  map[int64]uint64{},
	}
}

func (c *basicCache) invalidateUser(userID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.epochs[userID]++
	c.mu.Unlock()
}

func (c *basicCache) epoch(userID int64) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epochs[userID]
}

func (s *Server) basicUser(r *http.Request, login, password string) *auth.User {
	ip := s.clientIP(r)
	if s.loginLimiter.blocked(ip) {
		return nil
	}
	sum := sha256.Sum256([]byte(login + "\x00" + password))
	key := hex.EncodeToString(sum[:])

	if s.basic != nil {
		if e, ok := s.basic.entries.Get(key); ok {
			if e.epoch == s.basic.epoch(e.userID) {
				if fresh, err := s.users.GetByID(r.Context(), e.userID); err == nil && !fresh.Disabled {
					return fresh
				}
			}
			s.basic.entries.Remove(key)
		}
	}

	u, err := s.users.VerifyBasic(r.Context(), login, password)
	if err != nil {
		s.loginLimiter.allow(ip) // count failed Basic attempts against loginLimiter
		return nil
	}

	if s.basic != nil {
		s.basic.entries.Add(key, basicEntry{userID: u.ID, epoch: s.basic.epoch(u.ID)})
	}
	return u
}

func (s *Server) protected(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.authRequired() && s.currentUser(r) == nil {
			if _, err := r.Cookie(sessionCookie); err != nil {
				w.Header().Set("WWW-Authenticate", `Basic realm="Polka", charset="UTF-8"`)
			}
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if !u.IsAdmin() {
			http.Error(w, "admin role required", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func userJSON(u *auth.User) map[string]any {
	return map[string]any{
		"id":          u.ID,
		"login":       u.Login,
		"displayName": u.DisplayName,
		"role":        u.Role,
		"disabled":    u.Disabled,
		"createdAt":   u.CreatedAt,
	}
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.requestIsSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// --- /auth/* ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OIDC.DisableLocalLogin {
		http.Error(w, "local password login is disabled", http.StatusForbidden)
		return
	}
	var req struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	ip := s.clientIP(r)
	if s.loginLimiter.blocked(ip) {
		http.Error(w, "too many login attempts, try again later", http.StatusTooManyRequests)
		return
	}
	token, u, err := s.users.Login(r.Context(), req.Login, req.Password)
	if errors.Is(err, auth.ErrInvalidCredentials) {
		s.loginLimiter.allow(ip) // count only failed logins
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		http.Error(w, "invalid login or password", http.StatusUnauthorized)
		return
	}
	if err != nil {
		s.apiError(w, err)
		return
	}
	s.setSessionCookie(w, r, token, int((7 * 24 * time.Hour).Seconds()))
	writeJSON(w, map[string]any{"user": userJSON(u)})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.users.Logout(r.Context(), c.Value)
	}
	s.setSessionCookie(w, r, "", -1)
	logoutURL := ""
	if s.cfg.ProxyAuth.Enabled && s.cfg.ProxyAuth.LogoutURL != "" {
		logoutURL = s.cfg.ProxyAuth.LogoutURL
	} else if s.cfg.OIDC.Enabled() {
		logoutURL = s.oidcEndSessionURL()
	}
	writeJSON(w, map[string]any{"ok": true, "logoutUrl": logoutURL})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	displayName := s.cfg.OIDC.DisplayName
	if displayName == "" {
		displayName = "SSO"
	}
	resp := map[string]any{
		"user":         nil,
		"authRequired": s.authRequired(),
		"desktop":      s.desktop != nil,
		"version":      s.cfg.Version,
		"authProviders": map[string]any{
			"localLogin": !s.cfg.OIDC.DisableLocalLogin,
			"oidc": map[string]any{
				"enabled":  s.cfg.OIDC.Enabled() && s.desktop == nil && !s.demoMode(),
				"name":     displayName,
				"loginUrl": "/auth/oidc/login",
			},
			"proxyAuth": map[string]any{
				"enabled":   s.cfg.ProxyAuth.Enabled && s.desktop == nil && !s.demoMode(),
				"logoutUrl": s.cfg.ProxyAuth.LogoutURL,
			},
		},
	}
	if u := s.currentUser(r); u != nil {
		resp["user"] = userJSON(u)
	}
	if s.sync != nil {
		resp["sync"] = map[string]any{
			"enabled": true,
			"online":  s.sync.Online(),
			"server":  s.sync.Server(),
		}
	}
	writeJSON(w, resp)
}

// --- /admin/users/* ---

func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	users, err := s.users.ListUsers(r.Context())
	if err != nil {
		s.apiError(w, err)
		return
	}
	list := make([]map[string]any, 0, len(users))
	for i := range users {
		list = append(list, userJSON(&users[i]))
	}
	writeJSON(w, map[string]any{"users": list})
}

type userPayload struct {
	Login       string  `json:"login"`
	Password    *string `json:"password"`
	DisplayName *string `json:"displayName"`
	Role        *string `json:"role"`
	Disabled    *bool   `json:"disabled"`
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	var req userPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	password, displayName, role := "", "", auth.RoleUser
	if req.Password != nil {
		password = *req.Password
	}
	if req.DisplayName != nil {
		displayName = *req.DisplayName
	}
	if req.Role != nil {
		role = *req.Role
	}
	u, err := s.users.CreateUser(r.Context(), req.Login, password, displayName, role)
	if err != nil {
		s.authAdminError(w, err)
		return
	}
	writeJSON(w, map[string]any{"user": userJSON(u)})
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var req userPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if err := s.users.UpdateUser(r.Context(), id, req.Password, req.DisplayName, req.Role, req.Disabled); err != nil {
		s.authAdminError(w, err)
		return
	}
	if (req.Password != nil && *req.Password != "") || (req.Disabled != nil && *req.Disabled) {
		s.basic.invalidateUser(id)
	}
	u, err := s.users.GetByID(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"user": userJSON(u)})
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.users.DeleteUser(r.Context(), id); err != nil {
		s.authAdminError(w, err)
		return
	}
	s.basic.invalidateUser(id)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) authAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrNotFound):
		http.Error(w, "user not found", http.StatusNotFound)
	case errors.Is(err, auth.ErrLoginTaken):
		http.Error(w, "login already exists", http.StatusConflict)
	case errors.Is(err, auth.ErrLastAdmin):
		http.Error(w, "cannot remove the last administrator", http.StatusConflict)
	case errors.Is(err, auth.ErrPasswordTooShort):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		s.apiError(w, err)
	}
}
