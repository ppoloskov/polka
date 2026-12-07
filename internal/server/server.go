// Package server wires the HTTP API, OIDC/Forward-Auth, and the embedded SPA together.
package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/gzhttp"
	bundled "github.com/vestigiumincaligne/polka/collections"
	"github.com/vestigiumincaligne/polka/internal/auth"
	"github.com/vestigiumincaligne/polka/internal/collections"
	"github.com/vestigiumincaligne/polka/internal/config"
	"github.com/vestigiumincaligne/polka/internal/enrich"
	"github.com/vestigiumincaligne/polka/internal/library"
	"github.com/vestigiumincaligne/polka/internal/store"
	"github.com/vestigiumincaligne/polka/internal/syncer"
)

type Server struct {
	ctx    context.Context
	cancel context.CancelFunc

	cfg     *config.Config
	log     *slog.Logger
	st      *store.Store
	lib     *library.Library // nil if library-dir is not set
	users   *auth.Service
	desktop *auth.User     // non-nil in desktop mode: owner auto-login
	sync    *syncer.Syncer // non-nil in server synchronization mode
	enrich  *enrich.Provider
	cols    *collections.Service // book collections (collections.db)
	srcs    sourcesState         // external collection sources sync
	imp     importState          // state of the background inpx web import
	reader  *readerCache         // parsed books for online reading (LRU + singleflight)
	basic   *basicCache          // verified Basic credentials (expirable LRU + epoch)
	genres  genreCache           // genre counters for search

	oidc      *oidcHandler
	proxyAuth *proxyAuthCache

	loginLimiter *rateLimiter // throttle password guessing
	guestLimiter *rateLimiter // throttle demo guest creation
	secret       []byte       // key for secrets at rest (SMTP password, OIDC state cookie)
}

func New(cfg *config.Config, log *slog.Logger, st *store.Store, lib *library.Library, users *auth.Service, sync *syncer.Syncer, webFS fs.FS) *http.Server {
	ctx, cancel := context.WithCancel(context.Background())
	secret, err := loadSecretKey(cfg.DataDir)
	if err != nil {
		log.Error("secret key", "error", err)
	}
	s := &Server{
		ctx: ctx, cancel: cancel,
		cfg: cfg, log: log, st: st, lib: lib, users: users, sync: sync,
		enrich:       enrich.New(filepath.Join(cfg.DataDir, "enrichment.json")),
		reader:       newReaderCache(),
		basic:        newBasicCache(),
		proxyAuth:    newProxyAuthCache(),
		loginLimiter: newRateLimiter(10, 5*time.Minute),
		guestLimiter: newRateLimiter(20, time.Minute),
		secret:       secret,
	}
	if cfg.DataDir != "" && lib != nil {
		lib.SetCoverCacheDir(filepath.Join(cfg.DataDir, "covers"))
	}
	if cfg.DataDir != "" {
		if cs, err := collections.Open(filepath.Join(cfg.DataDir, "collections.db")); err != nil {
			log.Error("collections database", "error", err)
		} else {
			s.cols = cs
			if seeded, err := cs.SeedBundled(ctx, bundled.FS()); err != nil {
				log.Warn("bundled collections", "error", err)
			} else if len(seeded) > 0 {
				log.Info("bundled collections loaded", "count", len(seeded))
			}
			if sync == nil {
				go s.rematchCollections(ctx)
			}
			if cfg.Auth != config.AuthDemo {
				go s.sourcesLoop(ctx)
			}
		}
	}
	if cfg.Auth == config.AuthDesktop {
		owner, err := users.EnsureLogin(ctx, "desktop", "Владелец", auth.RoleAdmin)
		if err != nil {
			log.Error("desktop user", "error", err)
		} else {
			s.desktop = owner
		}
	}
	go s.sessionCleanupLoop()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)

	// Authentication (local + OIDC)
	mux.HandleFunc("POST /auth/login", s.handleLogin)
	mux.HandleFunc("POST /auth/logout", s.handleLogout)
	mux.HandleFunc("GET /auth/me", s.handleMe)
	s.registerOIDCRoutes(mux)

	// Per-user OPDS app passwords (server mode, authenticated)
	if s.desktop == nil && !s.demoMode() {
		mux.HandleFunc("GET /api/v1/me/app-passwords", s.protected(s.handleAppPasswordsList))
		mux.HandleFunc("POST /api/v1/me/app-passwords", s.protected(s.handleAppPasswordCreate))
		mux.HandleFunc("DELETE /api/v1/me/app-passwords/{id}", s.protected(s.handleAppPasswordDelete))

		mux.HandleFunc("GET /admin/users", s.adminOnly(s.handleUsersList))
		mux.HandleFunc("POST /admin/users", s.adminOnly(s.handleUserCreate))
		mux.HandleFunc("POST /admin/users/{id}", s.adminOnly(s.handleUserUpdate))
		mux.HandleFunc("POST /admin/users/{id}/delete", s.adminOnly(s.handleUserDelete))
	}

	if s.desktop != nil {
		s.registerDesktopConfigRoutes(mux)
	}

	if s.sync == nil && !s.demoMode() {
		s.registerKosyncRoutes(mux)
	}

	if s.sync != nil {
		s.registerSyncRoutes(mux)
		for _, p := range []string{
			"POST /admin/books/upload",
			"POST /admin/books/{id}/delete",
			"POST /admin/books/{id}/restore",
			"POST /admin/import/inpx",
			"GET /admin/import/status",
			"GET /admin/settings",
			"POST /admin/settings",
		} {
			mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
				if !s.sync.Online() {
					http.Error(w, "server unavailable (offline)", http.StatusServiceUnavailable)
					return
				}
				s.sync.Proxy(w, r)
			})
		}
	} else {
		if !s.demoMode() {
			mux.HandleFunc("POST /admin/books/upload", s.adminOnly(s.handleBookUpload))
			mux.HandleFunc("POST /admin/books/{id}/delete", s.adminOnly(s.handleBookSetDeleted(true)))
			mux.HandleFunc("POST /admin/books/{id}/restore", s.adminOnly(s.handleBookSetDeleted(false)))
			mux.HandleFunc("POST /admin/import/inpx", s.adminOnly(s.handleImportInpx))
			mux.HandleFunc("GET /admin/import/status", s.adminOnly(s.handleImportStatus))
		}

		mux.HandleFunc("GET /Images/export", s.protected(s.handleExport))

		mux.HandleFunc("GET /api/v1/collections", s.protected(s.handleCollectionsList))
		mux.HandleFunc("GET /api/v1/collections/{slug}", s.protected(s.handleCollectionGet))
		if !s.demoMode() {
			mux.HandleFunc("POST /admin/collections/import", s.adminOnly(s.handleCollectionImport))
			mux.HandleFunc("POST /admin/collections/{slug}/match", s.adminOnly(s.handleCollectionMatch))
			mux.HandleFunc("POST /admin/collections/{slug}/delete", s.adminOnly(s.handleCollectionDelete))
			mux.HandleFunc("POST /admin/collections/sources/{id}/sync", s.adminOnly(s.handleSourceSync))
		}

		// OPDS catalog for readers (HTTP Basic: local password or OPDS app password)
		mux.HandleFunc("GET /opds", s.opdsAuth(s.handleOpdsRoot))
		mux.HandleFunc("GET /opds/{$}", s.opdsAuth(s.handleOpdsRoot))
		mux.HandleFunc("GET /opds/opensearch", s.opdsAuth(s.handleOpdsOpenSearch))
		mux.HandleFunc("GET /opds/new", s.opdsAuth(s.handleOpdsNew))
		mux.HandleFunc("GET /opds/genres", s.opdsAuth(s.handleOpdsGenres))
		mux.HandleFunc("GET /opds/authors", s.opdsAuth(s.handleOpdsAuthors))
		mux.HandleFunc("GET /opds/authors/{letter}", s.opdsAuth(s.handleOpdsAuthorLetter))
		mux.HandleFunc("GET /opds/author/{id}", s.opdsAuth(s.handleOpdsAuthor))
		mux.HandleFunc("GET /opds/series", s.opdsAuth(s.handleOpdsSeriesList))
		mux.HandleFunc("GET /opds/series/{letter}", s.opdsAuth(s.handleOpdsSeriesLetter))
		mux.HandleFunc("GET /opds/series/id/{id}", s.opdsAuth(s.handleOpdsSeriesOne))
		mux.HandleFunc("GET /opds/genre/{code}", s.opdsAuth(s.handleOpdsGenre))
		mux.HandleFunc("GET /opds/search", s.opdsAuth(s.handleOpdsSearch))
		mux.HandleFunc("GET /opds/reading", s.opdsAuth(s.handleOpdsReading))
		mux.HandleFunc("GET /opds/finished", s.opdsAuth(s.handleOpdsFinished))
		mux.HandleFunc("GET /opds/lists", s.opdsAuth(s.handleOpdsLists))
		mux.HandleFunc("GET /opds/lists/{id}", s.opdsAuth(s.handleOpdsListBooks))
		mux.HandleFunc("GET /opds/collections", s.opdsAuth(s.handleOpdsCollections))
		mux.HandleFunc("GET /opds/collections/{slug}", s.opdsAuth(s.handleOpdsCollectionBooks))
		mux.HandleFunc("GET /opds/covers/{id}", s.opdsAuth(s.handleCover))
		mux.HandleFunc("GET /opds/download/zip/{id}", s.opdsAuth(s.handleBookZip))
		mux.HandleFunc("GET /opds/download/file/{id}", s.opdsAuth(s.handleBookDownload))

		// Online reading
		mux.HandleFunc("GET /api/v1/read/{id}", s.protected(s.handleReadMeta))
		mux.HandleFunc("GET /api/v1/read/{id}/chapter/{n}", s.protected(s.handleReadChapter))
		mux.HandleFunc("GET /api/v1/read/{id}/img/{imgId}", s.protected(s.handleReadImage))
		mux.HandleFunc("GET /api/v1/read/{id}/search", s.protected(s.handleReadSearch))
		mux.HandleFunc("GET /api/v1/read/{id}/bookmarks", s.protected(s.handleReadBookmarks))
		mux.HandleFunc("POST /api/v1/read/{id}/bookmarks", s.protected(s.handleReadBookmarks))
		mux.HandleFunc("DELETE /api/v1/read/{id}/bookmarks", s.protected(s.handleReadBookmarks))
		mux.HandleFunc("GET /api/v1/read/{id}/progress", s.protected(s.handleReadProgress))
		mux.HandleFunc("POST /api/v1/read/{id}/progress", s.protected(s.handleReadProgress))
		mux.HandleFunc("DELETE /api/v1/read/{id}/progress", s.protected(s.maybeSyncAfter(s.handleClearProgress)))

		// Frontend v2 contract: main/getBooks/*
		mux.HandleFunc("GET /main/getBooks/getConfig", s.protected(s.handleGetConfig))
		mux.HandleFunc("GET /main/getBooks/getHomeShelves", s.protected(s.handleGetHomeShelves))
		mux.HandleFunc("GET /main/getBooks/getCatalogShelves", s.protected(s.handleGetCatalogShelves))
		mux.HandleFunc("GET /main/getBooks/getShelfBooks", s.protected(s.handleGetShelfBooks))
		mux.HandleFunc("GET /main/getBooks/getSearchStats", s.protected(s.handleGetSearchStats))
		mux.HandleFunc("GET /main/getBooks/getSearchTitles", s.protected(s.handleGetSearchTitles))
		mux.HandleFunc("GET /main/getBooks/getSearchAuthors", s.protected(s.handleGetSearchAuthors))
		mux.HandleFunc("GET /main/getBooks/getSearchSeries", s.protected(s.handleGetSearchSeries))
		mux.HandleFunc("GET /main/getBooks/getSearchGenres", s.protected(s.handleGetSearchGenres))
		mux.HandleFunc("GET /main/getBooks/getSearchAuthorBooks", s.protected(s.handleGetAuthorBooks))
		mux.HandleFunc("GET /main/getBooks/getSearchSeriesBooks", s.protected(s.handleGetSeriesBooks))
		mux.HandleFunc("GET /main/getBooks/getBookForm", s.protected(s.handleGetBookForm))
		mux.HandleFunc("GET /main/getBooks/getBooksByIds", s.protected(s.handleGetBooksByIDs))
		mux.HandleFunc("GET /main/getBooks/getSimilarBooks", s.protected(s.handleGetSimilarBooks))
		mux.HandleFunc("GET /main/getBooks/getExternalEnrichment", s.protected(s.handleGetEnrichment))

		// Covers and book files
		mux.HandleFunc("GET /Images/covers/{id}", s.protected(s.handleCover))
		mux.HandleFunc("GET /Images/fb2/{id}", s.protected(s.handleBookDownload))
		mux.HandleFunc("GET /Images/zip/{id}", s.protected(s.handleBookZip))
		mux.HandleFunc("GET /Images/fb2compact/{id}", s.protected(s.handleBookCompact))

		if !s.demoMode() {
			mux.HandleFunc("GET /admin/settings", s.adminOnly(s.handleSettingsGet))
			mux.HandleFunc("POST /admin/settings", s.adminOnly(s.handleSettingsSave))
			mux.HandleFunc("POST /admin/smtp/test", s.adminOnly(s.handleSmtpTest))
		}

		mux.HandleFunc("GET /api/v1/sync/state", s.protected(s.handleSyncExport))
		mux.HandleFunc("POST /api/v1/sync/state", s.protected(s.handleSyncMerge))
	}

	mux.HandleFunc("POST /api/v1/books/{id}/rating", s.protected(s.maybeSyncAfter(s.handleRateBook)))
	mux.HandleFunc("GET /api/v1/me/reader-prefs", s.protected(s.handleReaderPrefs))
	mux.HandleFunc("POST /api/v1/me/reader-prefs", s.protected(s.handleReaderPrefs))

	if !s.demoMode() {
		mux.HandleFunc("GET /api/v1/me/reader-email", s.protected(s.handleReaderEmail))
		mux.HandleFunc("POST /api/v1/me/reader-email", s.protected(s.handleReaderEmail))
		mux.HandleFunc("POST /api/v1/books/{id}/send", s.protected(s.handleSendBook))
	}

	mux.HandleFunc("GET /api/v1/lists", s.protected(s.handleListsGet))
	mux.HandleFunc("POST /api/v1/lists", s.protected(s.maybeSyncAfter(s.handleListCreate)))
	mux.HandleFunc("POST /api/v1/lists/{id}", s.protected(s.maybeSyncAfter(s.handleListRename)))
	mux.HandleFunc("POST /api/v1/lists/{id}/delete", s.protected(s.maybeSyncAfter(s.handleListDelete)))
	mux.HandleFunc("GET /api/v1/lists/{id}/books", s.protected(s.handleListBooks))
	mux.HandleFunc("POST /api/v1/lists/{id}/books", s.protected(s.maybeSyncAfter(s.handleListAddBook)))
	mux.HandleFunc("POST /api/v1/lists/{id}/books/remove", s.protected(s.maybeSyncAfter(s.handleListRemoveBook)))
	mux.HandleFunc("POST /api/v1/books/{id}/wishlist", s.protected(s.maybeSyncAfter(s.handleWishlistToggle)))
	mux.HandleFunc("POST /api/v1/books/{id}/finished", s.protected(s.maybeSyncAfter(s.handleFinishedToggle)))

	mux.Handle("/", spaHandler(webFS))

	handler := securityHeaders(cfg, csrfProtection(gzhttp.GzipHandler(s.logRequests(s.maybeDemo(s.authenticate(mux))))))
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	srv.RegisterOnShutdown(s.closeResources)
	return srv
}

func (s *Server) closeResources() {
	s.cancel()
	if s.cols != nil {
		_ = s.cols.Close()
	}
}

func (s *Server) invalidateCatalogCaches() {
	if s.lib != nil {
		s.lib.ResetCovers()
	}
	if s.reader != nil {
		s.reader.purge()
	}
	s.genres.mu.Lock()
	s.genres.counts = nil
	s.genres.fetched = time.Time{}
	s.genres.mu.Unlock()
	if s.enrich != nil {
		s.enrich.Clear()
	}
}

func (s *Server) sessionCleanupLoop() {
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if s.users != nil {
				ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
				_ = s.users.CleanupExpiredSessions(ctx)
				cancel()
			}
		}
	}
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.log.Info("request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(start))
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"status": "ok"})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	count, err := s.st.BookCount(r.Context())
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"collectionName": s.st.GetMeta(r.Context(), "collection_name", "Полка"),
		"numberOfBooks":  count,
	})
}

func init() {
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

func spaHandler(webFS fs.FS) http.Handler {
	fileServer := http.FileServerFS(webFS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			if _, err := fs.Stat(webFS, r.URL.Path[1:]); err == nil {
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		http.ServeFileFS(w, r, webFS, "index.html")
	})
}
