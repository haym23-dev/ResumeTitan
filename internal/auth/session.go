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

// newToken returns a fresh random token and the SHA-256 of that value. It backs
// both session cookies and emailed reset/verify links; only the hash is ever
// stored, so a leaked database still cannot be used to authenticate.
func newToken() (token string, tokenHash []byte, err error) {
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
	token, tokenHash, err := newToken()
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

// hashToken returns the SHA-256 of a token value, matching what createSession
// and the reset flow stored in the token_hash columns.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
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

// clearSessionCookie expires the session cookie.
func (s *Service) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// sessionTokenFromRequest returns the raw session cookie value if present.
func sessionTokenFromRequest(r *http.Request) (string, bool) {
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}
