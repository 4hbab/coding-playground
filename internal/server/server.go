// Package server sets up the HTTP server, router, and all route definitions.
//
// SERVER ARCHITECTURE:
// This package is the "wiring" layer — it connects handlers, middleware, and routes.
// Think of it as the control centre that decides:
// - Which URL patterns map to which handler functions
// - What middleware runs on which routes
// - How the server starts and stops gracefully
//
// DEPENDENCY INJECTION FLOW (WITH AUTH):
// main.go creates:
//
//	DB path + auth config (env vars) → passed to Server
//	Server.New() creates:
//	  sqlite.DB → SnippetService → SnippetHandler
//	  TokenService + GitHubProvider → AuthService → AuthHandler
//	  OptionalAuth middleware → applied to mutating snippet routes
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/sakif/coding-playground/internal/auth"
	"github.com/sakif/coding-playground/internal/executor"
	"github.com/sakif/coding-playground/internal/handler"
	"github.com/sakif/coding-playground/internal/middleware"
	sqliteRepo "github.com/sakif/coding-playground/internal/repository/sqlite"
	"github.com/sakif/coding-playground/internal/service"
)

// Config holds server configuration.
type Config struct {
	Port        int
	TemplateDir string
	StaticDir   string
	DBPath      string

	// Auth configuration (all optional — auth is disabled if JWTSecret is empty)
	JWTSecret          string
	GitHubClientID     string
	GitHubClientSecret string
	GitHubCallbackURL  string

	// PublicURL is the address visitors use, e.g. https://pyplayground.example.workers.dev.
	// An https:// URL turns on HTTPS-only cookies and HSTS. It also gives the default
	// GitHub callback URL. Defaults to http://localhost:<Port>.
	PublicURL string

	// ClientIPHeader is the one request header trusted to carry the visitor's IP
	// (set by the proxy in front of the app). Empty = use the connection address.
	ClientIPHeader string

	// Requests per minute per client IP. RateLimitStrict applies to the expensive
	// or sensitive routes (/api/execute and /auth/*), RateLimitDefault to the rest.
	RateLimitDefault int
	RateLimitStrict  int
}

// publicURL returns PublicURL or the localhost default.
func (c Config) publicURL() string {
	if c.PublicURL != "" {
		return strings.TrimSuffix(c.PublicURL, "/")
	}
	return fmt.Sprintf("http://localhost:%d", c.Port)
}

// isHTTPS reports whether the site is served over HTTPS.
func (c Config) isHTTPS() bool {
	return strings.HasPrefix(c.publicURL(), "https://")
}

// Server represents the HTTP server and all its dependencies.
type Server struct {
	router *chi.Mux
	config Config
	logger *slog.Logger
	db     *sqliteRepo.DB
	exec   executor.Executor
}

// New creates a new Server with the given config.
func New(cfg Config, logger *slog.Logger, exec executor.Executor) (*Server, error) {
	db, err := sqliteRepo.New(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	s := &Server{
		router: chi.NewRouter(),
		config: cfg,
		logger: logger,
		db:     db,
		exec:   exec,
	}

	if err := s.setupRoutes(); err != nil {
		_ = db.Close() // the setup error is the one worth returning
		return nil, fmt.Errorf("setting up routes: %w", err)
	}

	return s, nil
}

// setupRoutes configures all middleware and route handlers.
//
// ROUTE STRUCTURE:
// GET    /                             → Playground page (HTML)
// GET    /static/*                     → Static files (CSS, JS, images)
// GET    /healthz                      → Health check
// GET    /s/{shareId}                  → Public page of a shared snippet (HTML)
// GET    /embed/{shareId}              → The same, for other sites' iframes (HTML)
//
// AUTH ROUTES (only if JWTSecret is set):
// GET    /auth/github/login            → Redirect to GitHub OAuth
// GET    /auth/github/callback         → Handle OAuth callback
// POST   /auth/refresh                 → New access token from the refresh cookie
// POST   /auth/logout                  → End the session and clear both cookies
// GET    /api/me                       → Current user profile (RequireAuth)
//
// API ROUTES:
// GET    /api/config                   → Frontend configuration
// GET    /api/snippets                 → List snippets
// GET    /api/snippets/{id}            → Get snippet
// POST   /api/snippets                 → Create snippet (OptionalAuth)
// PUT    /api/snippets/{id}            → Update snippet (OptionalAuth)
// DELETE /api/snippets/{id}            → Delete snippet (OptionalAuth)
// POST   /api/snippets/{id}/share      → Make a public link (OptionalAuth; owner only)
// DELETE /api/snippets/{id}/share      → Remove the public link (OptionalAuth; owner only)
// GET    /api/shared/{shareId}         → Public view of a shared snippet
// POST   /api/execute                  → Execute code (if Docker available)
//
// Every route is rate limited per client IP; /auth/* and /api/execute use the stricter limit.
func (s *Server) setupRoutes() error {
	// === Global Middleware ===
	s.router.Use(chimiddleware.RequestID)
	s.router.Use(middleware.ClientIP(s.config.ClientIPHeader))
	s.router.Use(chimiddleware.Recoverer)
	s.router.Use(middleware.Logger(s.logger))
	s.router.Use(middleware.SecurityHeaders(s.config.isHTTPS()))
	s.router.Use(middleware.NewRateLimiter(s.config.RateLimitDefault, time.Minute).Middleware)

	// Stricter per-IP limits for running code and for signing in.
	// Separate limiters so the two don't share one budget.
	authLimit := middleware.NewRateLimiter(s.config.RateLimitStrict, time.Minute).Middleware
	executeLimit := middleware.NewRateLimiter(s.config.RateLimitStrict, time.Minute).Middleware

	// === Health Check (used by Docker Compose to know the app is up) ===
	s.router.Get("/healthz", handler.HandleHealth)

	// === Static Files ===
	fileServer := http.FileServer(http.Dir(s.config.StaticDir))
	// Revalidate: browsers must check for a newer version before reusing a file.
	s.router.Handle("/static/*", middleware.Revalidate(http.StripPrefix("/static/", fileServer)))

	// === Page Routes ===
	// Versioned static URLs ({{asset "js/app.js"}} in templates), so a deploy
	// can't leave browsers running old JavaScript.
	assets, err := handler.NewAssets(s.config.StaticDir)
	if err != nil {
		return fmt.Errorf("versioning static files: %w", err)
	}
	s.logger.Info("static files versioned", slog.String("version", assets.Version()))

	playgroundHandler, err := handler.NewPlaygroundHandler(s.config.TemplateDir, assets, s.logger)
	if err != nil {
		return fmt.Errorf("creating playground handler: %w", err)
	}
	s.router.Get("/", playgroundHandler.HandlePlayground)

	// === Auth Setup (optional — enabled when JWTSecret is configured) ===
	var tokenService *auth.TokenService
	if s.config.JWTSecret != "" {
		ts, err := auth.NewTokenService(s.config.JWTSecret)
		if err != nil {
			return fmt.Errorf("creating token service: %w", err)
		}
		tokenService = ts

		sessionService := service.NewSessionService(s.db, tokenService, s.logger)

		// GitHub sign-in only if all credentials are present. Refresh and logout
		// work either way (they only need the session store).
		var githubProvider *auth.GitHubProvider
		var authService *service.AuthService
		if s.config.GitHubClientID != "" && s.config.GitHubClientSecret != "" {
			callbackURL := s.config.GitHubCallbackURL
			if callbackURL == "" {
				callbackURL = s.config.publicURL() + "/auth/github/callback"
			}
			githubProvider = auth.NewGitHubProvider(
				s.config.GitHubClientID,
				s.config.GitHubClientSecret,
				callbackURL,
			)
			authService = service.NewAuthService(s.db, githubProvider, sessionService, s.logger)
			s.logger.Info("GitHub OAuth enabled")
		} else {
			s.logger.Warn("JWT configured but GitHub OAuth credentials missing — sign-in disabled")
		}

		authHandler := handler.NewAuthHandler(authService, sessionService, githubProvider, s.logger, s.config.isHTTPS())
		s.router.Route("/auth", func(r chi.Router) {
			r.Use(authLimit)
			if githubProvider != nil {
				r.Get("/github/login", authHandler.HandleGitHubLogin)
				r.Get("/github/callback", authHandler.HandleGitHubCallback)
			}
			r.Post("/refresh", authHandler.HandleRefresh)
			r.Post("/logout", authHandler.HandleLogout)
		})
	} else {
		s.logger.Warn("JWT_SECRET not set — authentication disabled")
	}

	// === API Routes ===
	snippetService := service.NewSnippetService(s.db, s.logger)
	snippetHandler := handler.NewSnippetHandler(snippetService, s.logger)
	shareHandler, err := handler.NewShareHandler(snippetService, s.config.TemplateDir, s.config.publicURL(), assets, s.logger)
	if err != nil {
		return fmt.Errorf("creating share handler: %w", err)
	}

	// Public page of a shared snippet
	s.router.Get("/s/{shareId}", shareHandler.HandleSharePage)
	// The same snippet for other sites' iframes: the only route that may be framed.
	s.router.With(middleware.AllowFraming).Get("/embed/{shareId}", shareHandler.HandleEmbed)

	s.router.Route("/api", func(r chi.Router) {
		// Frontend configuration (which features are available)
		r.Get("/config", handler.NewConfigHandler(s.exec != nil).HandleConfig)

		// /api/me requires authentication
		if tokenService != nil {
			r.With(auth.RequireAuth(tokenService)).Get("/me", func(w http.ResponseWriter, req *http.Request) {
				// We need the auth handler for HandleMe, but it might not exist if GitHub creds are missing.
				// Create a minimal handler just for /api/me.
				userID, ok := auth.UserIDFromContext(req.Context())
				if !ok {
					http.Error(w, `{"error":"not authenticated"}`, http.StatusUnauthorized)
					return
				}
				user, err := s.db.GetUserByID(req.Context(), userID)
				if err != nil || user == nil {
					http.Error(w, `{"error":"user not found"}`, http.StatusUnauthorized)
					return
				}
				// Encode an explicit struct rather than formatting a string, so values
				// are escaped properly and only these fields are ever exposed.
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(struct {
					ID        string `json:"id"`
					Login     string `json:"login"`
					Email     string `json:"email"`
					AvatarURL string `json:"avatarUrl"`
				}{user.ID, user.Login, user.Email, user.AvatarURL}); err != nil {
					s.logger.Error("failed to encode /api/me response", slog.String("error", err.Error()))
				}
			})
		}

		// Snippet routes. OptionalAuth identifies signed-in users (when auth is
		// configured) because every route depends on who is asking: a user's
		// snippets are private to them, including reading and listing.
		r.Group(func(r chi.Router) {
			if tokenService != nil {
				r.Use(auth.OptionalAuth(tokenService))
			}
			r.Get("/snippets", snippetHandler.HandleList)
			r.Get("/snippets/{id}", snippetHandler.HandleGetByID)
			r.Post("/snippets", snippetHandler.HandleCreate)
			r.Put("/snippets/{id}", snippetHandler.HandleUpdate)
			r.Delete("/snippets/{id}", snippetHandler.HandleDelete)
			r.Post("/snippets/{id}/share", shareHandler.HandleShare)
			r.Delete("/snippets/{id}/share", shareHandler.HandleUnshare)
		})

		// Public view of a shared snippet: no sign-in, and it never depends on who asks.
		r.Get("/shared/{shareId}", shareHandler.HandleGetShared)

		// /api/execute only available when Docker executor is running
		if s.exec != nil {
			executeHandler := handler.NewExecuteHandler(s.exec, s.logger)
			r.With(executeLimit).Post("/execute", executeHandler.HandleExecute)
		}
	})

	return nil
}

// Start starts the HTTP server and handles graceful shutdown.
func (s *Server) Start() error {
	defer func() {
		if err := s.db.Close(); err != nil {
			s.logger.Error("failed to close database", slog.String("error", err.Error()))
		}
	}()

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", s.config.Port),
		Handler:      s.router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	serverErrors := make(chan error, 1)

	go func() {
		s.logger.Info("server starting",
			slog.Int("port", s.config.Port),
			slog.String("url", fmt.Sprintf("http://localhost:%d", s.config.Port)),
			slog.String("database", s.config.DBPath),
		)
		serverErrors <- srv.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server error: %w", err)
		}

	case sig := <-quit:
		s.logger.Info("shutdown signal received", slog.String("signal", sig.String()))

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		if err := srv.Shutdown(ctx); err != nil {
			return fmt.Errorf("graceful shutdown failed: %w", err)
		}
		s.logger.Info("server stopped gracefully")
	}

	return nil
}
