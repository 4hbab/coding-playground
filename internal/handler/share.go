package handler

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/sakif/coding-playground/internal/service"
)

// ShareHandler serves public share links: the owner's API to share and unshare
// a snippet, and the public read API (and, later, pages) behind /s/{shareId}.
type ShareHandler struct {
	service   *service.SnippetService
	publicURL string // e.g. https://pyplayground.example.workers.dev, no trailing slash
	logger    *slog.Logger
}

// NewShareHandler creates a ShareHandler. publicURL is the address visitors use;
// it is needed to build absolute links.
func NewShareHandler(svc *service.SnippetService, publicURL string, logger *slog.Logger) *ShareHandler {
	return &ShareHandler{
		service:   svc,
		publicURL: strings.TrimSuffix(publicURL, "/"),
		logger:    logger,
	}
}

// ShareResponse is returned when a snippet is shared.
type ShareResponse struct {
	ShareID  string `json:"shareId"`
	URL      string `json:"url"`
	EmbedURL string `json:"embedUrl"`
}

// SharePath is the public page of a shared snippet; EmbedPath its iframe version.
func SharePath(shareID string) string { return "/s/" + shareID }
func EmbedPath(shareID string) string { return "/embed/" + shareID }

// HandleShare gives a snippet a public link (or returns the existing one).
//
// HTTP: POST /api/snippets/{id}/share → 200 {"shareId", "url", "embedUrl"}
func (h *ShareHandler) HandleShare(w http.ResponseWriter, r *http.Request) {
	snippet, err := h.service.Share(r.Context(), r.PathValue("id"), callerID(r))
	if err != nil {
		writeError(w, err)
		return
	}
	shareID := *snippet.ShareID
	writeJSON(w, http.StatusOK, ShareResponse{
		ShareID:  shareID,
		URL:      h.publicURL + SharePath(shareID),
		EmbedURL: h.publicURL + EmbedPath(shareID),
	})
}

// HandleUnshare removes a snippet's public link.
//
// HTTP: DELETE /api/snippets/{id}/share → 204
func (h *ShareHandler) HandleUnshare(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Unshare(r.Context(), r.PathValue("id"), callerID(r)); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleGetShared returns the public view of a shared snippet. No sign-in needed.
//
// HTTP: GET /api/shared/{shareId} → 200 SharedSnippet · 404
func (h *ShareHandler) HandleGetShared(w http.ResponseWriter, r *http.Request) {
	shared, err := h.service.GetShared(r.Context(), r.PathValue("shareId"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, shared)
}
