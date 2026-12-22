package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"resumetitan/internal/db/sqlcgen"
	"resumetitan/internal/httpx"
)

func postVerify(t *testing.T, s *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/verify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.VerifyEmailHandler()(rec, req)
	return rec
}

func TestSignupSendsAVerificationLinkThatConfirmsTheAddress(t *testing.T) {
	s, sender := newTestServiceWithMail(t)

	rec := postSignup(t, s, `{"email":"User@Example.com","password":"supersecret1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("signup status = %d, want 201; body = %s", rec.Code, rec.Body)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("signup sent %d emails, want 1", len(sender.sent))
	}
	if got := sender.sent[0].To; got != "user@example.com" {
		t.Errorf("email To = %q, want the normalized address", got)
	}
	if !strings.Contains(sender.sent[0].Text, "/verify.html?token=") {
		t.Errorf("email does not link to the verify page:\n%s", sender.sent[0].Text)
	}

	user, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user.EmailVerifiedAt != nil {
		t.Fatal("a fresh signup is already verified")
	}

	token := tokenFromMessage(t, sender.sent[0])
	if rec := postVerify(t, s, `{"token":"`+token+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("verify status = %d, want 204; body = %s", rec.Code, rec.Body)
	}

	user, err = s.DB.ReaderQueries().GetUserByEmail(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user.EmailVerifiedAt == nil {
		t.Error("the address was not marked verified")
	}
}

func TestSignupSucceedsWhenTheVerificationEmailFails(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	sender.err = errors.New("relay refused the message")

	// The address is unconfirmed, not unusable: the signup has to go through.
	rec := postSignup(t, s, `{"email":"user@example.com","password":"supersecret1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("signup status = %d, want 201; body = %s", rec.Code, rec.Body)
	}
	if sessionCookie(t, rec) == nil {
		t.Error("signup did not start a session")
	}
	if _, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "user@example.com"); err != nil {
		t.Errorf("the account was not created: %v", err)
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	s, _ := newTestServiceWithMail(t)
	user := mustSignup(t, s, "user@example.com")

	token, tokenHash, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	if err := s.DB.WriterQueries().CreateEmailToken(context.Background(), sqlcgen.CreateEmailTokenParams{
		TokenHash: tokenHash,
		UserID:    user.ID,
		Purpose:   purposeVerify,
		ExpiresAt: s.now().Add(-time.Minute).Unix(),
	}); err != nil {
		t.Fatalf("CreateEmailToken: %v", err)
	}

	rec := postVerify(t, s, `{"token":"`+token+`"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), string(httpx.CodeBadRequest)) {
		t.Errorf("body = %s, want code %q", rec.Body, httpx.CodeBadRequest)
	}

	// A rejected link must not have confirmed anything.
	got, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if got.EmailVerifiedAt != nil {
		t.Error("an expired link marked the address verified")
	}
}

func TestVerifyRejectsReusedToken(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	if rec := postSignup(t, s, `{"email":"user@example.com","password":"supersecret1"}`); rec.Code != http.StatusCreated {
		t.Fatalf("signup status = %d, want 201", rec.Code)
	}
	token := tokenFromMessage(t, sender.sent[0])

	if rec := postVerify(t, s, `{"token":"`+token+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("first use status = %d, want 204; body = %s", rec.Code, rec.Body)
	}
	if rec := postVerify(t, s, `{"token":"`+token+`"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("second use status = %d, want 400", rec.Code)
	}
}

func TestResetLinkCannotConfirmAnAddress(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	mustSignup(t, s, "user@example.com")
	if rec := postResetRequest(t, s, `{"email":"user@example.com"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("reset request status = %d, want 204", rec.Code)
	}

	// A reset token belongs to the reset purpose; the verify endpoint must not
	// accept it, or one link would do two jobs.
	resetToken := tokenFromMessage(t, sender.sent[0])
	if rec := postVerify(t, s, `{"token":"`+resetToken+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("verify with a reset token: status = %d, want 400", rec.Code)
	}

	user, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user.EmailVerifiedAt != nil {
		t.Error("a reset link marked the address verified")
	}
}
