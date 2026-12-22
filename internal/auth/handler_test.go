package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"resumetitan/internal/httpx"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	svc, _ := newTestServiceWithMail(t)
	return svc
}

func postSignup(t *testing.T, s *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/signup", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.SignupHandler()(rec, req)
	return rec
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie in response", SessionCookieName)
	return nil
}

func TestSignupCreatesUserAndSession(t *testing.T) {
	s := newTestService(t)

	rec := postSignup(t, s, `{"email":"  Alice@Example.com ","password":"supersecret1","name":"Alice"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusCreated, rec.Body)
	}

	var resp struct {
		User Account `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.User.Email != "alice@example.com" {
		t.Errorf("email = %q, want normalized alice@example.com", resp.User.Email)
	}
	if resp.User.Name != "Alice" {
		t.Errorf("name = %q, want Alice", resp.User.Name)
	}
	if resp.User.ID <= 0 {
		t.Error("user id should be set")
	}
	if resp.User.EmailVerified {
		t.Error("email_verified = true on a fresh signup")
	}

	cookie := sessionCookie(t, rec)
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Errorf("session cookie attributes wrong: %+v", cookie)
	}

	// The stored session resolves back to the new user.
	sum := sha256.Sum256([]byte(cookie.Value))
	user, err := s.DB.ReaderQueries().GetUserBySessionToken(context.Background(), sum[:])
	if err != nil {
		t.Fatalf("GetUserBySessionToken: %v", err)
	}
	if user.ID != resp.User.ID {
		t.Errorf("session resolves to user %d, want %d", user.ID, resp.User.ID)
	}

	// The stored password verifies and is not the plaintext.
	stored, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "alice@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if stored.PasswordHash == nil {
		t.Fatal("password hash was not stored")
	}
	if *stored.PasswordHash == "supersecret1" {
		t.Error("password was stored in plaintext")
	}
	if ok, _, err := VerifyPassword("supersecret1", *stored.PasswordHash); err != nil || !ok {
		t.Fatalf("stored hash does not verify: ok=%v err=%v", ok, err)
	}
}

func TestSignupRejectsBadInput(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		field string
	}{
		{"invalid email", `{"email":"nope","password":"supersecret1"}`, "email"},
		{"short password", `{"email":"a@example.com","password":"short"}`, "password"},
		{"long password", `{"email":"a@example.com","password":"` + strings.Repeat("x", 129) + `"}`, "password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestService(t)
			rec := postSignup(t, s, tt.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), tt.field) {
				t.Errorf("body %q does not name the offending field %q", rec.Body.String(), tt.field)
			}
		})
	}
}

func TestSignupRejectsUnknownField(t *testing.T) {
	s := newTestService(t)
	rec := postSignup(t, s, `{"email":"a@example.com","password":"supersecret1","admin":true}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "unknown field") {
		t.Errorf("body = %s, want an unknown-field error", rec.Body.String())
	}
}

func TestSignupDuplicateIsGeneric(t *testing.T) {
	s := newTestService(t)

	first := postSignup(t, s, `{"email":"dup@example.com","password":"supersecret1"}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("first signup status = %d, want 201", first.Code)
	}

	// Same email, different case, still a duplicate.
	second := postSignup(t, s, `{"email":"DUP@example.com","password":"anothersecret1"}`)
	if second.Code == http.StatusCreated {
		t.Fatal("duplicate email created a second account")
	}

	body := strings.ToLower(second.Body.String())
	for _, leak := range []string{"exist", "taken", "already", "dup@example.com"} {
		if strings.Contains(body, leak) {
			t.Errorf("duplicate response leaks %q: %s", leak, second.Body)
		}
	}
	if len(second.Result().Cookies()) != 0 {
		t.Errorf("duplicate response set cookies: %v", second.Result().Cookies())
	}
}

func TestSignupThrottledPerIP(t *testing.T) {
	s := newTestService(t)
	s.now = func() time.Time { return limiterNow }

	for i := 1; i <= attemptLimit; i++ {
		rec := postSignup(t, s, fmt.Sprintf(`{"email":"user%d@example.com","password":"supersecret1"}`, i))
		if rec.Code != http.StatusCreated {
			t.Fatalf("signup %d: status = %d, want 201; body = %s", i, rec.Code, rec.Body)
		}
	}

	rec := postSignup(t, s, `{"email":"one-too-many@example.com","password":"supersecret1"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body = %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), string(httpx.CodeTooManyRequests)) {
		t.Errorf("body = %s, want code %q", rec.Body, httpx.CodeTooManyRequests)
	}
}

func TestSignupDoesNotLogPassword(t *testing.T) {
	s := newTestService(t)

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	const password = "VerySecret-Password-99"
	rec := postSignup(t, s, `{"email":"log@example.com","password":"`+password+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if strings.Contains(buf.String(), password) {
		t.Errorf("password found in logs:\n%s", buf.String())
	}
}
