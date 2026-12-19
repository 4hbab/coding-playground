package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sakif/coding-playground/internal/auth"
	sqliteRepo "github.com/sakif/coding-playground/internal/repository/sqlite"
)

// sessionTest runs the service against a real SQLite database and a clock the
// test moves by hand.
type sessionTest struct {
	svc    *SessionService
	tokens *auth.TokenService
	clock  time.Time
}

func newSessionTest(t *testing.T) *sessionTest {
	t.Helper()
	db, err := sqliteRepo.New(filepath.Join(t.TempDir(), "sessions.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	tokens, err := auth.NewTokenService("test-secret-that-is-at-least-32-bytes-long")
	require.NoError(t, err)

	st := &sessionTest{tokens: tokens, clock: time.Now()}
	st.svc = NewSessionService(db, tokens, slog.New(slog.NewTextHandler(io.Discard, nil)))
	st.svc.now = func() time.Time { return st.clock }
	return st
}

func (st *sessionTest) advance(d time.Duration) { st.clock = st.clock.Add(d) }

func TestSessions(t *testing.T) {
	ctx := context.Background()
	const alice = "user-alice"

	t.Run("a sign-in gives a working access token and a refresh token", func(t *testing.T) {
		st := newSessionTest(t)
		tok, err := st.svc.Start(ctx, alice)
		require.NoError(t, err)
		assert.Len(t, tok.RefreshToken, 43)

		claims, err := st.tokens.Validate(tok.AccessToken)
		require.NoError(t, err)
		assert.Equal(t, alice, claims.UserID)
		assert.WithinDuration(t, time.Now().Add(AccessTokenTTL), claims.ExpiresAt.Time, 5*time.Second)
	})

	t.Run("refreshing swaps the refresh token for a new one", func(t *testing.T) {
		st := newSessionTest(t)
		first, _ := st.svc.Start(ctx, alice)

		st.advance(20 * time.Minute)
		second, err := st.svc.Refresh(ctx, first.RefreshToken)
		require.NoError(t, err)
		assert.Equal(t, alice, second.UserID)
		assert.NotEmpty(t, second.AccessToken)
		assert.NotEmpty(t, second.RefreshToken)
		assert.NotEqual(t, first.RefreshToken, second.RefreshToken)

		st.advance(20 * time.Minute)
		third, err := st.svc.Refresh(ctx, second.RefreshToken)
		require.NoError(t, err, "the new token works in turn")
		assert.NotEmpty(t, third.RefreshToken)
	})

	t.Run("each refresh restarts the 30 days", func(t *testing.T) {
		st := newSessionTest(t)
		tok, _ := st.svc.Start(ctx, alice)
		for i := 0; i < 3; i++ { // 75 days in total, never 30 without a refresh
			st.advance(25 * 24 * time.Hour)
			var err error
			tok, err = st.svc.Refresh(ctx, tok.RefreshToken)
			require.NoError(t, err, "refresh %d", i)
		}
	})

	t.Run("an unused sign-in expires", func(t *testing.T) {
		st := newSessionTest(t)
		tok, _ := st.svc.Start(ctx, alice)
		st.advance(RefreshTokenTTL)
		_, err := st.svc.Refresh(ctx, tok.RefreshToken)
		assert.ErrorIs(t, err, ErrSessionEnded)
	})

	t.Run("unknown and empty tokens end nothing and get nothing", func(t *testing.T) {
		st := newSessionTest(t)
		for _, bad := range []string{"", "not-a-real-token"} {
			_, err := st.svc.Refresh(ctx, bad)
			assert.ErrorIs(t, err, ErrSessionEnded, "%q", bad)
			assert.NoError(t, st.svc.End(ctx, bad))
		}
	})

	t.Run("tabs refreshing together: the second gets an access token, no second swap", func(t *testing.T) {
		st := newSessionTest(t)
		tok, _ := st.svc.Start(ctx, alice)

		first, err := st.svc.Refresh(ctx, tok.RefreshToken)
		require.NoError(t, err)

		st.advance(ReuseGracePeriod - time.Second)
		second, err := st.svc.Refresh(ctx, tok.RefreshToken)
		require.NoError(t, err)
		assert.NotEmpty(t, second.AccessToken)
		assert.Empty(t, second.RefreshToken, "the browser keeps the token from the first refresh")

		_, err = st.svc.Refresh(ctx, first.RefreshToken)
		assert.NoError(t, err, "the sign-in is still good")
	})

	t.Run("a reused token ends the whole sign-in", func(t *testing.T) {
		st := newSessionTest(t)
		stolen, _ := st.svc.Start(ctx, alice)
		legit, err := st.svc.Refresh(ctx, stolen.RefreshToken) // the real user refreshes
		require.NoError(t, err)

		st.advance(ReuseGracePeriod + time.Second)
		_, err = st.svc.Refresh(ctx, stolen.RefreshToken) // the copy comes back
		assert.ErrorIs(t, err, ErrSessionEnded)

		_, err = st.svc.Refresh(ctx, legit.RefreshToken)
		assert.ErrorIs(t, err, ErrSessionEnded, "the newer token is revoked too")
	})

	t.Run("signing out ends the sign-in, but not other sign-ins", func(t *testing.T) {
		st := newSessionTest(t)
		laptop, _ := st.svc.Start(ctx, alice)
		phone, _ := st.svc.Start(ctx, alice)
		rotated, err := st.svc.Refresh(ctx, laptop.RefreshToken)
		require.NoError(t, err)

		require.NoError(t, st.svc.End(ctx, rotated.RefreshToken))
		_, err = st.svc.Refresh(ctx, rotated.RefreshToken)
		assert.ErrorIs(t, err, ErrSessionEnded)

		_, err = st.svc.Refresh(ctx, phone.RefreshToken)
		assert.NoError(t, err, "other devices stay signed in")
		assert.NoError(t, st.svc.End(ctx, rotated.RefreshToken), "ending twice is fine")
	})

	t.Run("ErrSessionEnded is the only error for bad tokens", func(t *testing.T) {
		st := newSessionTest(t)
		_, err := st.svc.Refresh(ctx, "x")
		assert.True(t, errors.Is(err, ErrSessionEnded))
	})
}
