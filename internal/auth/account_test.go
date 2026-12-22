package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"resumetitan/internal/db/sqlcgen"
)

// protectedRoute wires a handler behind the session middleware and RequireUser,
// exactly as cmd/server/main.go does for the routes that need a session.
func protectedRoute(s *Service, h http.HandlerFunc) http.Handler {
	return s.SessionMiddleware(s.RequireUser(h))
}

func protectedRequest(t *testing.T, s *Service, handler http.HandlerFunc, method, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/", reader)
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	protectedRoute(s, handler).ServeHTTP(rec, req)
	return rec
}

// signupCookie signs a user up and returns the session cookie from the response.
func signupCookie(t *testing.T, s *Service, email string) *http.Cookie {
	t.Helper()
	rec := postSignup(t, s, `{"email":"`+email+`","password":"`+testPassword+`","name":"User"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("signup status = %d, want 201; body = %s", rec.Code, rec.Body)
	}
	return sessionCookie(t, rec)
}

func TestMeReturnsTheAccountWithoutTheHash(t *testing.T) {
	s := newTestService(t)
	cookie := signupCookie(t, s, "user@example.com")

	rec := protectedRequest(t, s, s.MeHandler(), http.MethodGet, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body)
	}

	var resp struct {
		User Account `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.User.ID <= 0 {
		t.Error("user id is not set")
	}
	if resp.User.Email != "user@example.com" {
		t.Errorf("email = %q, want user@example.com", resp.User.Email)
	}
	if resp.User.Name != "User" {
		t.Errorf("name = %q, want User", resp.User.Name)
	}
	if resp.User.EmailVerified {
		t.Error("email_verified = true on a fresh signup")
	}

	// The stored hash is never serialized, under any of its names.
	body := strings.ToLower(rec.Body.String())
	for _, leak := range []string{"password", "argon2", "bcrypt", "hash"} {
		if strings.Contains(body, leak) {
			t.Errorf("GET /me body leaks %q: %s", leak, rec.Body)
		}
	}
}

func TestMeRequiresASession(t *testing.T) {
	s := newTestService(t)
	signupCookie(t, s, "user@example.com")

	if rec := protectedRequest(t, s, s.MeHandler(), http.MethodGet, "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a cookie: status = %d, want 401", rec.Code)
	}
	bogus := &http.Cookie{Name: SessionCookieName, Value: "not-a-real-session"}
	if rec := protectedRequest(t, s, s.MeHandler(), http.MethodGet, "", bogus); rec.Code != http.StatusUnauthorized {
		t.Errorf("with an unknown cookie: status = %d, want 401", rec.Code)
	}
}

func TestChangePasswordRequiresTheCurrentPassword(t *testing.T) {
	s := newTestService(t)
	cookie := signupCookie(t, s, "user@example.com")

	wrong := protectedRequest(t, s, s.ChangePasswordHandler(), http.MethodPost,
		`{"current_password":"notmypassword1","new_password":"brandnewsecret1"}`, cookie)
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current password: status = %d, want 401; body = %s", wrong.Code, wrong.Body)
	}
	if rec := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"`+testPassword+`"}`); rec.Code != http.StatusOK {
		t.Errorf("a rejected change altered the password: login status = %d, want 200", rec.Code)
	}

	right := protectedRequest(t, s, s.ChangePasswordHandler(), http.MethodPost,
		`{"current_password":"`+testPassword+`","new_password":"brandnewsecret1"}`, cookie)
	if right.Code != http.StatusNoContent {
		t.Fatalf("correct current password: status = %d, want 204; body = %s", right.Code, right.Body)
	}

	if rec := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"brandnewsecret1"}`); rec.Code != http.StatusOK {
		t.Errorf("login with the new password: status = %d, want 200; body = %s", rec.Code, rec.Body)
	}
	if rec := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"`+testPassword+`"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("login with the old password: status = %d, want 401", rec.Code)
	}
}

func TestChangePasswordRejectsAShortNewPassword(t *testing.T) {
	s := newTestService(t)
	cookie := signupCookie(t, s, "user@example.com")

	rec := protectedRequest(t, s, s.ChangePasswordHandler(), http.MethodPost,
		`{"current_password":"`+testPassword+`","new_password":"short"}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "new_password") {
		t.Errorf("body = %s, want the offending field named", rec.Body)
	}
	if got := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"`+testPassword+`"}`); got.Code != http.StatusOK {
		t.Errorf("a rejected change altered the password: login status = %d, want 200", got.Code)
	}
}

func TestChangePasswordRefusesAnAccountWithNoPassword(t *testing.T) {
	s := newTestService(t)

	// An imported account has no password yet, so it has nothing to check the
	// current password against and cannot be changed this way.
	user, err := s.DB.WriterQueries().CreateUser(context.Background(), sqlcgen.CreateUserParams{
		Email: "imported@example.com",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	err = s.ChangePassword(context.Background(), user.ID, "whatever-they-try", "brandnewsecret1")
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err = %v, want ErrWrongPassword", err)
	}
}

func TestDeleteAccountRemovesEveryOwnedRow(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()

	account, token, err := s.Signup(ctx, "user@example.com", "", testPassword)
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}
	resume, err := s.DB.WriterQueries().CreateResume(ctx, sqlcgen.CreateResumeParams{
		UserID: account.ID,
		Name:   "Resume",
		Theme:  "professional",
		Font:   "times-new-roman",
		Data:   "{}",
	})
	if err != nil {
		t.Fatalf("CreateResume: %v", err)
	}
	orphanToken := []byte{7}
	if err := s.DB.WriterQueries().CreateEmailToken(ctx, sqlcgen.CreateEmailTokenParams{
		TokenHash: orphanToken,
		UserID:    account.ID,
		Purpose:   purposeVerify,
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatalf("CreateEmailToken: %v", err)
	}

	rec := protectedRequest(t, s, s.DeleteAccountHandler(), http.MethodDelete, "",
		&http.Cookie{Name: SessionCookieName, Value: token})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body = %s", rec.Code, rec.Body)
	}
	if cleared := sessionCookie(t, rec); cleared.Value != "" || cleared.MaxAge > 0 {
		t.Errorf("the account was deleted but the cookie was not cleared: %+v", cleared)
	}

	if _, err := s.DB.ReaderQueries().GetUserByID(ctx, account.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("the user row survives: err = %v", err)
	}
	if _, err := s.DB.ReaderQueries().GetUserBySessionToken(ctx, hashToken(token)); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("a session survives: err = %v", err)
	}
	if _, err := s.DB.ReaderQueries().GetResume(ctx, sqlcgen.GetResumeParams{ID: resume.ID, UserID: account.ID}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("a resume survives: err = %v", err)
	}
	if _, err := s.DB.ReaderQueries().GetEmailToken(ctx, sqlcgen.GetEmailTokenParams{TokenHash: orphanToken, Purpose: purposeVerify}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("an email token survives: err = %v", err)
	}
}

func TestDeleteAccountRequiresASession(t *testing.T) {
	s := newTestService(t)
	signupCookie(t, s, "user@example.com")

	if rec := protectedRequest(t, s, s.DeleteAccountHandler(), http.MethodDelete, "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
	if _, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "user@example.com"); err != nil {
		t.Errorf("an anonymous DELETE removed the account: %v", err)
	}
}
