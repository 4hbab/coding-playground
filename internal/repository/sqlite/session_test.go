package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sakif/coding-playground/internal/apperror"
	"github.com/sakif/coding-playground/internal/model"
)

func newSession(id, family, hash string, created time.Time, ttl time.Duration) *model.Session {
	return &model.Session{
		ID: id, FamilyID: family, UserID: "user-alice", TokenHash: hash,
		CreatedAt: created, ExpiresAt: created.Add(ttl),
	}
}

func TestSessions(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	s1 := newSession("s1", "fam-a", "hash-1", now, time.Hour)
	if err := db.CreateSession(ctx, s1); err != nil {
		t.Fatalf("CreateSession() error: %v", err)
	}

	t.Run("read back by token hash", func(t *testing.T) {
		got, err := db.GetSessionByTokenHash(ctx, "hash-1")
		if err != nil {
			t.Fatalf("GetSessionByTokenHash() error: %v", err)
		}
		if got.ID != "s1" || got.FamilyID != "fam-a" || got.UserID != "user-alice" || got.UsedAt != nil || got.RevokedAt != nil {
			t.Errorf("got %+v", got)
		}
		if !got.ExpiresAt.Equal(now.Add(time.Hour)) {
			t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, now.Add(time.Hour))
		}
	})

	t.Run("unknown hash is not found", func(t *testing.T) {
		if _, err := db.GetSessionByTokenHash(ctx, "nope"); !errors.Is(err, apperror.ErrNotFound) {
			t.Errorf("error = %v, want not found", err)
		}
	})

	t.Run("token hashes are unique", func(t *testing.T) {
		if err := db.CreateSession(ctx, newSession("dup", "fam-x", "hash-1", now, time.Hour)); err == nil {
			t.Error("CreateSession() with a duplicate hash succeeded")
		}
	})

	t.Run("only the first of two racing uses wins", func(t *testing.T) {
		first, err := db.MarkSessionUsed(ctx, "s1", now)
		if err != nil || !first {
			t.Fatalf("first MarkSessionUsed() = %v, %v; want true", first, err)
		}
		second, err := db.MarkSessionUsed(ctx, "s1", now)
		if err != nil || second {
			t.Errorf("second MarkSessionUsed() = %v, %v; want false", second, err)
		}
		got, _ := db.GetSessionByTokenHash(ctx, "hash-1")
		if got.UsedAt == nil {
			t.Error("UsedAt not set")
		}
	})

	t.Run("revoking a family ends every token in it, and only that family", func(t *testing.T) {
		_ = db.CreateSession(ctx, newSession("s2", "fam-a", "hash-2", now, time.Hour))
		_ = db.CreateSession(ctx, newSession("other", "fam-b", "hash-other", now, time.Hour))

		if err := db.RevokeSessionFamily(ctx, "fam-a", now); err != nil {
			t.Fatalf("RevokeSessionFamily() error: %v", err)
		}
		for _, hash := range []string{"hash-1", "hash-2"} {
			got, _ := db.GetSessionByTokenHash(ctx, hash)
			if got.RevokedAt == nil {
				t.Errorf("%s not revoked", hash)
			}
		}
		if got, _ := db.GetSessionByTokenHash(ctx, "hash-other"); got.RevokedAt != nil {
			t.Error("another family was revoked")
		}
		if ok, _ := db.MarkSessionUsed(ctx, "s2", now); ok {
			t.Error("a revoked token could still be marked used")
		}
	})

	t.Run("expired tokens are deleted, others kept", func(t *testing.T) {
		_ = db.CreateSession(ctx, newSession("old", "fam-c", "hash-old", now.Add(-48*time.Hour), time.Hour))
		n, err := db.DeleteExpiredSessions(ctx, now)
		if err != nil || n != 1 {
			t.Fatalf("DeleteExpiredSessions() = %d, %v; want 1", n, err)
		}
		if _, err := db.GetSessionByTokenHash(ctx, "hash-old"); !errors.Is(err, apperror.ErrNotFound) {
			t.Error("expired session still there")
		}
		if _, err := db.GetSessionByTokenHash(ctx, "hash-other"); err != nil {
			t.Errorf("unexpired session deleted: %v", err)
		}
	})
}
