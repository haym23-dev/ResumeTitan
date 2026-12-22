package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"resumetitan/internal/db/sqlcgen"
	"resumetitan/internal/httpx"
)

// purposeReset is the email_tokens.purpose of a password-reset link. The column
// carries a CHECK constraint, so this must match the migration exactly.
const purposeReset = "reset"

// resetTokenTTL is how long a reset link works for.
const resetTokenTTL = time.Hour

// ErrInvalidToken is returned for a reset link that is unknown, expired or
// already used. One error covers all three: the caller learns only that the
// link does not work.
var ErrInvalidToken = errors.New("auth: invalid or expired link")

// RequestPasswordReset emails a reset link when email belongs to an account,
// and does nothing at all when it does not. It never reports failure: a caller
// cannot distinguish a registered address, an unregistered one, and a relay
// that refused the message, so the endpoint behind it cannot be used to probe
// which addresses exist. Failures are logged instead.
func (s *Service) RequestPasswordReset(ctx context.Context, email string) {
	if err := s.requestPasswordReset(ctx, email); err != nil {
		slog.Error("password reset request", "err", err, "request_id", httpx.GetRequestId(ctx))
	}
}

func (s *Service) requestPasswordReset(ctx context.Context, email string) error {
	user, err := s.DB.ReaderQueries().GetUserByEmail(ctx, NormalizeEmail(email))
	if errors.Is(err, sql.ErrNoRows) {
		return nil // No account, so nothing to send and nothing to say.
	}
	if err != nil {
		return fmt.Errorf("look up email: %w", err)
	}

	token, tokenHash, err := newToken()
	if err != nil {
		return err
	}

	// One live link at a time: asking again retires the previous link, so an
	// older email cannot be replayed later.
	if err := s.DB.WriterQueries().DeleteEmailTokensByPurpose(ctx, sqlcgen.DeleteEmailTokensByPurposeParams{
		UserID:  user.ID,
		Purpose: purposeReset,
	}); err != nil {
		return fmt.Errorf("retire previous reset tokens: %w", err)
	}
	if err := s.DB.WriterQueries().CreateEmailToken(ctx, sqlcgen.CreateEmailTokenParams{
		TokenHash: tokenHash,
		UserID:    user.ID,
		Purpose:   purposeReset,
		ExpiresAt: s.now().Add(resetTokenTTL).Unix(),
	}); err != nil {
		return fmt.Errorf("create reset token: %w", err)
	}

	msg, err := s.renderer.Reset(user.Email, token)
	if err != nil {
		return err
	}
	if err := s.mailer.Send(ctx, msg); err != nil {
		return fmt.Errorf("send reset email: %w", err)
	}
	return nil
}

// ConfirmPasswordReset sets password from a reset link and revokes every
// session for its owner. The link is claimed up front, so a link works once even
// if a later step fails.
func (s *Service) ConfirmPasswordReset(ctx context.Context, token, password string) error {
	// Hash first: it is the only step that can fail without having spent the
	// link, and a caller who mistyped the password keeps their link.
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}

	// ClaimEmailToken deletes and returns in one statement, so two callers
	// racing the same link cannot both win.
	userID, err := s.DB.WriterQueries().ClaimEmailToken(ctx, sqlcgen.ClaimEmailTokenParams{
		TokenHash: hashToken(token),
		Purpose:   purposeReset,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return fmt.Errorf("claim reset token: %w", err)
	}

	if err := s.DB.WriterQueries().UpdateUserPassword(ctx, sqlcgen.UpdateUserPasswordParams{
		PasswordHash: &hash,
		ID:           userID,
	}); err != nil {
		return fmt.Errorf("set password: %w", err)
	}

	// A reset closes every session, including any an attacker opened with the
	// password that was just replaced.
	if err := s.DB.WriterQueries().DeleteSessionsForUser(ctx, userID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	return nil
}
