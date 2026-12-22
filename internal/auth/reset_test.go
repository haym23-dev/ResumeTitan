package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"resumetitan/internal/db/dbtest"
	"resumetitan/internal/db/sqlcgen"
	"resumetitan/internal/httpx"
	"resumetitan/internal/mail"
)

// testBaseURL is the origin the test service builds its email links from.
const testBaseURL = "https://resumetitan.test"

// recordingSender is a mail.Sender that keeps what it was asked to send instead
// of sending it.
type recordingSender struct {
	sent []mail.Message
	err  error
}

func (s *recordingSender) Send(_ context.Context, msg mail.Message) error {
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, msg)
	return nil
}

// newTestServiceWithMail returns a Service wired to a real template renderer and
// a recording mailer, plus the recorder so a test can read the emails.
func newTestServiceWithMail(t *testing.T) (*Service, *recordingSender) {
	t.Helper()
	sender := &recordingSender{}
	renderer, err := mail.NewRenderer(testBaseURL)
	if err != nil {
		t.Fatalf("mail.NewRenderer: %v", err)
	}
	return NewService(dbtest.New(t), time.Hour, sender, renderer), sender
}

func postResetRequest(t *testing.T, s *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/reset/request", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ResetRequestHandler()(rec, req)
	return rec
}

func postResetConfirm(t *testing.T, s *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/reset/confirm", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ResetConfirmHandler()(rec, req)
	return rec
}

// tokenFromMessage pulls the token out of the link in a rendered email, so the
// test exercises the link the same way a user would.
func tokenFromMessage(t *testing.T, msg mail.Message) string {
	t.Helper()
	for _, field := range strings.Fields(msg.Text) {
		if !strings.HasPrefix(field, testBaseURL) {
			continue
		}
		u, err := url.Parse(field)
		if err != nil {
			t.Fatalf("parse link %q: %v", field, err)
		}
		if token := u.Query().Get("token"); token != "" {
			return token
		}
	}
	t.Fatalf("no link with a token in the email:\n%s", msg.Text)
	return ""
}

func mustSignup(t *testing.T, s *Service, email string) sqlcgen.User {
	t.Helper()
	if _, _, err := s.Signup(context.Background(), email, "", testPassword); err != nil {
		t.Fatalf("Signup(%s): %v", email, err)
	}
	user, err := s.DB.ReaderQueries().GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("GetUserByEmail(%s): %v", email, err)
	}
	return user
}

// resetLink signs a user up, asks for a reset and returns the token from the
// emailed link.
func resetLink(t *testing.T, s *Service, sender *recordingSender, email string) string {
	t.Helper()
	mustSignup(t, s, email)
	if rec := postResetRequest(t, s, `{"email":"`+email+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("reset request status = %d, want 204; body = %s", rec.Code, rec.Body)
	}
	if len(sender.sent) == 0 {
		t.Fatal("reset request sent no email")
	}
	return tokenFromMessage(t, sender.sent[len(sender.sent)-1])
}

func TestResetRequestSendsALinkThatSetsANewPassword(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	token := resetLink(t, s, sender, "user@example.com")

	if got := sender.sent[0].To; got != "user@example.com" {
		t.Errorf("email To = %q, want the normalized address", got)
	}
	if !strings.Contains(sender.sent[0].Text, "/reset.html?token=") {
		t.Errorf("email does not link to the reset page:\n%s", sender.sent[0].Text)
	}

	rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"brandnewsecret1"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("confirm status = %d, want 204; body = %s", rec.Code, rec.Body)
	}

	// The new password logs in and the old one does not.
	if rec := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"brandnewsecret1"}`); rec.Code != http.StatusOK {
		t.Errorf("login with the new password: status = %d, want 200; body = %s", rec.Code, rec.Body)
	}
	if rec := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"`+testPassword+`"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("login with the old password: status = %d, want 401", rec.Code)
	}
}

func TestResetRequestIsIdenticalForKnownAndUnknownEmail(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	mustSignup(t, s, "known@example.com")

	known := postResetRequest(t, s, `{"email":"known@example.com"}`)
	unknown := postResetRequest(t, s, `{"email":"nobody@example.com"}`)

	if known.Code != unknown.Code {
		t.Errorf("status differs: known %d, unknown %d", known.Code, unknown.Code)
	}
	if known.Body.String() != unknown.Body.String() {
		t.Errorf("bodies differ:\n known:   %s\n unknown: %s", known.Body, unknown.Body)
	}
	if len(sender.sent) != 1 {
		t.Errorf("sent %d emails, want 1: only a registered address has a link to send", len(sender.sent))
	}
}

func TestResetRequestDoesNotReportDeliveryFailure(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	sender.err = errors.New("relay refused the message")
	mustSignup(t, s, "user@example.com")

	// A registered address whose email could not be sent must look exactly like
	// an address with no account, or the endpoint leaks which addresses exist.
	rec := postResetRequest(t, s, `{"email":"user@example.com"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 even when the relay fails", rec.Code)
	}
	if len(rec.Body.Bytes()) != 0 {
		t.Errorf("body = %s, want none", rec.Body)
	}
}

func TestResetRequestRetiresThePreviousLink(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	mustSignup(t, s, "user@example.com")

	first := postResetRequest(t, s, `{"email":"user@example.com"}`)
	second := postResetRequest(t, s, `{"email":"user@example.com"}`)
	if first.Code != http.StatusNoContent || second.Code != http.StatusNoContent {
		t.Fatalf("statuses = %d and %d, want 204", first.Code, second.Code)
	}
	if len(sender.sent) != 2 {
		t.Fatalf("sent %d emails, want 2", len(sender.sent))
	}
	oldToken := tokenFromMessage(t, sender.sent[0])
	newToken := tokenFromMessage(t, sender.sent[1])

	if rec := postResetConfirm(t, s, `{"token":"`+oldToken+`","password":"brandnewsecret1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("old link status = %d, want 400", rec.Code)
	}
	if rec := postResetConfirm(t, s, `{"token":"`+newToken+`","password":"brandnewsecret1"}`); rec.Code != http.StatusNoContent {
		t.Errorf("newest link status = %d, want 204; body = %s", rec.Code, rec.Body)
	}
}

func TestResetConfirmRejectsExpiredToken(t *testing.T) {
	s, _ := newTestServiceWithMail(t)
	user := mustSignup(t, s, "user@example.com")

	token, tokenHash, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	if err := s.DB.WriterQueries().CreateEmailToken(context.Background(), sqlcgen.CreateEmailTokenParams{
		TokenHash: tokenHash,
		UserID:    user.ID,
		Purpose:   purposeReset,
		ExpiresAt: s.now().Add(-time.Minute).Unix(),
	}); err != nil {
		t.Fatalf("CreateEmailToken: %v", err)
	}

	rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"brandnewsecret1"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), string(httpx.CodeBadRequest)) {
		t.Errorf("body = %s, want code %q", rec.Body, httpx.CodeBadRequest)
	}
}

func TestResetConfirmRejectsReusedToken(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	token := resetLink(t, s, sender, "user@example.com")

	if rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"brandnewsecret1"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("first use status = %d, want 204; body = %s", rec.Code, rec.Body)
	}
	if rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"anothersecret1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("second use status = %d, want 400", rec.Code)
	}
}

func TestResetConfirmKeepsTheLinkWhenThePasswordIsInvalid(t *testing.T) {
	s, sender := newTestServiceWithMail(t)
	token := resetLink(t, s, sender, "user@example.com")

	if rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"short"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("short password status = %d, want 400", rec.Code)
	}
	// A rejected password must not spend the link: the user retries the same one.
	if rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"brandnewsecret1"}`); rec.Code != http.StatusNoContent {
		t.Errorf("retry status = %d, want 204; body = %s", rec.Code, rec.Body)
	}
}

func TestResetConfirmRevokesEverySession(t *testing.T) {
	s, sender := newTestServiceWithMail(t)

	_, signupToken, err := s.Signup(context.Background(), "user@example.com", "", testPassword)
	if err != nil {
		t.Fatalf("Signup: %v", err)
	}
	if rec := postResetRequest(t, s, `{"email":"user@example.com"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("reset request status = %d, want 204", rec.Code)
	}
	token := tokenFromMessage(t, sender.sent[0])

	// A second session, the way a second device would have one.
	login := doJSON(t, s.LoginHandler(), `{"email":"user@example.com","password":"`+testPassword+`"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200", login.Code)
	}
	loginToken := sessionCookie(t, login).Value

	if rec := postResetConfirm(t, s, `{"token":"`+token+`","password":"brandnewsecret1"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("confirm status = %d, want 204", rec.Code)
	}

	for name, tok := range map[string]string{"signup": signupToken, "login": loginToken} {
		if _, err := s.DB.ReaderQueries().GetUserBySessionToken(context.Background(), hashToken(tok)); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("the %s session still resolves after the reset: err = %v", name, err)
		}
	}
}

func TestResetEndpointsAreThrottled(t *testing.T) {
	s, _ := newTestServiceWithMail(t)
	s.now = func() time.Time { return limiterNow }

	for i := 1; i <= attemptLimit; i++ {
		rec := postResetRequest(t, s, `{"email":"user@example.com"}`)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("request %d: status = %d, want 204", i, rec.Code)
		}
	}
	rec := postResetRequest(t, s, `{"email":"user@example.com"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("request %d: status = %d, want 429", attemptLimit+1, rec.Code)
	}

	// Confirm keeps its own budget, so a flood of requests does not lock out a
	// user holding a link.
	if rec := postResetConfirm(t, s, `{"token":"whatever","password":"brandnewsecret1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("confirm status = %d, want 400 while only reset requests are exhausted", rec.Code)
	}
}
