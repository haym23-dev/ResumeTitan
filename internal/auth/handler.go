package auth

import (
	"database/sql"
	"errors"
	"net/http"

	"resumetitan/internal/httpx"
)

// signupRequest is the JSON body of POST /api/auth/signup. Unknown fields are
// rejected by httpx.DecodeJSON.
type signupRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

// SignupHandler returns the POST /api/auth/signup handler.
func (s *Service) SignupHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req signupRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}

		email := NormalizeEmail(req.Email)
		if !s.allow(r, "signup", email) {
			httpx.WriteError(w, httpx.TooManyRequests("too many signup attempts, try again later"))
			return
		}
		if !ValidEmail(email) {
			httpx.WriteError(w, httpx.BadRequest(`field "email" is not a valid email address`))
			return
		}
		if !ValidPassword(req.Password) {
			httpx.WriteError(w, httpx.BadRequest(`field "password" must be between 10 and 128 characters`))
			return
		}

		account, token, err := s.Signup(r.Context(), email, req.Name, req.Password)
		switch {
		case errors.Is(err, ErrEmailTaken):
			// Generic on purpose: never reveal that the email already exists.
			httpx.WriteError(w, httpx.BadRequest("could not create account"))
			return
		case err != nil:
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}

		// Best effort: the account is usable without a confirmed address, so a
		// mail failure must never fail the signup. This is why it lives here and
		// not in Signup, whose contract stays free of side effects.
		s.SendVerificationEmail(r.Context(), account)

		s.setSessionCookie(w, token)
		httpx.WriteJSON(w, http.StatusCreated, map[string]Account{"user": account})
	}
}

// loginRequest is the JSON body of POST /api/auth/login.
type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// LoginHandler returns the POST /api/auth/login handler.
func (s *Service) LoginHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req loginRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}

		if !s.allow(r, "login", req.Email) {
			httpx.WriteError(w, httpx.TooManyRequests("too many login attempts, try again later"))
			return
		}

		account, token, err := s.Login(r.Context(), req.Email, req.Password)
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			httpx.WriteError(w, httpx.Unauthorized("invalid email or password"))
			return
		case err != nil:
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}

		s.setSessionCookie(w, token)
		httpx.WriteJSON(w, http.StatusOK, map[string]Account{"user": account})
	}
}

// resetRequest is the JSON body of POST /api/auth/reset/request.
type resetRequest struct {
	Email string `json:"email"`
}

// ResetRequestHandler returns the POST /api/auth/reset/request handler. Every
// well-formed request gets the same 204, whether or not the address has an
// account and whether or not the email could be delivered, so the endpoint
// cannot be used to find out which addresses are registered.
func (s *Service) ResetRequestHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req resetRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !s.allow(r, "reset", req.Email) {
			httpx.WriteError(w, httpx.TooManyRequests("too many reset requests, try again later"))
			return
		}

		email := NormalizeEmail(req.Email)
		if !ValidEmail(email) {
			httpx.WriteError(w, httpx.BadRequest(`field "email" is not a valid email address`))
			return
		}

		s.RequestPasswordReset(r.Context(), email)
		httpx.WriteNoContent(w)
	}
}

// resetConfirmRequest is the JSON body of POST /api/auth/reset/confirm.
type resetConfirmRequest struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

// ResetConfirmHandler returns the POST /api/auth/reset/confirm handler. The
// token is the one from the emailed link. On success the password is replaced
// and every session is revoked, so the user signs in again.
func (s *Service) ResetConfirmHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req resetConfirmRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
		// No email in this request, so only the per-IP budget applies.
		if !s.allow(r, "reset:confirm", "") {
			httpx.WriteError(w, httpx.TooManyRequests("too many reset attempts, try again later"))
			return
		}
		if !ValidPassword(req.Password) {
			httpx.WriteError(w, httpx.BadRequest(`field "password" must be between 10 and 128 characters`))
			return
		}

		switch err := s.ConfirmPasswordReset(r.Context(), req.Token, req.Password); {
		case errors.Is(err, ErrInvalidToken):
			httpx.WriteError(w, httpx.BadRequest("this reset link is invalid, expired, or already used"))
			return
		case err != nil:
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}
		httpx.WriteNoContent(w)
	}
}

// verifyRequest is the JSON body of POST /api/auth/verify.
type verifyRequest struct {
	Token string `json:"token"`
}

// VerifyEmailHandler returns the POST /api/auth/verify handler. The token is the
// one from the emailed link; a link that is unknown, expired or already used is
// rejected with a 400.
func (s *Service) VerifyEmailHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req verifyRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}

		switch err := s.VerifyEmail(r.Context(), req.Token); {
		case errors.Is(err, ErrInvalidToken):
			httpx.WriteError(w, httpx.BadRequest("this confirmation link is invalid, expired, or already used"))
			return
		case err != nil:
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}
		httpx.WriteNoContent(w)
	}
}

// MeHandler returns the GET /api/auth/me handler: the caller's own account.
// Compose it after RequireUser. Account carries no password hash, so the
// response cannot leak one.
func (s *Service) MeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := UserIDFromContext(r.Context())
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("authentication required"))
			return
		}

		account, err := s.Account(r.Context(), userID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// The session outlived the account it belonged to.
			httpx.WriteError(w, httpx.Unauthorized("authentication required"))
			return
		case err != nil:
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]Account{"user": account})
	}
}

// changePasswordRequest is the JSON body of POST /api/auth/password.
type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// ChangePasswordHandler returns the POST /api/auth/password handler. Compose it
// after RequireUser. The current password is required, so a session alone is not
// enough to lock the owner out of their own account.
func (s *Service) ChangePasswordHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := UserIDFromContext(r.Context())
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("authentication required"))
			return
		}

		var req changePasswordRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !ValidPassword(req.NewPassword) {
			httpx.WriteError(w, httpx.BadRequest(`field "new_password" must be between 10 and 128 characters`))
			return
		}

		switch err := s.ChangePassword(r.Context(), userID, req.CurrentPassword, req.NewPassword); {
		case errors.Is(err, ErrWrongPassword):
			httpx.WriteError(w, httpx.Unauthorized("current password is incorrect"))
			return
		case err != nil:
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}
		httpx.WriteNoContent(w)
	}
}

// DeleteAccountHandler returns the DELETE /api/auth/me handler. Compose it after
// RequireUser. On success the account and every row that belongs to it are gone
// and the session cookie is cleared.
func (s *Service) DeleteAccountHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := UserIDFromContext(r.Context())
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("authentication required"))
			return
		}

		if err := s.DeleteAccount(r.Context(), userID); err != nil {
			httpx.WriteError(w, httpx.Internal(r.Context(), err))
			return
		}
		s.clearSessionCookie(w)
		httpx.WriteNoContent(w)
	}
}

// LogoutHandler returns the POST /api/auth/logout handler. It is idempotent:
// it clears the cookie and deletes the session row when present, and always
// responds 204.
func (s *Service) LogoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token, ok := sessionTokenFromRequest(r); ok {
			if err := s.Logout(r.Context(), token); err != nil {
				httpx.WriteError(w, httpx.Internal(r.Context(), err))
				return
			}
		}
		s.clearSessionCookie(w)
		httpx.WriteNoContent(w)
	}
}
