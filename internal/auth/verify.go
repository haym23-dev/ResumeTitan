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

// purposeVerify is the email_tokens.purpose of an address-verification link.
// The column carries a CHECK constraint, so this must match the migration.
const purposeVerify = "verify"

// verifyTokenTTL is how long a verification link works for. It is longer than a
// reset link because nothing is at risk while an address stays unconfirmed: the
// account already works, the link only records that the address was reachable.
const verifyTokenTTL = 24 * time.Hour

// SendVerificationEmail emails a link that confirms account's address. It is
// best effort by design — an unconfirmed address never blocks an account — so
// it reports nothing and logs its own failures.
func (s *Service) SendVerificationEmail(ctx context.Context, account Account) {
	if err := s.sendVerificationEmail(ctx, account); err != nil {
		slog.Error("send verification email", "err", err, "user_id", account.ID, "request_id", httpx.GetRequestId(ctx))
	}
}

func (s *Service) sendVerificationEmail(ctx context.Context, account Account) error {
	token, tokenHash, err := newToken()
	if err != nil {
		return err
	}

	// One live link at a time, as with reset.
	if err := s.DB.WriterQueries().DeleteEmailTokensByPurpose(ctx, sqlcgen.DeleteEmailTokensByPurposeParams{
		UserID:  account.ID,
		Purpose: purposeVerify,
	}); err != nil {
		return fmt.Errorf("retire previous verify tokens: %w", err)
	}
	if err := s.DB.WriterQueries().CreateEmailToken(ctx, sqlcgen.CreateEmailTokenParams{
		TokenHash: tokenHash,
		UserID:    account.ID,
		Purpose:   purposeVerify,
		ExpiresAt: s.now().Add(verifyTokenTTL).Unix(),
	}); err != nil {
		return fmt.Errorf("create verify token: %w", err)
	}

	msg, err := s.renderer.Verify(account.Email, token)
	if err != nil {
		return err
	}
	if err := s.mailer.Send(ctx, msg); err != nil {
		return fmt.Errorf("send verification email: %w", err)
	}
	return nil
}

// VerifyEmail marks the address confirmed for the owner of token. The link is
// claimed as it is used, so an expired or already-used link is rejected with
// ErrInvalidToken and nothing is changed.
func (s *Service) VerifyEmail(ctx context.Context, token string) error {
	userID, err := s.DB.WriterQueries().ClaimEmailToken(ctx, sqlcgen.ClaimEmailTokenParams{
		TokenHash: hashToken(token),
		Purpose:   purposeVerify,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return fmt.Errorf("claim verify token: %w", err)
	}

	if err := s.DB.WriterQueries().SetEmailVerified(ctx, userID); err != nil {
		return fmt.Errorf("mark email verified: %w", err)
	}
	return nil
}
