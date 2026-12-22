package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"resumetitan/internal/db/sqlcgen"
)

// ErrWrongPassword is returned by ChangePassword when the current password does
// not match the stored one, so the handler can answer without saying anything
// else about the account.
var ErrWrongPassword = errors.New("auth: current password is incorrect")

// Account returns the safe view of the user with id. It returns sql.ErrNoRows
// when the account is gone, which for a request means the session outlived the
// user it belonged to.
func (s *Service) Account(ctx context.Context, id int64) (Account, error) {
	user, err := s.DB.ReaderQueries().GetUserByID(ctx, id)
	if err != nil {
		return Account{}, fmt.Errorf("look up user: %w", err)
	}
	return accountFrom(user), nil
}

// ChangePassword replaces the password of the user with id once the caller has
// proved it knows the current one. An account that has no password yet (an
// imported one) is refused: it has nothing to check against, and its owner sets
// a password through the reset flow instead.
func (s *Service) ChangePassword(ctx context.Context, id int64, current, next string) error {
	user, err := s.DB.ReaderQueries().GetUserByID(ctx, id)
	if err != nil {
		return fmt.Errorf("look up user: %w", err)
	}
	if user.PasswordHash == nil {
		return ErrWrongPassword
	}

	ok, _, err := VerifyPassword(current, *user.PasswordHash)
	if err != nil {
		// A malformed stored hash: refuse like a wrong password, but leave a
		// server-side trace rather than failing the request differently.
		slog.Error("verify stored password hash", "user_id", id, "err", err)
		return ErrWrongPassword
	}
	if !ok {
		return ErrWrongPassword
	}

	// The new hash is written fresh, so there is no old-parameter upgrade to do
	// here the way there is on login.
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	if err := s.DB.WriterQueries().UpdateUserPassword(ctx, sqlcgen.UpdateUserPasswordParams{
		PasswordHash: &hash,
		ID:           id,
	}); err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	return nil
}

// DeleteAccount removes the user with id. Every row that belongs to them goes
// with it through the foreign keys — sessions, email tokens, resumes, usage —
// so a deleted account leaves nothing behind to be reached later.
func (s *Service) DeleteAccount(ctx context.Context, id int64) error {
	if err := s.DB.WriterQueries().DeleteUser(ctx, id); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}
