package repository

import (
	"context"
	"time"

	"github.com/sakif/coding-playground/internal/model"
)

type ListOptions struct {
	Limit  int
	Offset int
	// OwnerID limits the list to one user's snippets.
	// Empty means the snippets saved without an account.
	OwnerID string
}

type SnippetRepository interface {
	Create(ctx context.Context, snippet *model.Snippet) error
	GetByID(ctx context.Context, id string) (*model.Snippet, error)
	List(ctx context.Context, opts ListOptions) ([]model.Snippet, error)
	Update(ctx context.Context, snippet *model.Snippet) error
	Delete(ctx context.Context, id string) error

	// SetShareID sets a snippet's public link slug, or clears it when shareID is nil.
	// Returns a conflict error if another snippet already uses the slug.
	SetShareID(ctx context.Context, id string, shareID *string) error
	// GetByShareID returns the public view of the snippet shared under shareID.
	GetByShareID(ctx context.Context, shareID string) (*model.SharedSnippet, error)
}

// UserRepository manages user persistence (backed by SQLite).
type UserRepository interface {
	// Upsert creates a new user or updates an existing one (matched by GitHub ID).
	Upsert(ctx context.Context, user *model.User) error
	// GetUserByID retrieves a user by internal ID.
	GetUserByID(ctx context.Context, id string) (*model.User, error)
}

// SessionRepository stores refresh tokens (see model.Session).
type SessionRepository interface {
	CreateSession(ctx context.Context, session *model.Session) error
	// GetSessionByTokenHash returns the session with this token hash, or a not-found error.
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (*model.Session, error)
	// MarkSessionUsed records that a token was swapped for a new one. It succeeds
	// (returns true) only for a token that is not used or revoked yet, so two
	// requests racing with the same token can't both swap it.
	MarkSessionUsed(ctx context.Context, id string, at time.Time) (bool, error)
	// RevokeSessionFamily ends a sign-in: every token in the family stops working.
	RevokeSessionFamily(ctx context.Context, familyID string, at time.Time) error
	// DeleteExpiredSessions removes tokens that expired before the given time.
	DeleteExpiredSessions(ctx context.Context, before time.Time) (int64, error)
}
