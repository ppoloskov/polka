package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/vestigiumincaligne/polka/internal/config"
)

const rateLimiterMaxKeys = 10_000

// rateLimiter is a bounded, auto-expiring per-key fixed-window limiter.
type rateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   *expirable.LRU[string, *rlEntry]
}

type rlEntry struct {
	count int
	reset time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		limit:  limit,
		window: window,
		hits:   expirable.NewLRU[string, *rlEntry](rateLimiterMaxKeys, nil, window),
	}
}

func (rl *rateLimiter) allow(key string) bool {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	e, ok := rl.hits.Get(key)
	if !ok || now.After(e.reset) {
		rl.hits.Add(key, &rlEntry{count: 1, reset: now.Add(rl.window)})
		return true
	}
	if e.count >= rl.limit {
		return false
	}
	e.count++
	return true
}

func (rl *rateLimiter) blocked(key string) bool {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	e, ok := rl.hits.Get(key)
	return ok && !now.After(e.reset) && e.count >= rl.limit
}

// clientIP extracts the real client IP, honoring X-Forwarded-For ONLY when
// r.RemoteAddr is inside cfg.TrustedProxies.
func (s *Server) clientIP(r *http.Request) string {
	return clientIPWithConfig(r, s.cfg)
}

func clientIPWithConfig(r *http.Request, cfg *config.Config) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if cfg != nil && cfg.IsTrustedProxy(r.RemoteAddr) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				if addr, err := netip.ParseAddr(cand); err == nil {
					if !cfg.IsTrustedProxy(addr.String()) {
						return addr.String()
					}
				}
			}
			if first := strings.TrimSpace(parts[0]); first != "" {
				if addr, err := netip.ParseAddr(first); err == nil {
					return addr.String()
				}
			}
		}
	}
	return host
}

func (s *Server) requestIsSecure(r *http.Request) bool {
	return requestIsSecureWithConfig(r, s.cfg)
}

func requestIsSecureWithConfig(r *http.Request, cfg *config.Config) bool {
	if r.TLS != nil {
		return true
	}
	if cfg != nil && cfg.IsTrustedProxy(r.RemoteAddr) {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
	return false
}

// securityHeaders adds defensive response headers to every request.
func securityHeaders(cfg *config.Config, next http.Handler) http.Handler {
	const csp = "default-src 'self'; " +
		"script-src 'self'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: https:; " +
		"font-src 'self' data:; " +
		"connect-src 'self'; " +
		"object-src 'none'; " +
		"base-uri 'self'; " +
		"frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		if requestIsSecureWithConfig(r, cfg) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// csrfProtection uses Go 1.25+ http.CrossOriginProtection to block cross-origin
// browser POST/PUT/DELETE requests (including same-site sibling subdomains and
// desktop-mode localhost CSRF), while allowing non-browser API clients (OPDS,
// KOReader, desktop sync) that do not send browser Sec-Fetch-Site/Origin headers.
func csrfProtection(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	return cop.Handler(next)
}
