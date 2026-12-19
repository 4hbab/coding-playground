package server

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sakif/coding-playground/internal/auth"
	"github.com/sakif/coding-playground/internal/model"
	"github.com/sakif/coding-playground/internal/service"
)

// sessionServer starts a server with sign-in configured (GitHub is never
// contacted: tests start sessions directly) and returns a way to sign alice in.
func sessionServer(t *testing.T, https bool) (*Server, func() *service.Tokens, *auth.TokenService) {
	t.Helper()
	publicURL := "http://localhost:8080"
	if https {
		publicURL = "https://play.example.dev"
	}
	s := newTestServer(t, Config{
		JWTSecret: testSecret, GitHubClientID: "id", GitHubClientSecret: "secret", PublicURL: publicURL,
	}, nil)
	tokens, err := auth.NewTokenService(testSecret)
	require.NoError(t, err)
	require.NoError(t, s.db.Upsert(context.Background(), &model.User{ID: "user-alice", GitHubID: 1, Login: "alice"}))

	sessions := service.NewSessionService(s.db, tokens, slog.New(slog.NewTextHandler(io.Discard, nil)))
	signIn := func() *service.Tokens {
		tok, err := sessions.Start(context.Background(), "user-alice")
		require.NoError(t, err)
		return tok
	}
	return s, signIn, tokens
}

// cookies builds a Cookie header.
func cookies(pairs ...string) map[string]string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, pairs[i]+"="+pairs[i+1])
	}
	return map[string]string{"Cookie": strings.Join(parts, "; "), "Content-Type": "application/json"}
}

func responseCookies(rr interface{ Result() *http.Response }) map[string]*http.Cookie {
	res := rr.Result()
	defer func() { _ = res.Body.Close() }()
	out := map[string]*http.Cookie{}
	for _, c := range res.Cookies() {
		out[c.Name] = c
	}
	return out
}

func TestSessionRefresh(t *testing.T) {
	t.Run("an expired sign-in never saves a snippet anonymously", func(t *testing.T) {
		// The bug this fixes: with an expired token, a new snippet used to be
		// saved without an owner, readable and editable by anyone.
		s, _, tokens := sessionServer(t, false)
		expired, err := tokens.GenerateWithDuration("user-alice", -time.Minute)
		require.NoError(t, err)

		rr := s.do(http.MethodPost, "/api/snippets", bytes.NewBufferString(`{"name":"secret","code":"x"}`),
			cookies(auth.CookieName, expired))
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
		assert.Equal(t, "session_expired", decode[map[string]string](t, rr.Body)["error"])

		// Nothing was saved for anonymous visitors to find.
		list := s.do(http.MethodGet, "/api/snippets", nil, nil)
		assert.JSONEq(t, `[]`, list.Body.String())
	})

	t.Run("refresh gives new cookies that work", func(t *testing.T) {
		s, signIn, _ := sessionServer(t, true)
		tok := signIn()

		rr := s.do(http.MethodPost, "/auth/refresh", nil, cookies(auth.RefreshCookieName, tok.RefreshToken))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		got := responseCookies(rr)

		access, refresh := got[auth.CookieName], got[auth.RefreshCookieName]
		require.NotNil(t, access)
		require.NotNil(t, refresh)
		assert.NotEqual(t, tok.RefreshToken, refresh.Value, "rotated")
		assert.Equal(t, "/auth", refresh.Path)
		assert.Equal(t, http.SameSiteStrictMode, refresh.SameSite)
		for _, c := range []*http.Cookie{access, refresh} {
			assert.True(t, c.HttpOnly, c.Name)
			assert.True(t, c.Secure, c.Name)
			assert.Equal(t, int(service.RefreshTokenTTL.Seconds()), c.MaxAge, c.Name)
		}

		me := s.do(http.MethodGet, "/api/me", nil, cookies(auth.CookieName, access.Value))
		require.Equal(t, http.StatusOK, me.Code)
		assert.Equal(t, "alice", decode[map[string]string](t, me.Body)["login"])
	})

	t.Run("a refresh right after another keeps the new refresh cookie", func(t *testing.T) {
		s, signIn, _ := sessionServer(t, false)
		tok := signIn()
		first := s.do(http.MethodPost, "/auth/refresh", nil, cookies(auth.RefreshCookieName, tok.RefreshToken))
		require.Equal(t, http.StatusOK, first.Code)

		second := s.do(http.MethodPost, "/auth/refresh", nil, cookies(auth.RefreshCookieName, tok.RefreshToken))
		require.Equal(t, http.StatusOK, second.Code)
		got := responseCookies(second)
		assert.NotNil(t, got[auth.CookieName], "a new access token")
		assert.Nil(t, got[auth.RefreshCookieName], "the refresh cookie from the first response stays")
	})

	t.Run("without a usable refresh token: 401 and both cookies deleted", func(t *testing.T) {
		s, _, _ := sessionServer(t, false)
		for name, headers := range map[string]map[string]string{
			"no cookie":      nil,
			"unknown cookie": cookies(auth.RefreshCookieName, "made-up"),
		} {
			rr := s.do(http.MethodPost, "/auth/refresh", nil, headers)
			assert.Equal(t, http.StatusUnauthorized, rr.Code, name)
			assert.Equal(t, "session_expired", decode[map[string]string](t, rr.Body)["error"], name)
			got := responseCookies(rr)
			for _, c := range []string{auth.CookieName, auth.RefreshCookieName} {
				require.NotNil(t, got[c], "%s: %s", name, c)
				assert.Less(t, got[c].MaxAge, 0, "%s: %s deleted", name, c)
			}
		}
	})

	t.Run("logout ends the sign-in on the server", func(t *testing.T) {
		s, signIn, _ := sessionServer(t, false)
		tok := signIn()

		rr := s.do(http.MethodPost, "/auth/logout", nil, cookies(auth.RefreshCookieName, tok.RefreshToken))
		require.Equal(t, http.StatusOK, rr.Code)

		again := s.do(http.MethodPost, "/auth/refresh", nil, cookies(auth.RefreshCookieName, tok.RefreshToken))
		assert.Equal(t, http.StatusUnauthorized, again.Code, "a copied refresh cookie is useless after logout")
	})

	t.Run("refresh and logout exist without GitHub sign-in configured", func(t *testing.T) {
		s := newTestServer(t, Config{JWTSecret: testSecret}, nil)
		assert.Equal(t, http.StatusUnauthorized, s.do(http.MethodPost, "/auth/refresh", nil, nil).Code)
		assert.Equal(t, http.StatusOK, s.do(http.MethodPost, "/auth/logout", nil, nil).Code)
		assert.Equal(t, http.StatusNotFound, s.do(http.MethodGet, "/auth/github/login", nil, nil).Code)
	})
}
