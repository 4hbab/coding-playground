package handler

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"

	"github.com/sakif/coding-playground/internal/auth"
	"github.com/sakif/coding-playground/internal/service"
)

// AuthHandler handles authentication HTTP routes.
type AuthHandler struct {
	authService *service.AuthService
	github      *auth.GitHubProvider
	logger      *slog.Logger
	// secureCookies sets the Secure flag on every cookie we issue, so browsers
	// only send them over HTTPS. Must be true in production; false for http://localhost.
	secureCookies bool

	sessions *service.SessionService
}

// NewAuthHandler creates a new AuthHandler. The GitHub provider and auth service
// may be nil when GitHub sign-in isn't configured; refresh and logout still work.
func NewAuthHandler(as *service.AuthService, sessions *service.SessionService, gh *auth.GitHubProvider, logger *slog.Logger, secureCookies bool) *AuthHandler {
	return &AuthHandler{
		authService:   as,
		sessions:      sessions,
		github:        gh,
		logger:        logger,
		secureCookies: secureCookies,
	}
}

// refreshCookiePath limits the refresh cookie to the routes that use it
// (/auth/refresh and /auth/logout), so it isn't sent with every API request.
const refreshCookiePath = "/auth"

// setSessionCookies stores a sign-in in the browser.
//
//   - Access token: the whole site, SameSite=Lax. Its cookie outlives the JWT
//     inside it (it lasts as long as the sign-in), so an expired JWT is still
//     sent, and the server can answer "session_expired" instead of treating
//     the visitor as anonymous.
//   - Refresh token: only /auth, SameSite=Strict (only ever used by the site's
//     own fetch calls). Left alone when tokens.RefreshToken is empty (a
//     refresh within the grace period keeps the current one).
func (h *AuthHandler) setSessionCookies(w http.ResponseWriter, tokens *service.Tokens) {
	maxAge := int(service.RefreshTokenTTL.Seconds())
	h.setCookie(w, auth.CookieName, tokens.AccessToken, maxAge)
	if tokens.RefreshToken != "" {
		h.setRefreshCookie(w, tokens.RefreshToken, maxAge)
	}
}

// clearSessionCookies deletes both session cookies.
func (h *AuthHandler) clearSessionCookies(w http.ResponseWriter) {
	h.setCookie(w, auth.CookieName, "", -1)
	h.setRefreshCookie(w, "", -1)
}

func (h *AuthHandler) setRefreshCookie(w http.ResponseWriter, value string, maxAge int) {
	//nolint:gosec // G124: Secure comes from config; it is only false for http://localhost dev
	http.SetCookie(w, &http.Cookie{
		Name:     auth.RefreshCookieName,
		Value:    value,
		Path:     refreshCookiePath, // must match when deleting, too
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

// setCookie writes an HttpOnly, SameSite=Lax cookie scoped to the whole site.
// A negative maxAge deletes the cookie.
func (h *AuthHandler) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	//nolint:gosec // G124: Secure comes from config (COOKIE_SECURE); it is only false for http://localhost dev
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

// HandleGitHubLogin redirects the user to GitHub's OAuth authorization page.
//
// CSRF PROTECTION:
// We generate a random "state" parameter and store it in a short-lived cookie.
// When GitHub redirects back, we verify the state matches. This prevents
// an attacker from crafting a login URL that would associate their GitHub
// account with the victim's session.
func (h *AuthHandler) HandleGitHubLogin(w http.ResponseWriter, r *http.Request) {
	// Generate a cryptographically random state parameter
	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		h.logger.Error("failed to generate OAuth state", slog.String("error", err.Error()))
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	state := hex.EncodeToString(stateBytes)

	// Store state in a short-lived cookie (5 minutes, HttpOnly, SameSite=Lax)
	h.setCookie(w, "oauth_state", state, 300)

	// Redirect to GitHub
	url := h.github.AuthURL(state)
	http.Redirect(w, r, url, http.StatusTemporaryRedirect)
}

// HandleGitHubCallback handles the OAuth callback from GitHub.
// Validates the CSRF state, exchanges the code for user info, and sets the JWT cookie.
func (h *AuthHandler) HandleGitHubCallback(w http.ResponseWriter, r *http.Request) {
	// 1. Validate CSRF state
	stateCookie, err := r.Cookie("oauth_state")
	if err != nil {
		h.logger.Warn("missing OAuth state cookie")
		http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
		return
	}

	queryState := r.URL.Query().Get("state")
	if queryState == "" || queryState != stateCookie.Value {
		h.logger.Warn("OAuth state mismatch")
		http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
		return
	}

	// Clear the state cookie
	h.setCookie(w, "oauth_state", "", -1)

	// 2. Check for OAuth errors from GitHub
	if errMsg := r.URL.Query().Get("error"); errMsg != "" {
		h.logger.Warn("GitHub OAuth error",
			slog.String("error", errMsg),
			slog.String("description", r.URL.Query().Get("error_description")),
		)
		http.Error(w, "GitHub authentication failed: "+errMsg, http.StatusBadRequest)
		return
	}

	// 3. Exchange code for user info and JWT
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "Missing authorization code", http.StatusBadRequest)
		return
	}

	result, err := h.authService.LoginOrRegisterGitHub(r.Context(), code)
	if err != nil {
		h.logger.Error("login/register failed", slog.String("error", err.Error()))
		http.Error(w, "Authentication failed", http.StatusInternalServerError)
		return
	}

	// 4. Set the JWT in an HttpOnly cookie (1 hour, matches JWT expiry)
	h.setSessionCookies(w, result.Tokens)

	h.logger.Info("user logged in",
		slog.String("user_id", result.User.ID),
		slog.String("login", result.User.Login),
	)

	// 5. Redirect to the playground
	http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
}

// HandleRefresh swaps the refresh token for a new access token (and a new
// refresh token). The frontend calls it when a request gets "session_expired".
//
// HTTP: POST /auth/refresh → 200 {"message"} with new cookies
//
//	· 401 {"error":"session_expired"} with both cookies deleted: sign in again
func (h *AuthHandler) HandleRefresh(w http.ResponseWriter, r *http.Request) {
	var refreshToken string
	if c, err := r.Cookie(auth.RefreshCookieName); err == nil {
		refreshToken = c.Value
	}

	tokens, err := h.sessions.Refresh(r.Context(), refreshToken)
	if errors.Is(err, service.ErrSessionEnded) {
		h.clearSessionCookies(w)
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{
			Error:   auth.ErrCodeSessionExpired,
			Message: "Your sign-in has expired. Sign in again.",
		})
		return
	}
	if err != nil {
		h.logger.Error("session refresh failed", slog.String("error", err.Error()))
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal_error", Message: "An internal error occurred"})
		return
	}

	h.setSessionCookies(w, tokens)
	writeJSON(w, http.StatusOK, map[string]string{"message": "refreshed"})
}

// HandleLogout ends the sign-in on the server (the refresh token and every
// token before it stop working) and deletes both cookies.
func (h *AuthHandler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.RefreshCookieName); err == nil && h.sessions != nil {
		if err := h.sessions.End(r.Context(), c.Value); err != nil {
			// Still clear the cookies: the browser is signed out either way.
			h.logger.Error("failed to end session", slog.String("error", err.Error()))
		}
	}
	h.clearSessionCookies(w)

	writeJSON(w, http.StatusOK, map[string]string{"message": "logged out"})
}

// HandleMe returns the current authenticated user's profile.
// Returns 401 if no valid JWT cookie is present.
func (h *AuthHandler) HandleMe(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok || userID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		return
	}

	user, err := h.authService.GetUserByID(r.Context(), userID)
	if err != nil {
		h.logger.Error("failed to get user", slog.String("error", err.Error()))
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "user not found"})
		return
	}

	writeJSON(w, http.StatusOK, user)
}
