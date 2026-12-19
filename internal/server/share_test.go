package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sakif/coding-playground/internal/auth"
	"github.com/sakif/coding-playground/internal/model"
)

const testSecret = "test-secret-that-is-at-least-32-bytes-long"

// shareTestServer starts a server with auth on and returns request headers for
// signed-in users (who also exist in the users table) and for an anonymous visitor.
func shareTestServer(t *testing.T) (s *Server, alice, bob, anonymous map[string]string) {
	t.Helper()
	s = newTestServer(t, Config{JWTSecret: testSecret, PublicURL: "https://play.example.dev"}, nil)
	tokens, err := auth.NewTokenService(testSecret)
	require.NoError(t, err)

	signedIn := func(login string, githubID int64) map[string]string {
		user := &model.User{ID: "user-" + login, GitHubID: githubID, Login: login}
		require.NoError(t, s.db.Upsert(context.Background(), user))
		token, err := tokens.Generate(user.ID)
		require.NoError(t, err)
		return map[string]string{"Cookie": auth.CookieName + "=" + token, "Content-Type": "application/json"}
	}
	return s, signedIn("alice", 1), signedIn("bob", 2), map[string]string{"Content-Type": "application/json"}
}

func decode[T any](t *testing.T, body io.Reader) T {
	t.Helper()
	var v T
	require.NoError(t, json.NewDecoder(body).Decode(&v))
	return v
}

func createSnippet(t *testing.T, s *Server, headers map[string]string, jsonBody string) string {
	t.Helper()
	rr := s.do(http.MethodPost, "/api/snippets", bytes.NewBufferString(jsonBody), headers)
	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	return decode[map[string]any](t, rr.Body)["id"].(string)
}

func TestShareAPI(t *testing.T) {
	s, alice, bob, anonymous := shareTestServer(t)
	id := createSnippet(t, s, alice, `{"name":"fib","code":"def fib(n): ...","description":"fast"}`)
	sharePath := "/api/snippets/" + id + "/share"

	// Others can't share alice's snippet, and learn nothing about it.
	assert.Equal(t, http.StatusNotFound, s.do(http.MethodPost, sharePath, nil, bob).Code)
	assert.Equal(t, http.StatusNotFound, s.do(http.MethodPost, sharePath, nil, anonymous).Code)

	rr := s.do(http.MethodPost, sharePath, nil, alice)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	share := decode[map[string]string](t, rr.Body)
	slug := share["shareId"]
	assert.Len(t, slug, 12)
	assert.Equal(t, "https://play.example.dev/s/"+slug, share["url"])
	assert.Equal(t, "https://play.example.dev/embed/"+slug, share["embedUrl"])

	// The owner sees the share id on the snippet itself.
	rr = s.do(http.MethodGet, "/api/snippets/"+id, nil, alice)
	assert.Equal(t, slug, decode[map[string]any](t, rr.Body)["shareId"])

	t.Run("anyone can read the shared snippet, without private fields", func(t *testing.T) {
		rr := s.do(http.MethodGet, "/api/shared/"+slug, nil, nil)
		require.Equal(t, http.StatusOK, rr.Code)
		got := decode[map[string]any](t, rr.Body)
		assert.Equal(t, "fib", got["name"])
		assert.Equal(t, "def fib(n): ...", got["code"])
		assert.Equal(t, "alice", got["author"].(map[string]any)["login"])
		for _, private := range []string{"id", "userId", "user_id"} {
			assert.NotContains(t, got, private)
		}
	})

	t.Run("unknown and malformed slugs are not found", func(t *testing.T) {
		for _, path := range []string{"/api/shared/AAAAAAAAAAAA", "/api/shared/nope", "/api/shared/" + id} {
			assert.Equal(t, http.StatusNotFound, s.do(http.MethodGet, path, nil, nil).Code, path)
		}
	})

	t.Run("only the owner can unshare", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound, s.do(http.MethodDelete, sharePath, nil, bob).Code)
		assert.Equal(t, http.StatusOK, s.do(http.MethodGet, "/api/shared/"+slug, nil, nil).Code)

		assert.Equal(t, http.StatusNoContent, s.do(http.MethodDelete, sharePath, nil, alice).Code)
		assert.Equal(t, http.StatusNotFound, s.do(http.MethodGet, "/api/shared/"+slug, nil, nil).Code)
	})

	t.Run("snippets saved without an account can't be shared", func(t *testing.T) {
		unowned := createSnippet(t, s, anonymous, `{"name":"anon","code":"x"}`)
		rr := s.do(http.MethodPost, "/api/snippets/"+unowned+"/share", nil, anonymous)
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Equal(t, "forbidden", decode[map[string]string](t, rr.Body)["error"])
	})
}
