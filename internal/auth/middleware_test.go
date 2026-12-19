package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthMiddleware(t *testing.T) {
	ts, err := NewTokenService("test-secret-that-is-at-least-32-bytes-long")
	require.NoError(t, err)
	valid, _ := ts.Generate("alice")
	expired, _ := ts.GenerateWithDuration("alice", -time.Minute)

	// echo reports who the request is from.
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := UserIDFromContext(r.Context())
		if !ok {
			id = "anonymous"
		}
		_, _ = w.Write([]byte(id))
	})

	serve := func(mw func(http.Handler) http.Handler, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/snippets", nil)
		if token != "" {
			req.Header.Set("Cookie", CookieName+"="+token)
		}
		rr := httptest.NewRecorder()
		mw(echo).ServeHTTP(rr, req)
		return rr
	}
	errorCode := func(t *testing.T, rr *httptest.ResponseRecorder) string {
		t.Helper()
		assert.Equal(t, "application/json", rr.Header().Get("Content-Type"))
		var body map[string]string
		require.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
		assert.NotEmpty(t, body["message"])
		return body["error"]
	}

	t.Run("optional: no cookie goes on as anonymous", func(t *testing.T) {
		rr := serve(OptionalAuth(ts), "")
		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "anonymous", rr.Body.String())
	})

	t.Run("optional: a valid cookie identifies the user", func(t *testing.T) {
		assert.Equal(t, "alice", serve(OptionalAuth(ts), valid).Body.String())
	})

	for name, token := range map[string]string{"expired": expired, "invalid": "garbage"} {
		t.Run("optional: an "+name+" cookie is rejected, never treated as anonymous", func(t *testing.T) {
			rr := serve(OptionalAuth(ts), token)
			assert.Equal(t, http.StatusUnauthorized, rr.Code)
			assert.Equal(t, ErrCodeSessionExpired, errorCode(t, rr))
		})
	}

	t.Run("required: no cookie is unauthorized", func(t *testing.T) {
		rr := serve(RequireAuth(ts), "")
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
		assert.Equal(t, ErrCodeUnauthorized, errorCode(t, rr))
	})

	t.Run("required: an expired cookie is session_expired", func(t *testing.T) {
		rr := serve(RequireAuth(ts), expired)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
		assert.Equal(t, ErrCodeSessionExpired, errorCode(t, rr))
	})

	t.Run("required: a valid cookie passes", func(t *testing.T) {
		assert.Equal(t, "alice", serve(RequireAuth(ts), valid).Body.String())
	})
}
