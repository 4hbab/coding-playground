package middleware

import "net/http"

// Revalidate makes browsers check with the server before reusing a cached copy
// (Cache-Control: no-cache). Without it, browsers guess how long static files stay
// fresh, so after a deploy a visitor can get the new HTML with old JavaScript, and
// new buttons silently do nothing.
//
// The check is cheap: http.FileServer sends Last-Modified and answers a matching
// If-Modified-Since with 304 Not Modified and no body.
func Revalidate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}
