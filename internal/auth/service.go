package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"resumetitan/internal/db"
	"resumetitan/internal/db/sqlcgen"
)

// ErrEmailTaken is returned by Signup when the (normalized) email already has
// an account. Callers must render it as a generic failure that does not reveal
// whether an account exists.
var ErrEmailTaken = errors.New("auth: email already taken")

// Account is the safe, serializable view of a user. It deliberately has no
// password hash field, so it can never leak one.
type Account struct {
	ID            int64  `json:"id"`
	Email         string `json:"email"`
	Name          string `json:"name,omitempty"`
	EmailVerified bool   `json:"email_verified"`
}

// Service runs the auth flows against the database.
type Service struct {
	DB         *db.DB
	SessionTTL time.Duration
	now        func() time.Time
}

// NewService returns an auth Service. A non-positive sessionTTL falls back to
// 30 days.
func NewService(database *db.DB, sessionTTL time.Duration) *Service {
	if sessionTTL <= 0 {
		sessionTTL = 30 * 24 * time.Hour
	}
	return &Service{DB: database, SessionTTL: sessionTTL, now: time.Now}
}

// Signup creates a user and an initial session. The email is normalized before
// use. It returns the safe Account and the raw session cookie value.
func (s *Service) Signup(ctx context.Context, email, name, password string) (Account, string, error) {
	email = NormalizeEmail(email)

	// Pre-check so the common duplicate is cheap; the UNIQUE constraint below
	// still closes the race.
	if _, err := s.DB.ReaderQueries().GetUserByEmail(ctx, email); err == nil {
		return Account{}, "", ErrEmailTaken
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Account{}, "", fmt.Errorf("look up email: %w", err)
	}

	hash, err := HashPassword(password)
	if err != nil {
		return Account{}, "", err
	}

	user, err := s.DB.WriterQueries().CreateUser(ctx, sqlcgen.CreateUserParams{
		Email:        email,
		PasswordHash: &hash,
		Name:         optionalName(name),
	})
	if err != nil {
		if isUniqueEmailErr(err) {
			return Account{}, "", ErrEmailTaken
		}
		return Account{}, "", fmt.Errorf("create user: %w", err)
	}

	token, err := s.createSession(ctx, user.ID)
	if err != nil {
		return Account{}, "", fmt.Errorf("create session: %w", err)
	}
	return accountFrom(user), token, nil
}

func accountFrom(u sqlcgen.User) Account {
	return Account{
		ID:            u.ID,
		Email:         u.Email,
		Name:          derefString(u.Name),
		EmailVerified: u.EmailVerifiedAt != nil,
	}
}

func optionalName(name string) *string {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	return &name
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// isUniqueEmailErr reports whether err is SQLite's UNIQUE violation on the
// users.email column, so the caller can treat it as a duplicate.
func isUniqueEmailErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: users.email")
}
