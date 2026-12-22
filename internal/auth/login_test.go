package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"resumetitan/internal/db/sqlcgen"
)

func doJSON(t *testing.T, handler http.HandlerFunc, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestLoginSucceeds(t *testing.T) {
	s := newTestService(t)
	if _, _, err := s.Signup(context.Background(), "user@example.com", "User", "supersecret1"); err != nil {
		t.Fatalf("Signup: %v", err)
	}

	rec := doJSON(t, s.LoginHandler(), `{"email":"User@Example.com","password":"supersecret1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body)
	}

	var resp struct {
		User Account `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.User.Email != "user@example.com" {
		t.Errorf("email = %q, want user@example.com", resp.User.Email)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != SessionCookieName {
		t.Fatalf("cookies = %v, want exactly one %s", cookies, SessionCookieName)
	}

	sum := hashToken(cookies[0].Value)
	if _, err := s.DB.ReaderQueries().GetUserBySessionToken(context.Background(), sum); err != nil {
		t.Fatalf("login session does not resolve: %v", err)
	}
}

func TestLoginUnknownEmailAndWrongPasswordAreIdentical(t *testing.T) {
	s := newTestService(t)
	if _, _, err := s.Signup(context.Background(), "known@example.com", "", "supersecret1"); err != nil {
		t.Fatalf("Signup: %v", err)
	}

	wrongPassword := doJSON(t, s.LoginHandler(), `{"email":"known@example.com","password":"wrongpassword1"}`)
	unknownEmail := doJSON(t, s.LoginHandler(), `{"email":"nobody@example.com","password":"wrongpassword1"}`)

	if wrongPassword.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", wrongPassword.Code)
	}
	if unknownEmail.Code != wrongPassword.Code {
		t.Errorf("status differs: unknown email %d, wrong password %d", unknownEmail.Code, wrongPassword.Code)
	}
	if unknownEmail.Body.String() != wrongPassword.Body.String() {
		t.Errorf("bodies differ:\n unknown email: %s\n wrong password: %s", unknownEmail.Body, wrongPassword.Body)
	}
	if len(wrongPassword.Result().Cookies()) != 0 || len(unknownEmail.Result().Cookies()) != 0 {
		t.Error("a failed login set a cookie")
	}
}

func TestLoginUpgradesBcryptOnSuccess(t *testing.T) {
	s := newTestService(t)

	bcryptHash, err := bcrypt.GenerateFromPassword([]byte("imported-password1"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword: %v", err)
	}
	hashStr := string(bcryptHash)
	if _, err := s.DB.WriterQueries().CreateUser(context.Background(), sqlcgen.CreateUserParams{
		Email:        "import@example.com",
		PasswordHash: &hashStr,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	rec := doJSON(t, s.LoginHandler(), `{"email":"import@example.com","password":"imported-password1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body)
	}

	stored, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "import@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if stored.PasswordHash == nil || !strings.HasPrefix(*stored.PasswordHash, "$argon2id$") {
		t.Fatalf("password hash was not upgraded to argon2id: %v", stored.PasswordHash)
	}
	if ok, _, err := VerifyPassword("imported-password1", *stored.PasswordHash); err != nil || !ok {
		t.Fatalf("upgraded hash does not verify: ok=%v err=%v", ok, err)
	}
}

func TestLogoutDeletesSessionAndCookie(t *testing.T) {
	s := newTestService(t)
	_, token, err := s.Signup(context.Background(), "bye@example.com", "", "supersecret1")
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}

	rec := doJSON(t, s.LogoutHandler(), "", &http.Cookie{Name: SessionCookieName, Value: token})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}

	cleared := sessionCookie(t, rec)
	if cleared.Value != "" || cleared.MaxAge > 0 {
		t.Errorf("logout did not clear the cookie: %+v", cleared)
	}

	if _, err := s.DB.ReaderQueries().GetUserBySessionToken(context.Background(), hashToken(token)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("session still resolves after logout: err = %v", err)
	}
}

func TestLogoutWithoutCookieIsIdempotent(t *testing.T) {
	s := newTestService(t)

	rec := doJSON(t, s.LogoutHandler(), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if cleared := sessionCookie(t, rec); cleared.Value != "" {
		t.Errorf("logout cookie value = %q, want empty", cleared.Value)
	}
}
