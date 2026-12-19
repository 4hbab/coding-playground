package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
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

// shareSnippet shares a snippet as its owner and returns the share ID.
func shareSnippet(t *testing.T, s *Server, owner map[string]string, id string) string {
	t.Helper()
	rr := s.do(http.MethodPost, "/api/snippets/"+id+"/share", nil, owner)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	return decode[map[string]string](t, rr.Body)["shareId"]
}

func TestSharePage(t *testing.T) {
	s, alice, _, _ := shareTestServer(t)

	t.Run("renders the snippet with a preview card", func(t *testing.T) {
		id := createSnippet(t, s, alice, `{"name":"Fibonacci","code":"def fib(n):\n    return n","description":"Fast fib"}`)
		slug := shareSnippet(t, s, alice, id)

		rr := s.do(http.MethodGet, "/s/"+slug, nil, nil)
		require.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "text/html; charset=utf-8", rr.Header().Get("Content-Type"))
		page := rr.Body.String()

		assert.Contains(t, page, "<title>Fibonacci — PyPlayground</title>")
		assert.Contains(t, page, `<meta property="og:title" content="Fibonacci">`)
		assert.Contains(t, page, `<meta property="og:description" content="Fast fib">`)
		assert.Contains(t, page, `<meta property="og:url" content="https://play.example.dev/s/`+slug+`">`)
		assert.Contains(t, page, `<meta property="og:image" content="https://play.example.dev/static/img/og-image.png">`)
		assert.Contains(t, page, `<meta name="robots" content="noindex">`)
		assert.Contains(t, page, "def fib(n):\n    return n", "code is in the page for readers without JavaScript")
		assert.Contains(t, page, "by <strong>alice</strong>")
		assert.Contains(t, page, `href="/?fork=`+slug+`"`)
		assert.NotContains(t, page, id, "the internal snippet ID must not leak")
		assert.NotContains(t, page, "ZgotmplZ", "a value was rejected by the template escaper")
		assert.NotContains(t, page, "app.js", "the playground's scripts aren't loaded here")
		assert.NotContains(t, page, `id="shortcuts-btn"`)
	})

	t.Run("snippet content is escaped", func(t *testing.T) {
		evil := `</pre><script>alert(1)</script><img src=x onerror=alert(2)>`
		body, err := json.Marshal(map[string]string{"name": evil, "code": evil, "description": `"><script>alert(3)</script>`})
		require.NoError(t, err)
		slug := shareSnippet(t, s, alice, createSnippet(t, s, alice, string(body)))

		page := s.do(http.MethodGet, "/s/"+slug, nil, nil).Body.String()
		assert.NotContains(t, page, "<script>alert")
		assert.NotContains(t, page, "<img src=x")
		assert.Contains(t, page, "&lt;/pre&gt;&lt;script&gt;alert(1)&lt;/script&gt;")
	})

	t.Run("without a description, the preview uses the start of the code", func(t *testing.T) {
		long := strings.Repeat("x = 1\n", 100)
		body, _ := json.Marshal(map[string]string{"name": "long", "code": long})
		slug := shareSnippet(t, s, alice, createSnippet(t, s, alice, string(body)))

		page := s.do(http.MethodGet, "/s/"+slug, nil, nil).Body.String()
		assert.Contains(t, page, `<meta property="og:description" content="x = 1 x = 1 x = 1`)
		assert.Contains(t, page, `…">`)
	})

	t.Run("unknown, malformed and revoked links get a 404 page", func(t *testing.T) {
		id := createSnippet(t, s, alice, `{"name":"gone","code":"x"}`)
		slug := shareSnippet(t, s, alice, id)
		require.Equal(t, http.StatusNoContent, s.do(http.MethodDelete, "/api/snippets/"+id+"/share", nil, alice).Code)

		for _, path := range []string{"/s/" + slug, "/s/AAAAAAAAAAAA", "/s/bad"} {
			rr := s.do(http.MethodGet, path, nil, nil)
			assert.Equal(t, http.StatusNotFound, rr.Code, path)
			assert.Contains(t, rr.Body.String(), "This link doesn't work", path)
			assert.NotContains(t, rr.Body.String(), "og:title", path)
		}
	})

	t.Run("the share page keeps the strict security headers", func(t *testing.T) {
		slug := shareSnippet(t, s, alice, createSnippet(t, s, alice, `{"name":"csp","code":"x"}`))
		rr := s.do(http.MethodGet, "/s/"+slug, nil, nil)
		assert.Contains(t, rr.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
		assert.Equal(t, "DENY", rr.Header().Get("X-Frame-Options"))
	})
}

func TestEmbed(t *testing.T) {
	s, alice, _, _ := shareTestServer(t)
	slug := shareSnippet(t, s, alice, createSnippet(t, s, alice, `{"name":"Embedded <b>","code":"print('</pre><script>x</script>')"}`))

	t.Run("any site may frame the embed", func(t *testing.T) {
		rr := s.do(http.MethodGet, "/embed/"+slug, nil, nil)
		require.Equal(t, http.StatusOK, rr.Code)
		csp := rr.Header().Get("Content-Security-Policy")
		assert.Contains(t, csp, "frame-ancestors *")
		assert.Contains(t, csp, "default-src 'none'", "the rest of the policy still applies")
		assert.Empty(t, rr.Header().Get("X-Frame-Options"))

		page := rr.Body.String()
		assert.Contains(t, page, `data-theme="dark"`)
		assert.Contains(t, page, `href="https://play.example.dev/s/`+slug+`" target="_blank"`)
		assert.Contains(t, page, "Embedded &lt;b&gt;")
		assert.NotContains(t, page, "<script>x</script>")
		assert.NotContains(t, page, "ZgotmplZ")
	})

	t.Run("the embedding site can pick the theme, and nothing else", func(t *testing.T) {
		assert.Contains(t, s.do(http.MethodGet, "/embed/"+slug+"?theme=light", nil, nil).Body.String(), `data-theme="light"`)
		page := s.do(http.MethodGet, "/embed/"+slug+`?theme="><script>`, nil, nil).Body.String()
		assert.Contains(t, page, `data-theme="dark"`)
		assert.NotContains(t, page, `"><script>`)
	})

	t.Run("dead links get a framable 404", func(t *testing.T) {
		rr := s.do(http.MethodGet, "/embed/AAAAAAAAAAAA", nil, nil)
		assert.Equal(t, http.StatusNotFound, rr.Code)
		assert.Contains(t, rr.Body.String(), "This snippet isn't available")
		assert.Contains(t, rr.Header().Get("Content-Security-Policy"), "frame-ancestors *")
	})

	t.Run("no other page may be framed", func(t *testing.T) {
		for _, path := range []string{"/", "/s/" + slug, "/api/shared/" + slug, "/healthz"} {
			rr := s.do(http.MethodGet, path, nil, nil)
			assert.Contains(t, rr.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'", path)
			assert.Equal(t, "DENY", rr.Header().Get("X-Frame-Options"), path)
		}
	})
}
