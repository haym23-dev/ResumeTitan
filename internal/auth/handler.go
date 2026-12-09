package auth

import (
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
