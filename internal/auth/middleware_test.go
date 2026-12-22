package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"resumetitan/internal/db/sqlcgen"
)

// serve runs h with a GET request carrying an optional session cookie.
func serve(t *testing.T, h http.Handler, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/thing", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sessionCookieFor(token string) *http.Cookie {
	return &http.Cookie{Name: SessionCookieName, Value: token}
}

func TestSessionMiddlewareResolvesUser(t *testing.T) {
	s := newTestService(t)
	account, token, err := s.Signup(context.Background(), "m@example.com", "", "supersecret1")
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}

	var gotID int64
	var gotOK bool
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID, gotOK = UserIDFromContext(r.Context())
	})
	serve(t, s.SessionMiddleware(inner), sessionCookieFor(token))

	if !gotOK {
		t.Fatal("context has no user for a valid session")
	}
	if gotID != account.ID {
		t.Errorf("context user = %d, want %d", gotID, account.ID)
	}
}

func TestSessionMiddlewareAnonymous(t *testing.T) {
	s := newTestService(t)

	cases := []struct {
		name   string
		cookie *http.Cookie
	}{
		{name: "no cookie", cookie: nil},
		{name: "unknown token", cookie: sessionCookieFor("definitely-not-a-session")},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if _, ok := UserIDFromContext(r.Context()); ok {
					t.Error("anonymous request has a user in context")
				}
			})
			rec := serve(t, s.SessionMiddleware(inner), tt.cookie)
			if !called {
				t.Fatal("middleware did not call the next handler")
			}
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rec.Code)
			}
		})
	}
}

func TestSessionMiddlewareExpiredSessionIsAnonymous(t *testing.T) {
	s := newTestService(t)
	account, _, err := s.Signup(context.Background(), "exp@example.com", "", "supersecret1")
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}

	token, tokenHash, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	if err := s.DB.WriterQueries().CreateSession(context.Background(), sqlcgen.CreateSessionParams{
		TokenHash: tokenHash,
		UserID:    account.ID,
		ExpiresAt: s.now().Add(-time.Minute).Unix(),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	gotUser := true
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, gotUser = UserIDFromContext(r.Context())
	})
	serve(t, s.SessionMiddleware(inner), sessionCookieFor(token))

	if gotUser {
		t.Error("expired session resolved to a user")
	}
}

func TestRequireUser(t *testing.T) {
	s := newTestService(t)
	_, token, err := s.Signup(context.Background(), "req@example.com", "", "supersecret1")
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := s.SessionMiddleware(s.RequireUser(inner))

	anon := serve(t, h, nil)
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", anon.Code)
	}
	if !strings.Contains(anon.Body.String(), "unauthorized") {
		t.Errorf("anonymous body = %s, want an unauthorized error", anon.Body.String())
	}

	authed := serve(t, h, sessionCookieFor(token))
	if authed.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", authed.Code)
	}
}

func TestSessionSlidingExpiry(t *testing.T) {
	s := newTestService(t)
	base := time.Now()
	s.now = func() time.Time { return base }

	_, token, err := s.Signup(context.Background(), "slide@example.com", "", "supersecret1")
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}
	tokenHash := hashToken(token)

	// A freshly created session is not touched.
	if _, err := s.resolveSession(context.Background(), token); err != nil {
		t.Fatalf("resolveSession: %v", err)
	}
	first, err := s.DB.ReaderQueries().GetSessionByTokenHash(context.Background(), tokenHash)
	if err != nil {
		t.Fatalf("GetSessionByTokenHash: %v", err)
	}

	// Once the interval has passed, activity extends the expiry.
	base = base.Add(s.touchInterval + time.Minute)
	if _, err := s.resolveSession(context.Background(), token); err != nil {
		t.Fatalf("resolveSession: %v", err)
	}
	second, err := s.DB.ReaderQueries().GetSessionByTokenHash(context.Background(), tokenHash)
	if err != nil {
		t.Fatalf("GetSessionByTokenHash: %v", err)
	}

	if second.ExpiresAt <= first.ExpiresAt {
		t.Errorf("expiry not extended: before %d, after %d", first.ExpiresAt, second.ExpiresAt)
	}
}

func TestCleanupRemovesOnlyExpiredSessions(t *testing.T) {
	s := newTestService(t)
	account, _, err := s.Signup(context.Background(), "clean@example.com", "", "supersecret1")
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}

	_, expiredHash, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	if err := s.DB.WriterQueries().CreateSession(context.Background(), sqlcgen.CreateSessionParams{
		TokenHash: expiredHash,
		UserID:    account.ID,
		ExpiresAt: s.now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatalf("CreateSession (expired): %v", err)
	}

	_, liveHash, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	if err := s.DB.WriterQueries().CreateSession(context.Background(), sqlcgen.CreateSessionParams{
		TokenHash: liveHash,
		UserID:    account.ID,
		ExpiresAt: s.now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatalf("CreateSession (live): %v", err)
	}

	var before int
	if err := s.DB.Writer().QueryRowContext(context.Background(), "SELECT COUNT(*) FROM sessions").Scan(&before); err != nil {
		t.Fatalf("count sessions: %v", err)
	}

	s.cleanupSessions(context.Background())

	var after int
	if err := s.DB.Writer().QueryRowContext(context.Background(), "SELECT COUNT(*) FROM sessions").Scan(&after); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if after != before-1 {
		t.Errorf("session count = %d, want %d (only the expired row removed)", after, before-1)
	}

	if _, err := s.DB.ReaderQueries().GetSessionByTokenHash(context.Background(), liveHash); err != nil {
		t.Errorf("live session was removed: %v", err)
	}
	if _, err := s.DB.ReaderQueries().GetSessionByTokenHash(context.Background(), expiredHash); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("expired session still present: err = %v", err)
	}
}
