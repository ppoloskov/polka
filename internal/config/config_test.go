package config

import (
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadDefaultsAndOverrides(t *testing.T) {
	// Defaults (with the data dir redirected so the test never touches $HOME).
	dir := t.TempDir()
	t.Setenv("POLKA_ADDR", "")
	t.Setenv("POLKA_LIBRARY_DIR", "")
	t.Setenv("POLKA_AUTH", "")
	t.Setenv("POLKA_DATA_DIR", filepath.Join(dir, "envdata"))
	cfg, rest, err := Load(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":12791" || cfg.Auth != AuthRequired || cfg.LibraryDir != "" || len(rest) != 0 {
		t.Errorf("defaults: %+v rest=%v", cfg, rest)
	}
	if cfg.DataDir != filepath.Join(dir, "envdata") {
		t.Errorf("env data dir: %q", cfg.DataDir)
	}
	st, err := os.Stat(cfg.DataDir)
	if err != nil || !st.IsDir() {
		t.Fatal("data dir must be created")
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("data dir perm = %o, want owner-only (0700)", perm)
	}
	if cfg.DBPath() != filepath.Join(cfg.DataDir, "polka.db") {
		t.Errorf("DBPath: %q", cfg.DBPath())
	}

	// Environment supplies values…
	t.Setenv("POLKA_ADDR", "127.0.0.1:1")
	t.Setenv("POLKA_LIBRARY_DIR", "/books")
	t.Setenv("POLKA_AUTH", "public")
	cfg, _, err = Load(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:1" || cfg.LibraryDir != "/books" || cfg.Auth != AuthPublic {
		t.Errorf("env: %+v", cfg)
	}
	// …and flags beat the environment; positional args come back.
	flagData := filepath.Join(dir, "flagdata")
	cfg, rest, err = Load([]string{"--addr", ":9", "--data-dir", flagData, "--library-dir=/lib", "--auth", "demo", "catalog.inpx"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":9" || cfg.DataDir != flagData || cfg.LibraryDir != "/lib" || cfg.Auth != AuthDemo {
		t.Errorf("flags: %+v", cfg)
	}
	if len(rest) != 1 || rest[0] != "catalog.inpx" {
		t.Errorf("positional: %v", rest)
	}
}

func TestLoadExtraFlagsAndErrors(t *testing.T) {
	t.Setenv("POLKA_DATA_DIR", t.TempDir())
	var replace bool
	var inpx string
	_, rest, err := Load([]string{"--replace", "--inpx", "x.inpx", "pos"}, func(fs *flag.FlagSet) {
		fs.BoolVar(&replace, "replace", false, "")
		fs.StringVar(&inpx, "inpx", "", "")
	})
	if err != nil || !replace || inpx != "x.inpx" || len(rest) != 1 {
		t.Errorf("extra flags: %v %v %q %v", err, replace, inpx, rest)
	}
	if _, _, err := Load([]string{"--no-such-flag"}, nil); err == nil {
		t.Error("unknown flag must be an error")
	}
	// A data dir that cannot be created is reported with a hint.
	blocker := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocker, []byte("x"), 0o644)
	_, _, err = Load([]string{"--data-dir", filepath.Join(blocker, "sub")}, nil)
	if err == nil || !strings.Contains(err.Error(), "POLKA_DATA_DIR") {
		t.Errorf("unwritable data dir: %v", err)
	}
}

func TestAuthModeValidation(t *testing.T) {
	t.Setenv("POLKA_DATA_DIR", t.TempDir())

	// Empty flag normalizes to "required".
	cfg, _, err := Load([]string{"--auth", ""}, nil)
	if err != nil {
		t.Fatalf("empty auth: %v", err)
	}
	if cfg.Auth != AuthRequired {
		t.Errorf("empty auth normalized to %q, want %q", cfg.Auth, AuthRequired)
	}

	for _, valid := range []string{AuthRequired, AuthPublic, AuthDemo} {
		cfg, _, err := Load([]string{"--auth", valid}, nil)
		if err != nil {
			t.Errorf("valid auth %q failed: %v", valid, err)
		} else if cfg.Auth != valid {
			t.Errorf("got auth %q, want %q", cfg.Auth, valid)
		}
	}

	for _, invalid := range []string{"users", "desktop", "Required", "PUBLIC", "invalid"} {
		if _, _, err := Load([]string{"--auth", invalid}, nil); err == nil {
			t.Errorf("invalid auth %q must fail", invalid)
		}
	}
}

func TestTrustedProxiesAndMatching(t *testing.T) {
	t.Setenv("POLKA_DATA_DIR", t.TempDir())

	cfg, _, err := Load([]string{"--trusted-proxies", "10.0.0.0/8, 127.0.0.1, ::1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.1/32"),
		netip.MustParsePrefix("::1/128"),
	}
	if !reflect.DeepEqual(cfg.TrustedProxies, want) {
		t.Fatalf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
	}

	for _, addr := range []string{
		"127.0.0.1:54321",
		"127.0.0.1",
		"10.12.34.56:8080",
		"[::1]:443",
		"::1",
		"[::ffff:127.0.0.1]:9000",
	} {
		if !cfg.IsTrustedProxy(addr) {
			t.Errorf("IsTrustedProxy(%q) = false, want true", addr)
		}
	}
	for _, addr := range []string{
		"",
		"192.168.1.1:8080",
		"127.0.0.2:80",
		"[::2]:443",
		"not-an-ip",
	} {
		if cfg.IsTrustedProxy(addr) {
			t.Errorf("IsTrustedProxy(%q) = true, want false", addr)
		}
	}

	if _, _, err := Load([]string{"--trusted-proxies", "10.0.0.0/8,bad-ip"}, nil); err == nil {
		t.Error("invalid trusted proxy entry must fail")
	}
	if _, _, err := Load([]string{"--trusted-proxies", "10.0.0.0/99"}, nil); err == nil {
		t.Error("invalid trusted proxy CIDR must fail")
	}
}

func TestProxyAuthConfig(t *testing.T) {
	t.Setenv("POLKA_DATA_DIR", t.TempDir())

	// Fail closed without trusted proxies.
	_, _, err := Load([]string{"--proxy-auth"}, nil)
	if err == nil || !strings.Contains(err.Error(), "POLKA_TRUSTED_PROXIES") {
		t.Fatalf("proxy-auth without trusted proxies: %v", err)
	}

	t.Setenv("POLKA_PROXY_AUTH", "true")
	t.Setenv("POLKA_TRUSTED_PROXIES", "127.0.0.1")
	cfg, _, err := Load(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ProxyAuth.Enabled {
		t.Error("ProxyAuth.Enabled = false")
	}
	if cfg.ProxyAuth.UserHeader != "Remote-User" ||
		cfg.ProxyAuth.NameHeader != "Remote-Name" ||
		cfg.ProxyAuth.EmailHeader != "Remote-Email" ||
		cfg.ProxyAuth.GroupsHeader != "Remote-Groups" {
		t.Errorf("unexpected default proxy headers: %+v", cfg.ProxyAuth)
	}

	t.Setenv("POLKA_PROXY_AUTH_USER_HEADER", "X-Auth-User")
	t.Setenv("POLKA_PROXY_AUTH_NAME_HEADER", "X-Auth-Name")
	t.Setenv("POLKA_PROXY_AUTH_EMAIL_HEADER", "X-Auth-Email")
	t.Setenv("POLKA_PROXY_AUTH_GROUPS_HEADER", "X-Auth-Groups")
	t.Setenv("POLKA_PROXY_AUTH_ADMIN_GROUPS", "admins, ops")
	t.Setenv("POLKA_PROXY_AUTH_AUTO_LINK_LOGIN", "true")
	t.Setenv("POLKA_PROXY_AUTH_LOGOUT_URL", "https://sso.example/logout")
	cfg, _, err = Load(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProxyAuth.UserHeader != "X-Auth-User" ||
		cfg.ProxyAuth.NameHeader != "X-Auth-Name" ||
		cfg.ProxyAuth.EmailHeader != "X-Auth-Email" ||
		cfg.ProxyAuth.GroupsHeader != "X-Auth-Groups" ||
		!reflect.DeepEqual(cfg.ProxyAuth.AdminGroups, []string{"admins", "ops"}) ||
		!cfg.ProxyAuth.AutoLinkLogin ||
		cfg.ProxyAuth.LogoutURL != "https://sso.example/logout" {
		t.Errorf("proxy env overrides: %+v", cfg.ProxyAuth)
	}
}

func TestOIDCConfigAndDisableLocalLogin(t *testing.T) {
	t.Setenv("POLKA_DATA_DIR", t.TempDir())

	// DisableLocalLogin requires OIDC or ProxyAuth.
	if _, _, err := Load([]string{"--oidc-disable-local-login"}, nil); err == nil {
		t.Error("disable-local-login without OIDC or proxy-auth must fail")
	}

	// Invalid issuer / missing client ID / invalid public URL.
	for _, args := range [][]string{
		{"--oidc-issuer", "ftp://idp.example", "--oidc-client-id", "polka"},
		{"--oidc-issuer", "not-a-url", "--oidc-client-id", "polka"},
		{"--oidc-issuer", "https://idp.example"},
		{"--oidc-issuer", "https://idp.example", "--oidc-client-id", "polka", "--oidc-public-url", "ftp://bad"},
	} {
		if _, _, err := Load(args, nil); err == nil {
			t.Errorf("Load(%v) should have failed", args)
		}
	}

	// Valid OIDC config with defaults and PublicURL trailing slash trimmed.
	cfg, _, err := Load([]string{
		"--oidc-issuer", "https://idp.example/realms/main",
		"--oidc-client-id", "polka-web",
		"--oidc-client-secret", "secret-val",
		"--oidc-public-url", "https://books.example/",
		"--oidc-disable-local-login",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.OIDC.Enabled() {
		t.Error("OIDC.Enabled() = false")
	}
	if cfg.OIDC.PublicURL != "https://books.example" {
		t.Errorf("PublicURL = %q", cfg.OIDC.PublicURL)
	}
	if cfg.OIDC.DisplayName != "SSO" {
		t.Errorf("DisplayName = %q, want SSO", cfg.OIDC.DisplayName)
	}
	if !reflect.DeepEqual(cfg.OIDC.Scopes, []string{"openid", "profile", "email", "groups"}) {
		t.Errorf("Scopes = %v", cfg.OIDC.Scopes)
	}
	if cfg.OIDC.GroupsClaim != "groups" {
		t.Errorf("GroupsClaim = %q", cfg.OIDC.GroupsClaim)
	}
	if !cfg.OIDC.DisableLocalLogin {
		t.Error("DisableLocalLogin = false")
	}

	// Env overrides for OIDC + DisableLocalLogin allowed with ProxyAuth alone.
	t.Setenv("POLKA_OIDC_ISSUER", "https://idp.example")
	t.Setenv("POLKA_OIDC_CLIENT_ID", "cid")
	t.Setenv("POLKA_OIDC_DISPLAY_NAME", "Authentik")
	t.Setenv("POLKA_OIDC_SCOPES", "openid, email")
	t.Setenv("POLKA_OIDC_GROUPS_CLAIM", "roles")
	t.Setenv("POLKA_OIDC_ADMIN_GROUPS", "library-admins, wheel")
	t.Setenv("POLKA_OIDC_AUTO_LINK_LOGIN", "1")
	t.Setenv("POLKA_OIDC_END_SESSION_URL", "https://idp.example/logout")
	cfg, _, err = Load(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OIDC.DisplayName != "Authentik" ||
		!reflect.DeepEqual(cfg.OIDC.Scopes, []string{"openid", "email"}) ||
		cfg.OIDC.GroupsClaim != "roles" ||
		!reflect.DeepEqual(cfg.OIDC.AdminGroups, []string{"library-admins", "wheel"}) ||
		!cfg.OIDC.AutoLinkLogin ||
		cfg.OIDC.EndSessionURL != "https://idp.example/logout" {
		t.Errorf("OIDC env overrides: %+v", cfg.OIDC)
	}
}
