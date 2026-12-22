package auth

import (
	"strings"
	"testing"
)

func TestNormalizeEmail(t *testing.T) {
	if got := NormalizeEmail("  Foo@BAR.com "); got != "foo@bar.com" {
		t.Errorf("NormalizeEmail() = %q, want %q", got, "foo@bar.com")
	}
}

func TestValidEmail(t *testing.T) {
	valid := []string{"a@b.com", "first.last+tag@sub.example.co"}
	for _, email := range valid {
		if !ValidEmail(email) {
			t.Errorf("ValidEmail(%q) = false, want true", email)
		}
	}

	invalid := []string{
		"",
		"nope",
		"a b@c.com",
		"Name <a@b.com>",
		strings.Repeat("a", 250) + "@b.com", // over 254 bytes
	}
	for _, email := range invalid {
		if ValidEmail(email) {
			t.Errorf("ValidEmail(%q) = true, want false", email)
		}
	}
}

func TestValidPassword(t *testing.T) {
	tests := []struct {
		name     string
		password string
		want     bool
	}{
		{"9 characters", strings.Repeat("x", 9), false},
		{"10 characters", strings.Repeat("x", 10), true},
		{"128 characters", strings.Repeat("x", 128), true},
		{"129 characters", strings.Repeat("x", 129), false},
		{"10 multibyte code points", strings.Repeat("é", 10), true}, // 20 bytes, 10 runes
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidPassword(tt.password); got != tt.want {
				t.Errorf("ValidPassword(len=%d) = %v, want %v", len(tt.password), got, tt.want)
			}
		})
	}
}
