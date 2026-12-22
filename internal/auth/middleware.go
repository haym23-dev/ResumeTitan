package auth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"resumetitan/internal/db/sqlcgen"
	"resumetitan/internal/httpx"
)

// userIDKey is the private context key carrying the authenticated user's ID.
type userIDKey struct{}

// UserIDFromContext returns the authenticated user's ID, when the request
// carries a valid session. Handlers must take the owner from here, never from
// the request body or query.
func UserIDFromContext(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(userIDKey{}).(int64)
	return id, ok
}

// SessionMiddleware resolves the session cookie (when present) to a user ID in
// the request context. Requests without a valid session pass through
// unauthenticated, so public routes keep working. It is cheap for cookie-less
// requests, so it can wrap the whole API.
func (s *Service) SessionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := sessionTokenFromRequest(r)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}

		userID, err := s.resolveSession(r.Context(), token)
		if err != nil {
			// Never fail a request over session resolution; treat as anonymous.
			slog.Error("resolve session", "err", err)
			next.ServeHTTP(w, r)
			return
		}
		if userID == 0 {
			next.ServeHTTP(w, r)
			return
		}

		ctx := context.WithValue(r.Context(), userIDKey{}, userID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireUser rejects a request without an authenticated session with a 401.
// Compose it after SessionMiddleware.
func (s *Service) RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserIDFromContext(r.Context()); !ok {
			httpx.WriteError(w, httpx.Unauthorized("authentication required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// resolveSession looks up token and returns the user ID, extending the sliding
// expiry when it is due. A missing or expired session returns (0, nil).
func (s *Service) resolveSession(ctx context.Context, token string) (int64, error) {
	tokenHash := hashToken(token)

	session, err := s.DB.ReaderQueries().GetSessionByTokenHash(ctx, tokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	s.touchSession(ctx, tokenHash, session.ExpiresAt)
	return session.UserID, nil
}

// touchSession extends the session's expiry to now+SessionTTL, but at most
// once per touchInterval so a busy client does not write on every request.
func (s *Service) touchSession(ctx context.Context, tokenHash []byte, expiresAt int64) {
	now := s.now()
	if expiresAt-now.Unix() > int64((s.SessionTTL - s.touchInterval).Seconds()) {
		return
	}
	if err := s.DB.WriterQueries().UpdateSessionExpiry(ctx, sqlcgen.UpdateSessionExpiryParams{
		ExpiresAt: now.Add(s.SessionTTL).Unix(),
		TokenHash: tokenHash,
	}); err != nil {
		slog.Error("extend session", "err", err)
	}
}

// StartSessionCleanup deletes expired sessions now and then hourly until ctx is
// done. It returns immediately; the loop runs in a goroutine.
func (s *Service) StartSessionCleanup(ctx context.Context) {
	go func() {
		s.cleanupSessions(ctx)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.cleanupSessions(ctx)
			}
		}
	}()
}

func (s *Service) cleanupSessions(ctx context.Context) {
	if err := s.DB.WriterQueries().DeleteExpiredSessions(ctx); err != nil {
		slog.Error("cleanup expired sessions", "err", err)
	}
}
