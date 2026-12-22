package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"resumetitan/internal/db"
	"resumetitan/internal/db/sqlcgen"
	"resumetitan/internal/mail"
)

// ErrEmailTaken is returned by Signup when the (normalized) email already has
// an account. Callers must render it as a generic failure that does not reveal
// whether an account exists.
var ErrEmailTaken = errors.New("auth: email already taken")

// ErrInvalidCredentials is returned by Login for an unknown email, an account
// with no password, or a wrong password. It is deliberately the same error for
// every case so the response cannot reveal which one happened.
var ErrInvalidCredentials = errors.New("auth: invalid email or password")

// dummyPasswordHash is a real argon2id hash verified against when the email is
// unknown (or has no password), so login spends the same time as a genuine
// check and cannot be used as an account-existence oracle.
var dummyPasswordHash = func() string {
	hash, err := HashPassword("resumetitan-timing-equalizer")
	if err != nil {
		panic("auth: cannot hash timing-equalizer password: " + err.Error())
	}
	return hash
}()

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
	// touchInterval is the minimum time between sliding-expiry writes. Kept
	// below SessionTTL so short-lived sessions still slide.
	touchInterval time.Duration
	// limiter throttles the credential endpoints, keyed per IP and per email.
	limiter *Limiter
	// mailer delivers auth email and renderer builds it. Both are injected, so
	// tests capture messages instead of sending them.
	mailer   mail.Sender
	renderer *mail.Renderer
}

// NewService returns an auth Service wired to the mailer that delivers its
// reset links. A non-positive sessionTTL falls back to 30 days.
func NewService(database *db.DB, sessionTTL time.Duration, mailer mail.Sender, renderer *mail.Renderer) *Service {
	if sessionTTL <= 0 {
		sessionTTL = 30 * 24 * time.Hour
	}
	touch := 24 * time.Hour
	if touch >= sessionTTL {
		touch = sessionTTL / 2
	}
	if touch <= 0 {
		touch = time.Second
	}
	return &Service{
		DB:            database,
		SessionTTL:    sessionTTL,
		now:           time.Now,
		touchInterval: touch,
		limiter:       NewLimiter(attemptLimit, attemptWindow),
		mailer:        mailer,
		renderer:      renderer,
	}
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

// Login verifies credentials and starts a session. Every failure mode —
// unknown email, no password on the account, wrong password — returns
// ErrInvalidCredentials after comparable work. An older or bcrypt hash is
// upgraded to the current argon2id parameters on success.
func (s *Service) Login(ctx context.Context, email, password string) (Account, string, error) {
	email = NormalizeEmail(email)

	user, err := s.DB.ReaderQueries().GetUserByEmail(ctx, email)
	if errors.Is(err, sql.ErrNoRows) {
		_, _, _ = VerifyPassword(password, dummyPasswordHash)
		return Account{}, "", ErrInvalidCredentials
	}
	if err != nil {
		return Account{}, "", fmt.Errorf("look up email: %w", err)
	}
	if user.PasswordHash == nil {
		_, _, _ = VerifyPassword(password, dummyPasswordHash)
		return Account{}, "", ErrInvalidCredentials
	}

	ok, needsRehash, err := VerifyPassword(password, *user.PasswordHash)
	if err != nil {
		// The stored hash is malformed. Treat it as a failed login so the
		// response stays uniform, but leave a server-side trace.
		slog.Error("verify stored password hash", "user_id", user.ID, "err", err)
		return Account{}, "", ErrInvalidCredentials
	}
	if !ok {
		return Account{}, "", ErrInvalidCredentials
	}

	if needsRehash {
		// Upgrading the hash is best-effort: never block a valid login on it.
		if hash, herr := HashPassword(password); herr != nil {
			slog.Error("rehash password", "user_id", user.ID, "err", herr)
		} else if uerr := s.DB.WriterQueries().UpdateUserPassword(ctx, sqlcgen.UpdateUserPasswordParams{
			PasswordHash: &hash,
			ID:           user.ID,
		}); uerr != nil {
			slog.Error("persist upgraded password hash", "user_id", user.ID, "err", uerr)
		}
	}

	token, err := s.createSession(ctx, user.ID)
	if err != nil {
		return Account{}, "", fmt.Errorf("create session: %w", err)
	}
	return accountFrom(user), token, nil
}

// Logout deletes the session for token. An empty token is a no-op.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.DB.WriterQueries().DeleteSession(ctx, hashToken(token))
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
