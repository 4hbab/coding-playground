package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sakif/coding-playground/internal/apperror"
	"github.com/sakif/coding-playground/internal/model"
	"github.com/sakif/coding-playground/internal/repository"
)

var _ repository.SessionRepository = (*DB)(nil)

// Times are stored in UTC so comparisons in SQL (expires_at < ?) are consistent.

func (db *DB) CreateSession(ctx context.Context, s *model.Session) error {
	_, err := db.conn.ExecContext(ctx,
		`INSERT INTO sessions (id, family_id, user_id, token_hash, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		s.ID, s.FamilyID, s.UserID, s.TokenHash, s.CreatedAt.UTC(), s.ExpiresAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("sqlite: creating session: %w", err)
	}
	return nil
}

func (db *DB) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*model.Session, error) {
	var s model.Session
	var usedAt, revokedAt sql.NullTime
	err := db.conn.QueryRowContext(ctx,
		`SELECT id, family_id, user_id, token_hash, created_at, expires_at, used_at, revoked_at
		 FROM sessions WHERE token_hash = ?`,
		tokenHash,
	).Scan(&s.ID, &s.FamilyID, &s.UserID, &s.TokenHash, &s.CreatedAt, &s.ExpiresAt, &usedAt, &revokedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperror.NotFound("session", "(token)")
		}
		return nil, fmt.Errorf("sqlite: getting session: %w", err)
	}
	if usedAt.Valid {
		s.UsedAt = &usedAt.Time
	}
	if revokedAt.Valid {
		s.RevokedAt = &revokedAt.Time
	}
	return &s, nil
}

func (db *DB) MarkSessionUsed(ctx context.Context, id string, at time.Time) (bool, error) {
	result, err := db.conn.ExecContext(ctx,
		`UPDATE sessions SET used_at = ?
		 WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL`,
		at.UTC(), id,
	)
	if err != nil {
		return false, fmt.Errorf("sqlite: marking session used: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("sqlite: checking rows affected: %w", err)
	}
	return n == 1, nil
}

func (db *DB) RevokeSessionFamily(ctx context.Context, familyID string, at time.Time) error {
	_, err := db.conn.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE family_id = ? AND revoked_at IS NULL`,
		at.UTC(), familyID,
	)
	if err != nil {
		return fmt.Errorf("sqlite: revoking session family: %w", err)
	}
	return nil
}

func (db *DB) DeleteExpiredSessions(ctx context.Context, before time.Time) (int64, error) {
	result, err := db.conn.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("sqlite: deleting expired sessions: %w", err)
	}
	return result.RowsAffected()
}
