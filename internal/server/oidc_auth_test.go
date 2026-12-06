package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/vestigiumincaligne/polka/internal/auth"
	"github.com/vestigiumincaligne/polka/internal/config"
	"github.com/vestigiumincaligne/polka/internal/library"
	"github.com/vestigiumincaligne/polka/internal/store"
)

func newCustomTestServer(t *testing.T, cfg *config.Config) (*http.Server, *store.Store, *auth.Service) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	users, err := auth.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { users.Close() })
	if cfg.Auth == "" {
		cfg.Auth = config.AuthRequired
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	webFS := fstest.MapFS{"index.html": {Data: []byte("<html>ok</html>")}}
	srv := New(cfg, log, st, library.New(cfg.LibraryDir), users, nil, webFS)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	return srv, st, users
}

func TestOIDCLoginFlowAndGroups(t *testing.T) {
	// Stand up a real mock OIDC provider (discovery, JWKS, token, userinfo).
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubJWK := jose.JSONWebKey{Key: &privKey.PublicKey, KeyID: "k1", Algorithm: string(jose.RS256), Use: "sig"}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: privKey}, (&jose.SignerOptions{}).WithHeader("kid", "k1"))
	if err != nil {
		t.Fatal(err)
	}

	var idpURL string
	var capturedNonce string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 idpURL,
				"authorization_endpoint": idpURL + "/authorize",
				"token_endpoint":         idpURL + "/token",
				"userinfo_endpoint":      idpURL + "/userinfo",
				"jwks_uri":               idpURL + "/jwks",
				"end_session_endpoint":   idpURL + "/logout",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{pubJWK}})
		case "/token":
			_ = r.ParseForm()
			if r.FormValue("code_verifier") == "" {
				http.Error(w, "missing PKCE verifier", http.StatusBadRequest)
				return
			}
			now := time.Now()
			rawID, err := jwt.Signed(signer).Claims(map[string]any{
				"iss":                idpURL,
				"sub":                "oidc-sub-42",
				"aud":                "polka-client",
				"exp":                now.Add(time.Hour).Unix(),
				"iat":                now.Unix(),
				"nonce":              capturedNonce,
				"preferred_username": "alice",
				"name":               "Alice Reader",
				"email":              "alice@example.com",
				"groups":             []string{"readers", "polka-admins"},
			}).Serialize()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "acc-123",
				"token_type":   "Bearer",
				"id_token":     rawID,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()
	idpURL = idp.URL

	cfg := &config.Config{
		Auth: config.AuthRequired,
		OIDC: config.OIDCConfig{
			Issuer:            idpURL,
			ClientID:          "polka-client",
			ClientSecret:      "polka-secret",
			PublicURL:         "http://polka.test",
			DisplayName:       "Authelia",
			Scopes:            []string{"openid", "profile", "email", "groups"},
			GroupsClaim:       "groups",
			AdminGroups:       []string{"polka-admins"},
			DisableLocalLogin: true,
		},
	}
	srv, _, _ := newCustomTestServer(t, cfg)

	// 1. /auth/me exposes OIDC provider and localLogin=false.
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/me", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/auth/me = %d", rec.Code)
	}
	var me map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	providers := me["authProviders"].(map[string]any)
	if providers["localLogin"] != false {
		t.Fatalf("expected localLogin=false, got %v", providers["localLogin"])
	}

	// 2. Local password login is rejected with 403 when DisableLocalLogin is true.
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/login", strings.NewReader(`{"login":"admin","password":"secret"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled local login = %d, want 403", rec.Code)
	}

	// 3. Start OIDC login -> redirects to IdP with PKCE challenge, state, nonce, and encrypted state cookie.
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/oidc/login", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("/auth/oidc/login = %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := loc.Query().Get("state")
	capturedNonce = loc.Query().Get("nonce")
	if state == "" || capturedNonce == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing OIDC PKCE params: %s", loc.String())
	}
	var stateCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oidcStateCookie {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing oidc state cookie")
	}

	// 4. Complete OIDC callback -> sets polka_session cookie and provisions admin user.
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?code=auth-code-1&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(stateCookie)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, cbReq)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
	var sessCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie after OIDC callback")
	}

	// 5. Authenticated /auth/me shows Alice with admin role.
	meReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	meReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, meReq)
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	u := me["user"].(map[string]any)
	if u["login"] != "alice" || u["role"] != "admin" {
		t.Fatalf("OIDC user = %+v, want alice/admin", u)
	}

	// 6. Create & use an OPDS app password, then revoke and confirm immediate 401.
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/me/app-passwords", strings.NewReader(`{"label":"MoonReader"}`))
	createReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, createReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("create app password = %d: %s", rec.Code, rec.Body.String())
	}
	var apResp struct {
		Password struct {
			ID int64 `json:"id"`
		} `json:"password"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &apResp)
	if apResp.Secret == "" || apResp.Password.ID == 0 {
		t.Fatalf("invalid app password response: %s", rec.Body.String())
	}

	opdsReq := httptest.NewRequest(http.MethodGet, "/opds", nil)
	opdsReq.SetBasicAuth("alice", apResp.Secret)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, opdsReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("OPDS with app password = %d", rec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/me/app-passwords/1", nil)
	delReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, delReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete app password = %d", rec.Code)
	}

	// Immediate invalidation (basicCache epoch bumped).
	opdsReq2 := httptest.NewRequest(http.MethodGet, "/opds", nil)
	opdsReq2.SetBasicAuth("alice", apResp.Secret)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, opdsReq2)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked app password must return 401 immediately, got %d", rec.Code)
	}
}

func TestProxyAuthTrustedCIDRAndSpoofRejection(t *testing.T) {
	cfg := &config.Config{
		Auth:           config.AuthRequired,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		ProxyAuth: config.ProxyAuthConfig{
			Enabled:      true,
			UserHeader:   "Remote-User",
			NameHeader:   "Remote-Name",
			EmailHeader:  "Remote-Email",
			GroupsHeader: "Remote-Groups",
			AdminGroups:  []string{"admins"},
		},
	}
	srv, _, _ := newCustomTestServer(t, cfg)

	// Spoofed Remote-User from untrusted IP -> ignored (user == nil).
	spoof := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	spoof.RemoteAddr = "203.0.113.5:12345"
	spoof.Header.Set("Remote-User", "bob")
	spoof.Header.Set("Remote-Groups", "admins")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, spoof)
	var me map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me["user"] != nil {
		t.Fatalf("untrusted proxy header must be ignored, got %+v", me["user"])
	}

	// Same header from trusted CIDR -> authenticated as admin.
	trusted := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	trusted.RemoteAddr = "10.1.2.3:54321"
	trusted.Header.Set("Remote-User", "bob")
	trusted.Header.Set("Remote-Name", "Bob Proxy")
	trusted.Header.Set("Remote-Groups", "users, admins")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, trusted)
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	u := me["user"].(map[string]any)
	if u["login"] != "bob" || u["role"] != "admin" {
		t.Fatalf("trusted proxy user = %+v, want bob/admin", u)
	}
}

func TestSafeImageBlocksHTMLAndSVG(t *testing.T) {
	for _, payload := range [][]byte{
		[]byte("<html><script>alert(1)</script></html>"),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
	} {
		rec := httptest.NewRecorder()
		serveSafeImage(rec, httptest.NewRequest(http.MethodGet, "/img", nil), payload, "private, max-age=60")
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("active payload returned %d, want 415", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "html") || strings.Contains(ct, "svg") {
			t.Errorf("dangerous Content-Type served: %q", ct)
		}
	}

	// Valid PNG passes with ETag & private caching.
	png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 32))
	rec := httptest.NewRecorder()
	serveSafeImage(rec, httptest.NewRequest(http.MethodGet, "/img", nil), png, "private, max-age=60")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("ETag") == "" {
		t.Fatalf("valid PNG response: code=%d ct=%q etag=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("ETag"))
	}
	if !bytes.Equal(rec.Body.Bytes(), png) {
		t.Fatal("PNG body mismatch")
	}
}

func TestCrossOriginPOSTBlocked(t *testing.T) {
	cfg := &config.Config{Auth: config.AuthPublic, LibraryDir: filepath.Join(t.TempDir())}
	srv, _, _ := newCustomTestServer(t, cfg)
	req := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rec.Code)
	}
}
