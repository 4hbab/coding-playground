package service

// SESSIONS: SHORT ACCESS TOKENS, LONG REFRESH TOKENS
//
// A sign-in gives the browser two cookies:
//   - an access token: a JWT that proves who the user is on every request. It's
//     checked without the database, so it can't be revoked; it lasts only
//     AccessTokenTTL to keep that window small.
//   - a refresh token: 256 random bits, sent only to /auth/*. It is swapped for a
//     new access token (and a new refresh token) when the access token expires.
//     Only its SHA-256 hash is stored, and it can be revoked.
//
// ROTATION AND REUSE DETECTION
// Every refresh replaces the refresh token. A token that was already swapped
// should never come back. If it does, someone else may have a copy (a stolen
// cookie), so the whole sign-in (the token "family") is revoked and both parties
// must sign in again.
//
// One exception: two tabs can refresh at the same moment with the same cookie.
// The first swaps it; the second, arriving within ReuseGracePeriod, gets a new
// access token without another swap (the browser already holds the new refresh
// token from the first response).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/rs/xid"

	"github.com/sakif/coding-playground/internal/apperror"
	"github.com/sakif/coding-playground/internal/auth"
	"github.com/sakif/coding-playground/internal/model"
	"github.com/sakif/coding-playground/internal/repository"
)

const (
	// AccessTokenTTL is how long an access token (JWT) is accepted.
	AccessTokenTTL = 15 * time.Minute
	// RefreshTokenTTL is how long a sign-in lasts without being used. Each refresh
	// starts the period again, so regular visitors stay signed in.
	RefreshTokenTTL = 30 * 24 * time.Hour
	// ReuseGracePeriod is how long after a swap the old refresh token still gets
	// a new access token (for tabs that refreshed at the same moment).
	ReuseGracePeriod = 30 * time.Second
)

// ErrSessionEnded means the refresh token can't be used: unknown, expired,
// revoked, or reused. The user has to sign in again.
var ErrSessionEnded = errors.New("session ended")

// Tokens is what a sign-in or a refresh gives the browser.
type Tokens struct {
	UserID       string
	AccessToken  string
	RefreshToken string // empty when the refresh token wasn't replaced (grace period)
}

// SessionService issues, refreshes and ends sign-in sessions.
type SessionService struct {
	sessions repository.SessionRepository
	tokens   *auth.TokenService
	logger   *slog.Logger
	now      func() time.Time // a field so tests can move the clock
}

func NewSessionService(sessions repository.SessionRepository, tokens *auth.TokenService, logger *slog.Logger) *SessionService {
	return &SessionService{sessions: sessions, tokens: tokens, logger: logger, now: time.Now}
}

// Start begins a new sign-in for a user.
func (s *SessionService) Start(ctx context.Context, userID string) (*Tokens, error) {
	now := s.now()
	// Housekeeping: sign-ins are rare enough to clear out expired tokens here.
	if n, err := s.sessions.DeleteExpiredSessions(ctx, now); err != nil {
		s.logger.Warn("failed to delete expired sessions", slog.String("error", err.Error()))
	} else if n > 0 {
		s.logger.Debug("deleted expired sessions", slog.Int64("count", n))
	}
	return s.issue(ctx, userID, xid.New().String(), now)
}

// issue makes a new refresh token in the family and an access token to go with it.
func (s *SessionService) issue(ctx context.Context, userID, familyID string, now time.Time) (*Tokens, error) {
	refresh, err := newRefreshToken()
	if err != nil {
		return nil, err
	}
	if err := s.sessions.CreateSession(ctx, &model.Session{
		ID:        xid.New().String(),
		FamilyID:  familyID,
		UserID:    userID,
		TokenHash: hashToken(refresh),
		CreatedAt: now,
		ExpiresAt: now.Add(RefreshTokenTTL),
	}); err != nil {
		return nil, fmt.Errorf("storing session: %w", err)
	}
	access, err := s.tokens.GenerateWithDuration(userID, AccessTokenTTL)
	if err != nil {
		return nil, fmt.Errorf("generating access token: %w", err)
	}
	return &Tokens{UserID: userID, AccessToken: access, RefreshToken: refresh}, nil
}

// Refresh swaps a refresh token for new tokens. It returns ErrSessionEnded when
// the user has to sign in again.
func (s *SessionService) Refresh(ctx context.Context, refreshToken string) (*Tokens, error) {
	if refreshToken == "" {
		return nil, ErrSessionEnded
	}
	session, err := s.sessions.GetSessionByTokenHash(ctx, hashToken(refreshToken))
	if errors.Is(err, apperror.ErrNotFound) {
		return nil, ErrSessionEnded
	}
	if err != nil {
		return nil, fmt.Errorf("loading session: %w", err)
	}

	now := s.now()
	if session.RevokedAt != nil || !now.Before(session.ExpiresAt) {
		return nil, ErrSessionEnded
	}

	if session.UsedAt == nil {
		// The normal case: swap this token for a new one. MarkSessionUsed only
		// succeeds once, so a request racing with the same token falls through
		// to the "already used" checks below instead of swapping it twice.
		won, err := s.sessions.MarkSessionUsed(ctx, session.ID, now)
		if err != nil {
			return nil, fmt.Errorf("rotating session: %w", err)
		}
		if won {
			return s.issue(ctx, session.UserID, session.FamilyID, now)
		}
		session.UsedAt = &now
	}

	// Already swapped. Just now: a parallel refresh from another tab.
	if now.Sub(*session.UsedAt) <= ReuseGracePeriod {
		access, err := s.tokens.GenerateWithDuration(session.UserID, AccessTokenTTL)
		if err != nil {
			return nil, fmt.Errorf("generating access token: %w", err)
		}
		return &Tokens{UserID: session.UserID, AccessToken: access}, nil
	}

	// Long ago: this token was copied. End the sign-in everywhere.
	if err := s.sessions.RevokeSessionFamily(ctx, session.FamilyID, now); err != nil {
		return nil, fmt.Errorf("revoking reused session: %w", err)
	}
	s.logger.Warn("refresh token reused; sign-in revoked",
		slog.String("user_id", session.UserID),
		slog.String("family_id", session.FamilyID),
	)
	return nil, ErrSessionEnded
}

// End signs out: every refresh token of this sign-in stops working. Ending an
// unknown or already-ended session is not an error.
func (s *SessionService) End(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	session, err := s.sessions.GetSessionByTokenHash(ctx, hashToken(refreshToken))
	if errors.Is(err, apperror.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("loading session: %w", err)
	}
	return s.sessions.RevokeSessionFamily(ctx, session.FamilyID, s.now())
}

// newRefreshToken returns 32 random bytes, URL-safe base64 (43 characters).
func newRefreshToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating refresh token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken is what the database stores. A fast hash is enough: the token is
// 256 random bits, so there's nothing to guess (unlike a password).
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
