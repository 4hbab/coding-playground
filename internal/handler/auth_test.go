package handler_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/sakif/coding-playground/internal/auth"
	"github.com/sakif/coding-playground/internal/handler"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthHandler_CookieFlags(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelError}))

	for _, secure := range []bool{true, false} {
		t.Run(fmt.Sprintf("logout deletes both cookies with secureCookies=%t", secure), func(t *testing.T) {
			// Logout without a refresh cookie needs no services.
			h := handler.NewAuthHandler(nil, nil, nil, logger, secure)

			rr := httptest.NewRecorder()
			h.HandleLogout(rr, httptest.NewRequest(http.MethodPost, "/auth/logout", nil))

			cookies := map[string]*http.Cookie{}
			for _, c := range rr.Result().Cookies() {
				cookies[c.Name] = c
			}
			require.Len(t, cookies, 2)

			access := cookies[auth.CookieName]
			require.NotNil(t, access)
			assert.Equal(t, "/", access.Path)
			assert.Equal(t, http.SameSiteLaxMode, access.SameSite)

			refresh := cookies[auth.RefreshCookieName]
			require.NotNil(t, refresh)
			assert.Equal(t, "/auth", refresh.Path, "deleting must use the path it was set with")
			assert.Equal(t, http.SameSiteStrictMode, refresh.SameSite)

			for _, c := range cookies {
				assert.Equal(t, secure, c.Secure, c.Name)
				assert.True(t, c.HttpOnly, "%s must never be readable from JS", c.Name)
				assert.Less(t, c.MaxAge, 0, "logout must delete %s", c.Name)
			}
		})
	}

	t.Run("login sets a secure, HttpOnly OAuth state cookie", func(t *testing.T) {
		gh := auth.NewGitHubProvider("client-id", "client-secret", "https://example.test/auth/github/callback")
		h := handler.NewAuthHandler(nil, nil, gh, logger, true)

		rr := httptest.NewRecorder()
		h.HandleGitHubLogin(rr, httptest.NewRequest(http.MethodGet, "/auth/github/login", nil))

		assert.Equal(t, http.StatusTemporaryRedirect, rr.Code)
		cookies := rr.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.Equal(t, "oauth_state", cookies[0].Name)
		assert.NotEmpty(t, cookies[0].Value)
		assert.True(t, cookies[0].Secure)
		assert.True(t, cookies[0].HttpOnly)
	})
}
