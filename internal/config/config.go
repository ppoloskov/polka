// Package config holds the server configuration, collected from
// command-line flags with environment-variable fallbacks (POLKA_*).
package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	AuthRequired = "required"
	AuthPublic   = "public"
	AuthDemo     = "demo"
	AuthDesktop  = "desktop"
)

type OIDCConfig struct {
	Issuer            string
	ClientID          string
	ClientSecret      string
	PublicURL         string
	DisplayName       string
	Scopes            []string
	GroupsClaim       string
	AdminGroups       []string
	DisableLocalLogin bool
	AutoLinkLogin     bool
	EndSessionURL     string
}

func (c OIDCConfig) Enabled() bool { return c.Issuer != "" }

type ProxyAuthConfig struct {
	Enabled       bool
	UserHeader    string
	NameHeader    string
	EmailHeader   string
	GroupsHeader  string
	AdminGroups   []string
	AutoLinkLogin bool
	LogoutURL     string
}

type Config struct {
	// Addr is the HTTP listen address, e.g. ":12791" or "127.0.0.1:8080".
	Addr string
	// DataDir holds the SQLite database and caches.
	DataDir string
	// LibraryDir is the root directory with book files and archives.
	LibraryDir string
	// Auth: "required" — catalog only after login, "public" — open,
	// "demo" — public showcase with ephemeral guest sessions.
	Auth string
	// TrustedProxies lists proxy IPs or CIDRs allowed to supply forwarded client
	// IPs and reverse-proxy authentication headers.
	TrustedProxies []netip.Prefix
	// OIDC configures optional OpenID Connect authentication.
	OIDC OIDCConfig
	// ProxyAuth configures optional trusted reverse-proxy authentication.
	ProxyAuth ProxyAuthConfig
	// Version is the build version (set by the binary at startup).
	Version string
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s=%q: %w", key, v, err)
	}
	return b, nil
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	items := splitCSV(raw)
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(items))
	for _, item := range items {
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q: %w", item, err)
			}
			out = append(out, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy IP %q: %w", item, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

func validateHTTPURL(raw, field string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid %s %q: must be an http or https URL with host", field, raw)
	}
	return u, nil
}

// IsTrustedProxy reports whether remoteAddr belongs to one of TrustedProxies.
func (c *Config) IsTrustedProxy(remoteAddr string) bool {
	if len(c.TrustedProxies) == 0 || remoteAddr == "" {
		return false
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range c.TrustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Load parses configuration from args (without the program name).
// extra, if provided, registers additional subcommand flags.
// Returns the config and the positional arguments.
func Load(args []string, extra func(*flag.FlagSet)) (*Config, []string, error) {
	defaultData := ".polka"
	if home, err := os.UserHomeDir(); err == nil {
		defaultData = filepath.Join(home, ".polka")
	}

	oidcDisableLocal, err := envBool("POLKA_OIDC_DISABLE_LOCAL_LOGIN", false)
	if err != nil {
		return nil, nil, err
	}
	oidcAutoLink, err := envBool("POLKA_OIDC_AUTO_LINK_LOGIN", false)
	if err != nil {
		return nil, nil, err
	}
	proxyEnabled, err := envBool("POLKA_PROXY_AUTH", false)
	if err != nil {
		return nil, nil, err
	}
	proxyAutoLink, err := envBool("POLKA_PROXY_AUTH_AUTO_LINK_LOGIN", false)
	if err != nil {
		return nil, nil, err
	}

	var trustedProxiesRaw, oidcScopesRaw, oidcAdminGroupsRaw, proxyAdminGroupsRaw string

	cfg := &Config{}
	fs := flag.NewFlagSet("polka", flag.ContinueOnError)
	fs.StringVar(&cfg.Addr, "addr", env("POLKA_ADDR", ":12791"), "HTTP listen address")
	fs.StringVar(&cfg.DataDir, "data-dir", env("POLKA_DATA_DIR", defaultData), "directory for database and caches")
	fs.StringVar(&cfg.LibraryDir, "library-dir", env("POLKA_LIBRARY_DIR", ""), "root directory of the book library")
	fs.StringVar(&cfg.Auth, "auth", env("POLKA_AUTH", AuthRequired), `access mode: "required", "public" or "demo"`)
	fs.StringVar(&trustedProxiesRaw, "trusted-proxies", env("POLKA_TRUSTED_PROXIES", ""), "comma-separated trusted reverse proxy IPs or CIDRs")

	fs.StringVar(&cfg.OIDC.Issuer, "oidc-issuer", env("POLKA_OIDC_ISSUER", ""), "OIDC issuer URL")
	fs.StringVar(&cfg.OIDC.ClientID, "oidc-client-id", env("POLKA_OIDC_CLIENT_ID", ""), "OIDC client ID")
	fs.StringVar(&cfg.OIDC.ClientSecret, "oidc-client-secret", env("POLKA_OIDC_CLIENT_SECRET", ""), "OIDC client secret")
	fs.StringVar(&cfg.OIDC.PublicURL, "oidc-public-url", env("POLKA_OIDC_PUBLIC_URL", ""), "public base URL for OIDC callbacks")
	fs.StringVar(&cfg.OIDC.DisplayName, "oidc-display-name", env("POLKA_OIDC_DISPLAY_NAME", "SSO"), "OIDC login button label")
	fs.StringVar(&oidcScopesRaw, "oidc-scopes", env("POLKA_OIDC_SCOPES", ""), "comma-separated OIDC scopes")
	fs.StringVar(&cfg.OIDC.GroupsClaim, "oidc-groups-claim", env("POLKA_OIDC_GROUPS_CLAIM", "groups"), "OIDC claim containing user groups")
	fs.StringVar(&oidcAdminGroupsRaw, "oidc-admin-groups", env("POLKA_OIDC_ADMIN_GROUPS", ""), "comma-separated OIDC groups granted admin role")
	fs.BoolVar(&cfg.OIDC.DisableLocalLogin, "oidc-disable-local-login", oidcDisableLocal, "disable local password login when SSO is configured")
	fs.BoolVar(&cfg.OIDC.AutoLinkLogin, "oidc-auto-link-login", oidcAutoLink, "automatically link external logins to matching local accounts")
	fs.StringVar(&cfg.OIDC.EndSessionURL, "oidc-end-session-url", env("POLKA_OIDC_END_SESSION_URL", ""), "override OIDC end-session URL")

	fs.BoolVar(&cfg.ProxyAuth.Enabled, "proxy-auth", proxyEnabled, "enable trusted reverse-proxy authentication")
	fs.StringVar(&cfg.ProxyAuth.UserHeader, "proxy-auth-user-header", env("POLKA_PROXY_AUTH_USER_HEADER", "Remote-User"), "header carrying authenticated username")
	fs.StringVar(&cfg.ProxyAuth.NameHeader, "proxy-auth-name-header", env("POLKA_PROXY_AUTH_NAME_HEADER", "Remote-Name"), "header carrying user display name")
	fs.StringVar(&cfg.ProxyAuth.EmailHeader, "proxy-auth-email-header", env("POLKA_PROXY_AUTH_EMAIL_HEADER", "Remote-Email"), "header carrying user email")
	fs.StringVar(&cfg.ProxyAuth.GroupsHeader, "proxy-auth-groups-header", env("POLKA_PROXY_AUTH_GROUPS_HEADER", "Remote-Groups"), "header carrying user groups")
	fs.StringVar(&proxyAdminGroupsRaw, "proxy-auth-admin-groups", env("POLKA_PROXY_AUTH_ADMIN_GROUPS", ""), "comma-separated proxy groups granted admin role")
	fs.BoolVar(&cfg.ProxyAuth.AutoLinkLogin, "proxy-auth-auto-link-login", proxyAutoLink, "automatically link proxy logins to matching local accounts")
	fs.StringVar(&cfg.ProxyAuth.LogoutURL, "proxy-auth-logout-url", env("POLKA_PROXY_AUTH_LOGOUT_URL", ""), "redirect URL after proxy-auth logout")

	if extra != nil {
		extra(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, nil, err
	}

	if cfg.Auth == "" {
		cfg.Auth = AuthRequired
	}
	switch cfg.Auth {
	case AuthRequired, AuthPublic, AuthDemo:
	default:
		return nil, nil, fmt.Errorf("invalid --auth %q: must be %q, %q, or %q", cfg.Auth, AuthRequired, AuthPublic, AuthDemo)
	}

	cfg.TrustedProxies, err = parseTrustedProxies(trustedProxiesRaw)
	if err != nil {
		return nil, nil, err
	}

	cfg.ProxyAuth.UserHeader = strings.TrimSpace(cfg.ProxyAuth.UserHeader)
	if cfg.ProxyAuth.UserHeader == "" {
		cfg.ProxyAuth.UserHeader = "Remote-User"
	}
	cfg.ProxyAuth.NameHeader = strings.TrimSpace(cfg.ProxyAuth.NameHeader)
	if cfg.ProxyAuth.NameHeader == "" {
		cfg.ProxyAuth.NameHeader = "Remote-Name"
	}
	cfg.ProxyAuth.EmailHeader = strings.TrimSpace(cfg.ProxyAuth.EmailHeader)
	if cfg.ProxyAuth.EmailHeader == "" {
		cfg.ProxyAuth.EmailHeader = "Remote-Email"
	}
	cfg.ProxyAuth.GroupsHeader = strings.TrimSpace(cfg.ProxyAuth.GroupsHeader)
	if cfg.ProxyAuth.GroupsHeader == "" {
		cfg.ProxyAuth.GroupsHeader = "Remote-Groups"
	}
	cfg.ProxyAuth.AdminGroups = splitCSV(proxyAdminGroupsRaw)
	cfg.ProxyAuth.LogoutURL = strings.TrimSpace(cfg.ProxyAuth.LogoutURL)
	if cfg.ProxyAuth.Enabled && len(cfg.TrustedProxies) == 0 {
		return nil, nil, errors.New("proxy-auth requires --trusted-proxies / POLKA_TRUSTED_PROXIES")
	}

	cfg.OIDC.Issuer = strings.TrimSpace(cfg.OIDC.Issuer)
	cfg.OIDC.ClientID = strings.TrimSpace(cfg.OIDC.ClientID)
	cfg.OIDC.PublicURL = strings.TrimRight(strings.TrimSpace(cfg.OIDC.PublicURL), "/")
	cfg.OIDC.DisplayName = strings.TrimSpace(cfg.OIDC.DisplayName)
	if cfg.OIDC.DisplayName == "" {
		cfg.OIDC.DisplayName = "SSO"
	}
	cfg.OIDC.Scopes = splitCSV(oidcScopesRaw)
	if len(cfg.OIDC.Scopes) == 0 {
		cfg.OIDC.Scopes = []string{"openid", "profile", "email", "groups"}
	}
	cfg.OIDC.GroupsClaim = strings.TrimSpace(cfg.OIDC.GroupsClaim)
	if cfg.OIDC.GroupsClaim == "" {
		cfg.OIDC.GroupsClaim = "groups"
	}
	cfg.OIDC.AdminGroups = splitCSV(oidcAdminGroupsRaw)
	cfg.OIDC.EndSessionURL = strings.TrimSpace(cfg.OIDC.EndSessionURL)

	if cfg.OIDC.Enabled() {
		if _, err := validateHTTPURL(cfg.OIDC.Issuer, "oidc-issuer"); err != nil {
			return nil, nil, err
		}
		if cfg.OIDC.ClientID == "" {
			return nil, nil, errors.New("oidc-client-id is required when --oidc-issuer is set")
		}
		if cfg.OIDC.PublicURL != "" {
			if _, err := validateHTTPURL(cfg.OIDC.PublicURL, "oidc-public-url"); err != nil {
				return nil, nil, err
			}
		}
	}

	if cfg.OIDC.DisableLocalLogin && !cfg.OIDC.Enabled() && !cfg.ProxyAuth.Enabled {
		return nil, nil, errors.New("oidc-disable-local-login requires OIDC or proxy-auth to be enabled")
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("create data dir %q: %w (set --data-dir or POLKA_DATA_DIR to a writable path)", cfg.DataDir, err)
	}
	return cfg, fs.Args(), nil
}

// DBPath returns the path to the collection database file.
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir, "polka.db")
}
