package auth

import (
	"context"
	"encoding/json"
	"net/http"
)

// contextKey is an unexported type to prevent collisions in context values.
type contextKey string

const userIDKey contextKey = "userID"

// CookieName is the name of the HttpOnly cookie that holds the access token (JWT).
const CookieName = "pyplayground_token"

// RefreshCookieName is the HttpOnly cookie that holds the refresh token. It is
// only sent to /auth/* (see handler.AuthHandler).
const RefreshCookieName = "pyplayground_refresh"

// Error codes in 401 responses. The frontend refreshes the session on
// "session_expired" and retries; "unauthorized" means there is no session.
const (
	ErrCodeUnauthorized   = "unauthorized"
	ErrCodeSessionExpired = "session_expired"
)

// writeUnauthorized sends a 401 in the API's usual error shape.
func writeUnauthorized(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}

const sessionExpiredMessage = "Your sign-in has expired. Sign in again."

// RequireAuth is middleware that rejects requests without a valid JWT cookie:
// 401 "unauthorized" with no cookie, 401 "session_expired" with an expired or
// invalid one.
func RequireAuth(ts *TokenService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(CookieName)
			if err != nil {
				writeUnauthorized(w, ErrCodeUnauthorized, "Sign in to continue.")
				return
			}
			claims, err := ts.Validate(cookie.Value)
			if err != nil {
				writeUnauthorized(w, ErrCodeSessionExpired, sessionExpiredMessage)
				return
			}
			ctx := context.WithValue(r.Context(), userIDKey, claims.UserID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// OptionalAuth is middleware for routes that work for both anonymous and
// signed-in users. With no cookie, the request goes on as anonymous. With a
// valid one, the user ID goes into the context.
//
// With an expired or invalid cookie the request is REJECTED (401
// "session_expired") rather than treated as anonymous: the visitor meant to act
// as themselves, and going on anonymously would, for example, save their
// snippet without an owner, where anyone can read and edit it. The frontend
// refreshes the session and retries.
func OptionalAuth(ts *TokenService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(CookieName)
			if err != nil {
				next.ServeHTTP(w, r) // anonymous
				return
			}
			claims, err := ts.Validate(cookie.Value)
			if err != nil {
				writeUnauthorized(w, ErrCodeSessionExpired, sessionExpiredMessage)
				return
			}
			ctx := context.WithValue(r.Context(), userIDKey, claims.UserID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// UserIDFromContext extracts the user ID from the request context.
// Returns ("", false) if no user ID is present (anonymous request).
func UserIDFromContext(ctx context.Context) (string, bool) {
	uid, ok := ctx.Value(userIDKey).(string)
	return uid, ok
}
