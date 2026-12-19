package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/sakif/coding-playground/internal/apperror"
	"github.com/sakif/coding-playground/internal/model"
	"github.com/sakif/coding-playground/internal/repository"
)

func TestShareID(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	alice := &model.User{ID: "user-alice", GitHubID: 1, Login: "alice", AvatarURL: "https://avatars.githubusercontent.com/u/1"}
	if err := db.Upsert(ctx, alice); err != nil {
		t.Fatalf("Upsert() error: %v", err)
	}
	owned := &model.Snippet{Name: "fib", Code: "def fib(n): ...", Description: "fast", UserID: &alice.ID}
	if err := db.Create(ctx, owned); err != nil {
		t.Fatalf("Create() error: %v", err)
	}
	other := createTestSnippet(t, db, "other", "x")

	slug := "AbC123xYz789"

	t.Run("a new snippet isn't shared", func(t *testing.T) {
		got, _ := db.GetByID(ctx, owned.ID)
		if got.ShareID != nil {
			t.Errorf("ShareID = %q, want nil", *got.ShareID)
		}
	})

	t.Run("set and read back by share id, with the author", func(t *testing.T) {
		if err := db.SetShareID(ctx, owned.ID, &slug); err != nil {
			t.Fatalf("SetShareID() error: %v", err)
		}
		got, err := db.GetByID(ctx, owned.ID)
		if err != nil || got.ShareID == nil || *got.ShareID != slug {
			t.Fatalf("GetByID() ShareID = %v, err %v; want %q", got.ShareID, err, slug)
		}

		shared, err := db.GetByShareID(ctx, slug)
		if err != nil {
			t.Fatalf("GetByShareID() error: %v", err)
		}
		if shared.Name != "fib" || shared.Code != "def fib(n): ..." || shared.Description != "fast" {
			t.Errorf("GetByShareID() = %+v", shared)
		}
		if shared.Author == nil || shared.Author.Login != "alice" || shared.Author.AvatarURL != alice.AvatarURL {
			t.Errorf("Author = %+v, want alice", shared.Author)
		}
	})

	t.Run("list includes the share id", func(t *testing.T) {
		list, _ := db.List(ctx, repository.ListOptions{OwnerID: alice.ID})
		if len(list) != 1 || list[0].ShareID == nil || *list[0].ShareID != slug {
			t.Errorf("List() = %+v", list)
		}
	})

	t.Run("updating keeps the share id", func(t *testing.T) {
		owned.Code = "v2"
		if err := db.Update(ctx, owned); err != nil {
			t.Fatalf("Update() error: %v", err)
		}
		shared, err := db.GetByShareID(ctx, slug)
		if err != nil || shared.Code != "v2" {
			t.Errorf("after update: %+v, %v", shared, err)
		}
	})

	t.Run("a slug can't be used twice", func(t *testing.T) {
		err := db.SetShareID(ctx, other.ID, &slug)
		if !errors.Is(err, apperror.ErrConflict) {
			t.Errorf("SetShareID(duplicate) error = %v, want conflict", err)
		}
	})

	t.Run("many snippets can be unshared at once", func(t *testing.T) {
		third := createTestSnippet(t, db, "third", "z")
		if err := db.SetShareID(ctx, third.ID, nil); err != nil {
			t.Errorf("SetShareID(nil) error: %v", err)
		}
	})

	t.Run("unowned snippets read back without an author", func(t *testing.T) {
		otherSlug := "OtherSlug123"
		if err := db.SetShareID(ctx, other.ID, &otherSlug); err != nil {
			t.Fatalf("SetShareID() error: %v", err)
		}
		shared, err := db.GetByShareID(ctx, otherSlug)
		if err != nil || shared.Author != nil {
			t.Errorf("GetByShareID() = %+v, %v; want no author", shared, err)
		}
	})

	t.Run("clearing the share id breaks the link", func(t *testing.T) {
		if err := db.SetShareID(ctx, owned.ID, nil); err != nil {
			t.Fatalf("SetShareID(nil) error: %v", err)
		}
		if _, err := db.GetByShareID(ctx, slug); !errors.Is(err, apperror.ErrNotFound) {
			t.Errorf("GetByShareID() after clear error = %v, want not found", err)
		}
	})

	t.Run("missing snippet", func(t *testing.T) {
		if err := db.SetShareID(ctx, "missing", &slug); !errors.Is(err, apperror.ErrNotFound) {
			t.Errorf("SetShareID(missing) error = %v, want not found", err)
		}
	})
}

// TestMigrate_AddsShareColumns opens a database made before share links existed
// and checks that its snippets survive and can be shared.
func TestMigrate_AddsShareColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`
		CREATE TABLE snippets (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, code TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '', user_id TEXT,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
		INSERT INTO snippets (id, name, code) VALUES ('old-1', 'kept', 'print(1)');
	`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	for i := 0; i < 2; i++ { // migrating twice must be harmless
		db, err := New(path)
		if err != nil {
			t.Fatalf("New() run %d error: %v", i, err)
		}
		got, err := db.GetByID(context.Background(), "old-1")
		if err != nil || got.Name != "kept" {
			t.Fatalf("old snippet after migration = %+v, %v", got, err)
		}
		slug := "Migrated1234"
		if i == 0 {
			if got.ShareID != nil {
				t.Fatalf("old snippet is shared after migration: %q", *got.ShareID)
			}
			if err := db.SetShareID(context.Background(), "old-1", &slug); err != nil {
				t.Fatalf("SetShareID() error: %v", err)
			}
		} else if got.ShareID == nil || *got.ShareID != slug {
			t.Fatalf("share id lost on reopening: %v", got.ShareID)
		}
		_ = db.Close()
	}
}
