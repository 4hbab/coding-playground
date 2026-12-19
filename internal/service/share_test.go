package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sakif/coding-playground/internal/apperror"
)

func TestNewShareID(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		id, err := NewShareID()
		require.NoError(t, err)
		require.True(t, ValidShareID(id), "generated %q is not a valid share id", id)
		require.False(t, seen[id], "duplicate share id %q", id)
		seen[id] = true
	}
}

func TestValidShareID(t *testing.T) {
	assert.True(t, ValidShareID("aZ09aZ09aZ09"))
	for _, bad := range []string{"", "short", "aZ09aZ09aZ09x", "aZ09aZ09aZ0-", "aZ09aZ09aZ0/", "../../etc/pa", "aZ09aZ09aZ0é"} {
		assert.False(t, ValidShareID(bad), "%q should be invalid", bad)
	}
}

func TestShare(t *testing.T) {
	const alice, bob = "user-alice", "user-bob"
	ctx := context.Background()

	t.Run("the owner gets a link that serves the snippet", func(t *testing.T) {
		svc, _ := newTestService(t)
		s, _ := svc.Create(ctx, "fib", "def fib(n): ...", "fast", alice)

		shared, err := svc.Share(ctx, s.ID, alice)
		require.NoError(t, err)
		require.NotNil(t, shared.ShareID)
		assert.True(t, ValidShareID(*shared.ShareID))

		public, err := svc.GetShared(ctx, *shared.ShareID)
		require.NoError(t, err)
		assert.Equal(t, "fib", public.Name)
		assert.Equal(t, "def fib(n): ...", public.Code)
	})

	t.Run("sharing again keeps the same link", func(t *testing.T) {
		svc, _ := newTestService(t)
		s, _ := svc.Create(ctx, "fib", "code", "", alice)
		first, err := svc.Share(ctx, s.ID, alice)
		require.NoError(t, err)
		second, err := svc.Share(ctx, s.ID, alice)
		require.NoError(t, err)
		assert.Equal(t, *first.ShareID, *second.ShareID)
	})

	t.Run("the link shows the current code", func(t *testing.T) {
		svc, _ := newTestService(t)
		s, _ := svc.Create(ctx, "fib", "v1", "", alice)
		shared, _ := svc.Share(ctx, s.ID, alice)
		_, err := svc.Update(ctx, s.ID, "", "v2", "", alice)
		require.NoError(t, err)

		public, err := svc.GetShared(ctx, *shared.ShareID)
		require.NoError(t, err)
		assert.Equal(t, "v2", public.Code)
	})

	t.Run("updating keeps the link", func(t *testing.T) {
		svc, _ := newTestService(t)
		s, _ := svc.Create(ctx, "fib", "v1", "", alice)
		shared, _ := svc.Share(ctx, s.ID, alice)
		updated, err := svc.Update(ctx, s.ID, "", "v2", "", alice)
		require.NoError(t, err)
		require.NotNil(t, updated.ShareID)
		assert.Equal(t, *shared.ShareID, *updated.ShareID)
	})

	for _, caller := range []struct{ name, id string }{{"another user", bob}, {"an anonymous visitor", ""}} {
		t.Run(caller.name+" can't share or unshare someone's snippet", func(t *testing.T) {
			svc, repo := newTestService(t)
			s, _ := svc.Create(ctx, "mine", "code", "", alice)

			_, err := svc.Share(ctx, s.ID, caller.id)
			assert.True(t, errors.Is(err, apperror.ErrNotFound), "share: %v", err)
			assert.Nil(t, repo.snippets[s.ID].ShareID)

			shared, err := svc.Share(ctx, s.ID, alice)
			require.NoError(t, err)
			err = svc.Unshare(ctx, s.ID, caller.id)
			assert.True(t, errors.Is(err, apperror.ErrNotFound), "unshare: %v", err)
			assert.Equal(t, *shared.ShareID, *repo.snippets[s.ID].ShareID, "link must survive")
		})
	}

	t.Run("snippets saved without an account can't be shared", func(t *testing.T) {
		svc, repo := newTestService(t)
		s, _ := svc.Create(ctx, "unowned", "code", "", "")
		for _, caller := range []string{"", bob} {
			_, err := svc.Share(ctx, s.ID, caller)
			assert.True(t, errors.Is(err, apperror.ErrForbidden), "caller %q: %v", caller, err)
		}
		assert.Nil(t, repo.snippets[s.ID].ShareID)
	})

	t.Run("unsharing breaks the old link", func(t *testing.T) {
		svc, _ := newTestService(t)
		s, _ := svc.Create(ctx, "fib", "code", "", alice)
		shared, _ := svc.Share(ctx, s.ID, alice)
		old := *shared.ShareID

		require.NoError(t, svc.Unshare(ctx, s.ID, alice))
		_, err := svc.GetShared(ctx, old)
		assert.True(t, errors.Is(err, apperror.ErrNotFound), "%v", err)

		// Sharing again makes a new link; the old one stays dead.
		again, err := svc.Share(ctx, s.ID, alice)
		require.NoError(t, err)
		assert.NotEqual(t, old, *again.ShareID)
	})

	t.Run("unsharing a snippet that isn't shared is fine", func(t *testing.T) {
		svc, _ := newTestService(t)
		s, _ := svc.Create(ctx, "fib", "code", "", alice)
		assert.NoError(t, svc.Unshare(ctx, s.ID, alice))
	})

	t.Run("a taken slug is retried with a new one", func(t *testing.T) {
		svc, _ := newTestService(t)
		a, _ := svc.Create(ctx, "a", "code", "", alice)
		b, _ := svc.Create(ctx, "b", "code", "", alice)

		slugs := []string{"AAAAAAAAAAAA", "AAAAAAAAAAAA", "BBBBBBBBBBBB"}
		svc.newShareID = func() (string, error) {
			next := slugs[0]
			slugs = slugs[1:]
			return next, nil
		}
		_, err := svc.Share(ctx, a.ID, alice)
		require.NoError(t, err)
		shared, err := svc.Share(ctx, b.ID, alice)
		require.NoError(t, err)
		assert.Equal(t, "BBBBBBBBBBBB", *shared.ShareID)
	})

	t.Run("gives up after repeated collisions", func(t *testing.T) {
		svc, _ := newTestService(t)
		a, _ := svc.Create(ctx, "a", "code", "", alice)
		b, _ := svc.Create(ctx, "b", "code", "", alice)
		svc.newShareID = func() (string, error) { return "AAAAAAAAAAAA", nil }

		_, err := svc.Share(ctx, a.ID, alice)
		require.NoError(t, err)
		_, err = svc.Share(ctx, b.ID, alice)
		require.Error(t, err)
		assert.False(t, errors.Is(err, apperror.ErrConflict), "a collision is our problem, not the caller's")
	})

	t.Run("malformed slugs are not found without a lookup", func(t *testing.T) {
		svc, _ := newTestService(t)
		_, err := svc.GetShared(ctx, "nope")
		assert.True(t, errors.Is(err, apperror.ErrNotFound), "%v", err)
	})
}
