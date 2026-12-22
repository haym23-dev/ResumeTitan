package auth

import (
	"net/mail"
	"strings"
	"unicode/utf8"
)

// passwordMin and passwordMax bound the accepted password length, in Unicode
// code points.
const (
	passwordMin = 10
	passwordMax = 128
)

// NormalizeEmail trims surrounding space and lowercases the address, so that
// signup and login match regardless of how the user typed it. The users.email
// column is also COLLATE NOCASE.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidEmail reports whether email is a syntactically valid address fit to
// store. It rejects display-name forms such as `Name <a@b.com>`.
func ValidEmail(email string) bool {
	if email == "" || len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email
}

// ValidPassword reports whether password is within the accepted length range.
func ValidPassword(password string) bool {
	n := utf8.RuneCountInString(password)
	return n >= passwordMin && n <= passwordMax
}
