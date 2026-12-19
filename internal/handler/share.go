package handler

import (
	"bytes"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sakif/coding-playground/internal/apperror"
	"github.com/sakif/coding-playground/internal/model"
	"github.com/sakif/coding-playground/internal/service"
)

// ShareHandler serves public share links: the owner's API to share and unshare
// a snippet, and the public read API (and, later, pages) behind /s/{shareId}.
type ShareHandler struct {
	service   *service.SnippetService
	publicURL string // e.g. https://pyplayground.example.workers.dev, no trailing slash
	logger    *slog.Logger
	page      *template.Template // base.html + share.html
	embed     *template.Template // embed.html
}

// NewShareHandler creates a ShareHandler and parses its page templates.
// publicURL is the address visitors use; it is needed to build absolute links.
func NewShareHandler(svc *service.SnippetService, templateDir, publicURL string, assets *Assets, logger *slog.Logger) (*ShareHandler, error) {
	page, err := template.New("").Funcs(assets.FuncMap()).ParseFiles(
		filepath.Join(templateDir, "base.html"),
		filepath.Join(templateDir, "share.html"),
	)
	if err != nil {
		return nil, err
	}
	embed, err := template.New("").Funcs(assets.FuncMap()).ParseFiles(filepath.Join(templateDir, "embed.html"))
	if err != nil {
		return nil, err
	}
	return &ShareHandler{
		service:   svc,
		publicURL: strings.TrimSuffix(publicURL, "/"),
		logger:    logger,
		page:      page,
		embed:     embed,
	}, nil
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

// sharePageData is what share.html renders. Shared is nil for the "link doesn't
// work" page. Title, Description and Playground are read by base.html.
type sharePageData struct {
	Title       string
	Description string // meta description and preview-card text
	Playground  bool
	Shared      *model.SharedSnippet
	URL         string // canonical absolute URL of this page
	ImageURL    string // preview-card image
	Updated     string // e.g. "Dec 19, 2026"
	UpdatedISO  string
}

// previewTextLength caps the preview-card text, in characters. Cards cut
// anything much longer anyway.
const previewTextLength = 200

// previewText is the description shown in link previews: the snippet's own
// description, or else the start of its code.
func previewText(s *model.SharedSnippet) string {
	text := strings.TrimSpace(s.Description)
	if text == "" {
		text = strings.Join(strings.Fields(s.Code), " ") // one line, whitespace collapsed
	}
	if text == "" {
		return "A Python snippet on PyPlayground."
	}
	if utf8.RuneCountInString(text) > previewTextLength {
		text = string([]rune(text)[:previewTextLength-1]) + "…"
	}
	return text
}

// HandleSharePage renders the public page of a shared snippet.
//
// HTTP: GET /s/{shareId} → 200 HTML · 404 HTML ("this link doesn't work")
func (h *ShareHandler) HandleSharePage(w http.ResponseWriter, r *http.Request) {
	shared, err := h.service.GetShared(r.Context(), r.PathValue("shareId"))
	if errors.Is(err, apperror.ErrNotFound) {
		h.render(w, http.StatusNotFound, sharePageData{Title: "Link not found — PyPlayground"})
		return
	}
	if err != nil {
		h.logger.Error("failed to load shared snippet", slog.String("error", err.Error()))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	h.render(w, http.StatusOK, sharePageData{
		Title:       shared.Name + " — PyPlayground",
		Description: previewText(shared),
		Shared:      shared,
		URL:         h.publicURL + SharePath(shared.ShareID),
		ImageURL:    h.publicURL + "/static/img/og-image.png",
		Updated:     shared.UpdatedAt.UTC().Format("Jan 2, 2006"),
		UpdatedISO:  shared.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	})
}

// render executes the page into a buffer first, so a template error becomes a
// clean 500 instead of half a page with a 200 status.
func (h *ShareHandler) render(w http.ResponseWriter, status int, data sharePageData) {
	h.renderTemplate(w, h.page, "base", status, data)
}

func (h *ShareHandler) renderTemplate(w http.ResponseWriter, t *template.Template, name string, status int, data any) {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		h.logger.Error("failed to render share page", slog.String("error", err.Error()))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// embedPageData is what embed.html renders. Shared is nil when the link doesn't work.
type embedPageData struct {
	Title   string
	Theme   string // "dark" or "light", chosen by the embedding site with ?theme=
	Shared  *model.SharedSnippet
	PageURL string // the full shared page, opened in a new tab
}

// HandleEmbed renders a shared snippet for other sites to show in an iframe.
// The route is wrapped in middleware.AllowFraming; nothing on this page signs in
// or changes anything on the server, so framing it is safe.
//
// HTTP: GET /embed/{shareId}[?theme=light] → 200 HTML · 404 HTML
func (h *ShareHandler) HandleEmbed(w http.ResponseWriter, r *http.Request) {
	theme := "dark"
	if r.URL.Query().Get("theme") == "light" {
		theme = "light"
	}

	shared, err := h.service.GetShared(r.Context(), r.PathValue("shareId"))
	if errors.Is(err, apperror.ErrNotFound) {
		h.renderTemplate(w, h.embed, "embed", http.StatusNotFound,
			embedPageData{Title: "Snippet not available — PyPlayground", Theme: theme})
		return
	}
	if err != nil {
		h.logger.Error("failed to load shared snippet", slog.String("error", err.Error()))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	h.renderTemplate(w, h.embed, "embed", http.StatusOK, embedPageData{
		Title:   shared.Name + " — PyPlayground",
		Theme:   theme,
		Shared:  shared,
		PageURL: h.publicURL + SharePath(shared.ShareID),
	})
}
