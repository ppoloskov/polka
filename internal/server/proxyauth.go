package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/vestigiumincaligne/polka/internal/auth"
)

// proxyAuthCache avoids writing SQLite on every request when a trusted reverse
// proxy (e.g. Authelia ForwardAuth) asserts Remote-User/Remote-Groups headers.
type proxyAuthCache struct {
	entries *expirable.LRU[string, *auth.User]
}

func newProxyAuthCache() *proxyAuthCache {
	return &proxyAuthCache{
		entries: expirable.NewLRU[string, *auth.User](512, nil, 60*time.Second),
	}
}

// proxyAuthUser authenticates a request from trusted reverse-proxy headers.
// Strictly gated on cfg.ProxyAuth.Enabled && cfg.IsTrustedProxy(r.RemoteAddr).
func (s *Server) proxyAuthUser(r *http.Request) *auth.User {
	if !s.cfg.ProxyAuth.Enabled || s.desktop != nil || s.demoMode() {
		return nil
	}
	if !s.cfg.IsTrustedProxy(r.RemoteAddr) {
		return nil
	}
	remoteUser := strings.TrimSpace(r.Header.Get(s.cfg.ProxyAuth.UserHeader))
	if remoteUser == "" {
		return nil
	}
	remoteName := strings.TrimSpace(r.Header.Get(s.cfg.ProxyAuth.NameHeader))
	remoteEmail := strings.TrimSpace(r.Header.Get(s.cfg.ProxyAuth.EmailHeader))
	remoteGroups := strings.TrimSpace(r.Header.Get(s.cfg.ProxyAuth.GroupsHeader))

	sum := sha256.Sum256([]byte(remoteUser + "\x00" + remoteName + "\x00" + remoteEmail + "\x00" + remoteGroups))
	key := hex.EncodeToString(sum[:])

	if s.proxyAuth != nil {
		if cached, ok := s.proxyAuth.entries.Get(key); ok {
			if fresh, err := s.users.GetByID(r.Context(), cached.ID); err == nil && !fresh.Disabled {
				return fresh
			}
			s.proxyAuth.entries.Remove(key)
			return nil
		}
	}

	var groups []string
	if remoteGroups != "" {
		for _, g := range strings.Split(remoteGroups, ",") {
			if g = strings.TrimSpace(g); g != "" {
				groups = append(groups, g)
			}
		}
	}

	u, err := s.users.UpsertExternalUser(r.Context(), auth.ExternalIdentity{
		Provider:      "proxy",
		Subject:       remoteUser,
		Login:         remoteUser,
		DisplayName:   remoteName,
		Email:         remoteEmail,
		Groups:        groups,
		AdminGroups:   s.cfg.ProxyAuth.AdminGroups,
		AutoLinkLogin: s.cfg.ProxyAuth.AutoLinkLogin,
	})
	if err != nil {
		s.log.Warn("proxy auth upsert", "user", remoteUser, "error", err)
		return nil
	}
	if s.proxyAuth != nil {
		s.proxyAuth.entries.Add(key, u)
	}
	return u
}
