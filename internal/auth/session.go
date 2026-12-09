package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"

	"resumetitan/internal/db/sqlcgen"
)

// SessionCookieName is the cookie carrying the opaque session token. The
// __Host- prefix requires Secure, Path=/ and no Domain, which the setters
// below honour.
const SessionCookieName = "__Host-session"

// sessionTokenBytes is the entropy in a session token before encoding.
const sessionTokenBytes = 32

// newSessionToken returns a fresh random token (the cookie value) and the
// SHA-256 of that value, which is all the database stores.
func newSessionToken() (token string, tokenHash []byte, err error) {
	raw := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	return token, sum[:], nil
}

// createSession stores a new session for userID and returns the raw cookie
// value.
func (s *Service) createSession(ctx context.Context, userID int64) (string, error) {
	token, tokenHash, err := newSessionToken()
	if err != nil {
		return "", err
	}
	if err := s.DB.WriterQueries().CreateSession(ctx, sqlcgen.CreateSessionParams{
		TokenHash: tokenHash,
		UserID:    userID,
		ExpiresAt: s.now().Add(s.SessionTTL).Unix(),
	}); err != nil {
		return "", err
	}
	return token, nil
}

// setSessionCookie writes the session cookie for token.
func (s *Service) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.SessionTTL.Seconds()),
	})
}
