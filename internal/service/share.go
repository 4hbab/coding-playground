package service

// SHARE LINKS:
// A signed-in user can publish one of their snippets at /s/{shareId}. The share ID
// is a separate random slug, not the snippet's ID, for two reasons:
//   - Snippet IDs are xids (time + machine + process + counter), so they can be
//     guessed from one another. A public link must not reveal or predict other IDs.
//   - The owner can revoke a link (and later make a new one) without the snippet
//     itself changing.
//
// Links show the snippet as it is now ("live"), not a copy from when it was shared.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"

	"github.com/sakif/coding-playground/internal/apperror"
	"github.com/sakif/coding-playground/internal/model"
)

const (
	// ShareIDLength is the length of a share slug. 62^12 ≈ 3.2e21 (about 71 bits),
	// far too many to find links by guessing.
	ShareIDLength = 12
	shareAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	// shareIDAttempts is how many fresh slugs Share tries if one is already taken.
	shareIDAttempts = 3
)

// NewShareID returns a random base62 slug from crypto/rand.
func NewShareID() (string, error) {
	max := big.NewInt(int64(len(shareAlphabet)))
	b := make([]byte, ShareIDLength)
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generating share id: %w", err)
		}
		b[i] = shareAlphabet[n.Int64()]
	}
	return string(b), nil
}

// ValidShareID reports whether s has the shape of a share slug. Anything else can
// be rejected without a database lookup.
func ValidShareID(s string) bool {
	if len(s) != ShareIDLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(shareAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

// ownedByCaller loads a snippet the caller may share or unshare: it must exist,
// be visible to them (else not found, as everywhere else) and have an owner.
func (s *SnippetService) ownedByCaller(ctx context.Context, id, callerID string) (*model.Snippet, error) {
	snippet, err := s.GetByID(ctx, id, callerID)
	if err != nil {
		return nil, err
	}
	// Snippets saved without an account can be edited by every signed-out visitor,
	// so nobody would be in charge of the link (or able to revoke it).
	if snippet.UserID == nil {
		return nil, apperror.Forbidden("sign in and save the snippet to your account to share it")
	}
	return snippet, nil
}

// Share gives a snippet a public link, or returns the one it already has.
// Only the owner can share; anyone else gets not found.
func (s *SnippetService) Share(ctx context.Context, id, callerID string) (*model.Snippet, error) {
	snippet, err := s.ownedByCaller(ctx, id, callerID)
	if err != nil {
		return nil, err
	}
	if snippet.ShareID != nil {
		return snippet, nil // already shared: sharing again keeps the same link
	}

	for attempt := 0; attempt < shareIDAttempts; attempt++ {
		shareID, err := s.newShareID()
		if err != nil {
			return nil, err
		}
		err = s.repo.SetShareID(ctx, snippet.ID, &shareID)
		if errors.Is(err, apperror.ErrConflict) {
			continue // slug taken (vanishingly rare): try another
		}
		if err != nil {
			return nil, fmt.Errorf("sharing snippet: %w", err)
		}
		snippet.ShareID = &shareID
		s.logger.Info("snippet shared", slog.String("id", snippet.ID), slog.String("shareId", shareID))
		return snippet, nil
	}
	return nil, fmt.Errorf("sharing snippet %s: no free share id after %d attempts", snippet.ID, shareIDAttempts)
}

// Unshare removes a snippet's public link; the old URL stops working.
// Unsharing a snippet that isn't shared does nothing.
func (s *SnippetService) Unshare(ctx context.Context, id, callerID string) error {
	snippet, err := s.ownedByCaller(ctx, id, callerID)
	if err != nil {
		return err
	}
	if snippet.ShareID == nil {
		return nil
	}
	if err := s.repo.SetShareID(ctx, snippet.ID, nil); err != nil {
		return fmt.Errorf("unsharing snippet: %w", err)
	}
	s.logger.Info("snippet unshared", slog.String("id", snippet.ID))
	return nil
}

// GetShared returns the public view of a shared snippet. Anyone can call it.
func (s *SnippetService) GetShared(ctx context.Context, shareID string) (*model.SharedSnippet, error) {
	if !ValidShareID(shareID) {
		return nil, apperror.NotFound("shared snippet", shareID)
	}
	return s.repo.GetByShareID(ctx, shareID)
}
