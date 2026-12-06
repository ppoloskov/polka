package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/vestigiumincaligne/polka/internal/config"
)

func (s *Server) demoMode() bool { return s.cfg.Auth == config.AuthDemo }

func (s *Server) maybeDemo(h http.Handler) http.Handler {
	if !s.demoMode() {
		return h
	}
	go s.cleanupGuests()
	return s.withGuest(h)
}

func isStaticOrHealthPath(path string) bool {
	return path == "/api/v1/health" ||
		strings.HasPrefix(path, "/assets/") ||
		strings.HasPrefix(path, "/icons/") ||
		path == "/manifest.webmanifest" ||
		path == "/favicon.ico"
}

func (s *Server) withGuest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isStaticOrHealthPath(r.URL.Path) && s.currentUser(r) == nil {
			if !s.guestLimiter.allow(s.clientIP(r)) {
				http.Error(w, "too many requests", http.StatusTooManyRequests)
				return
			}
			if token, _, err := s.users.CreateGuest(r.Context()); err == nil {
				cookie := &http.Cookie{
					Name:     sessionCookie,
					Value:    token,
					Path:     "/",
					HttpOnly: true,
					Secure:   s.requestIsSecure(r),
					SameSite: http.SameSiteLaxMode,
					MaxAge:   24 * 60 * 60,
				}
				http.SetCookie(w, cookie)
				r.AddCookie(cookie)
			} else {
				s.log.Error("demo guest", "error", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

const guestMaxAge = 24 * time.Hour

func (s *Server) cleanupGuests() {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
			if n, err := s.users.CleanupGuests(ctx, guestMaxAge); err != nil {
				s.log.Warn("guest cleanup", "error", err)
			} else if n > 0 {
				s.log.Info("guest cleanup", "removed", n)
			}
			cancel()
		}
	}
}
