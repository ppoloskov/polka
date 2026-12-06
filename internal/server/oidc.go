package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/vestigiumincaligne/polka/internal/auth"
	"golang.org/x/oauth2"
)

const (
	oidcStateCookie = "polka_oidc_state"
	oidcStateTTL    = 10 * time.Minute
)

// oidcHandler implements standard OpenID Connect Authorization Code + PKCE
// login compatible with Dex, Authelia, Authentik, Keycloak, Pocket ID, etc.
type oidcHandler struct {
	mu            sync.Mutex
	provider      *oidc.Provider
	verifier      *oidc.IDTokenVerifier
	endSessionURL string
	httpClient    *http.Client
}

type oidcStatePayload struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Exp      int64  `json:"e"`
}

func (s *Server) registerOIDCRoutes(mux *http.ServeMux) {
	if !s.cfg.OIDC.Enabled() || s.desktop != nil || s.demoMode() {
		return
	}
	s.oidc = &oidcHandler{
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
	mux.HandleFunc("GET /auth/oidc/login", s.handleOIDCLogin)
	mux.HandleFunc("GET /auth/oidc/callback", s.handleOIDCCallback)
}

func (s *Server) oidcClient(ctx context.Context, r *http.Request) (*oidc.Provider, *oidc.IDTokenVerifier, *oauth2.Config, error) {
	h := s.oidc
	h.mu.Lock()
	prov, ver := h.provider, h.verifier
	h.mu.Unlock()

	if prov == nil {
		dctx := oidc.ClientContext(ctx, h.httpClient)
		var err error
		prov, err = oidc.NewProvider(dctx, s.cfg.OIDC.Issuer)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("oidc discovery: %w", err)
		}
		ver = prov.Verifier(&oidc.Config{ClientID: s.cfg.OIDC.ClientID})
		var meta struct {
			EndSessionEndpoint string `json:"end_session_endpoint"`
		}
		_ = prov.Claims(&meta)
		h.mu.Lock()
		h.provider = prov
		h.verifier = ver
		if s.cfg.OIDC.EndSessionURL != "" {
			h.endSessionURL = s.cfg.OIDC.EndSessionURL
		} else {
			h.endSessionURL = meta.EndSessionEndpoint
		}
		h.mu.Unlock()
	}

	oauthCfg := &oauth2.Config{
		ClientID:     s.cfg.OIDC.ClientID,
		ClientSecret: s.cfg.OIDC.ClientSecret,
		Endpoint:     prov.Endpoint(),
		RedirectURL:  s.oidcRedirectURL(r),
		Scopes:       s.cfg.OIDC.Scopes,
	}
	return prov, ver, oauthCfg, nil
}

func (s *Server) oidcRedirectURL(r *http.Request) string {
	if s.cfg.OIDC.PublicURL != "" {
		return strings.TrimRight(s.cfg.OIDC.PublicURL, "/") + "/auth/oidc/callback"
	}
	scheme := "http"
	if s.requestIsSecure(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/auth/oidc/callback"
}

func (s *Server) oidcEndSessionURL() string {
	if s.oidc == nil {
		return ""
	}
	s.oidc.mu.Lock()
	defer s.oidc.mu.Unlock()
	if s.oidc.endSessionURL != "" {
		return s.oidc.endSessionURL
	}
	return s.cfg.OIDC.EndSessionURL
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func oidcErrorRedirect(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?authError="+url.QueryEscape(code), http.StatusFound)
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	_, _, oauthCfg, err := s.oidcClient(r.Context(), r)
	if err != nil {
		s.log.Error("oidc login init", "error", err)
		oidcErrorRedirect(w, r, "oidc_unavailable")
		return
	}
	state, err1 := randomHex(24)
	nonce, err2 := randomHex(24)
	if err1 != nil || err2 != nil {
		oidcErrorRedirect(w, r, "oidc_error")
		return
	}
	verifier := oauth2.GenerateVerifier()
	raw, _ := json.Marshal(oidcStatePayload{
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		Exp:      time.Now().Add(oidcStateTTL).Unix(),
	})
	sealed, err := s.sealBytes(raw)
	if err != nil {
		oidcErrorRedirect(w, r, "oidc_error")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookie,
		Value:    sealed,
		Path:     "/auth/oidc",
		MaxAge:   int(oidcStateTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.requestIsSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
	authURL := oauthCfg.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oidc.Nonce(nonce),
	)
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	// Always clear the one-time state cookie.
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookie,
		Value:    "",
		Path:     "/auth/oidc",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.requestIsSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		s.log.Warn("oidc callback error", "error", errParam)
		oidcErrorRedirect(w, r, "oidc_denied")
		return
	}
	c, err := r.Cookie(oidcStateCookie)
	if err != nil {
		oidcErrorRedirect(w, r, "oidc_state")
		return
	}
	plain, err := s.openBytes(c.Value)
	if err != nil {
		oidcErrorRedirect(w, r, "oidc_state")
		return
	}
	var st oidcStatePayload
	if err := json.Unmarshal(plain, &st); err != nil || time.Now().Unix() > st.Exp ||
		st.State == "" || r.URL.Query().Get("state") != st.State {
		oidcErrorRedirect(w, r, "oidc_state")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		oidcErrorRedirect(w, r, "oidc_code")
		return
	}

	prov, verifier, oauthCfg, err := s.oidcClient(r.Context(), r)
	if err != nil {
		s.log.Error("oidc callback init", "error", err)
		oidcErrorRedirect(w, r, "oidc_unavailable")
		return
	}
	octx := oidc.ClientContext(r.Context(), s.oidc.httpClient)
	tok, err := oauthCfg.Exchange(octx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		s.log.Warn("oidc token exchange", "error", err)
		oidcErrorRedirect(w, r, "oidc_exchange")
		return
	}
	rawIDToken, ok := tok.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		oidcErrorRedirect(w, r, "oidc_token")
		return
	}
	idToken, err := verifier.Verify(octx, rawIDToken)
	if err != nil || idToken.Nonce != st.Nonce {
		s.log.Warn("oidc id_token verify", "error", err)
		oidcErrorRedirect(w, r, "oidc_token")
		return
	}

	claims := map[string]any{}
	if err := idToken.Claims(&claims); err != nil {
		oidcErrorRedirect(w, r, "oidc_claims")
		return
	}
	groupsClaim := s.cfg.OIDC.GroupsClaim
	if groupsClaim == "" {
		groupsClaim = "groups"
	}
	// Fallback to /userinfo if preferred_username/name or groups are absent from ID token.
	needUserInfo := stringClaim(claims, "preferred_username") == "" && stringClaim(claims, "email") == ""
	if len(s.cfg.OIDC.AdminGroups) > 0 && len(stringSliceClaim(claims, groupsClaim)) == 0 {
		needUserInfo = true
	}
	if needUserInfo {
		if ui, err := prov.UserInfo(octx, oauth2.StaticTokenSource(tok)); err == nil {
			uiClaims := map[string]any{}
			if ui.Claims(&uiClaims) == nil {
				for k, v := range uiClaims {
					if _, exists := claims[k]; !exists {
						claims[k] = v
					}
				}
			}
		}
	}

	u, err := s.users.UpsertExternalUser(r.Context(), auth.ExternalIdentity{
		Provider:      idToken.Issuer,
		Subject:       idToken.Subject,
		Login:         stringClaim(claims, "preferred_username"),
		DisplayName:   stringClaim(claims, "name"),
		Email:         stringClaim(claims, "email"),
		Groups:        stringSliceClaim(claims, groupsClaim),
		AdminGroups:   s.cfg.OIDC.AdminGroups,
		AutoLinkLogin: s.cfg.OIDC.AutoLinkLogin,
	})
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			oidcErrorRedirect(w, r, "account_disabled")
			return
		}
		s.log.Error("oidc upsert user", "error", err)
		oidcErrorRedirect(w, r, "oidc_user")
		return
	}

	sessionToken, err := s.users.CreateSessionForUser(r.Context(), u.ID)
	if err != nil {
		s.log.Error("oidc create session", "error", err)
		oidcErrorRedirect(w, r, "oidc_session")
		return
	}
	s.setSessionCookie(w, r, sessionToken, int((7 * 24 * time.Hour).Seconds()))
	http.Redirect(w, r, "/", http.StatusFound)
}

func stringClaim(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func stringSliceClaim(m map[string]any, key string) []string {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return v
	case string:
		var out []string
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}
