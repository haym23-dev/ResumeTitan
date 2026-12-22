package mail

import (
	"strings"
	"testing"
)

func TestRendererBuildsLinksFromBaseURL(t *testing.T) {
	const baseURL = "https://resumetitan.test"
	const token = "AbC-123_xyz"

	r, err := NewRenderer(baseURL)
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	tests := []struct {
		name    string
		render  func(to, token string) (Message, error)
		path    string
		subject string
	}{
		{"reset", r.Reset, resetPath, "Reset your ResumeTitan password"},
		{"verify", r.Verify, verifyPath, "Confirm your ResumeTitan email address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, err := tt.render("user@example.com", token)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if msg.To != "user@example.com" {
				t.Errorf("To = %q, want user@example.com", msg.To)
			}
			if msg.Subject != tt.subject {
				t.Errorf("Subject = %q, want %q", msg.Subject, tt.subject)
			}

			want := baseURL + tt.path + "?token=" + token
			if !strings.Contains(msg.Text, want) {
				t.Errorf("body does not contain the link %q:\n%s", want, msg.Text)
			}
			if strings.TrimSpace(msg.Text) == "" {
				t.Error("body is empty")
			}
		})
	}
}

func TestRendererToleratesTrailingSlashAndEscapesToken(t *testing.T) {
	r, err := NewRenderer("https://resumetitan.test/")
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	// A token with characters that would break out of a query string.
	msg, err := r.Reset("user@example.com", "a b&c=d")
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if want := "https://resumetitan.test/reset.html?token=a+b%26c%3Dd"; !strings.Contains(msg.Text, want) {
		t.Errorf("body does not contain the escaped link %q:\n%s", want, msg.Text)
	}
}

func TestNewRendererParsesEmbeddedTemplates(t *testing.T) {
	// Guards the embed glob and template names: a Renderer that parsed nothing
	// would still render nothing, so both templates must be present.
	r, err := NewRenderer("https://resumetitan.test")
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	if r.tmpl.Lookup("reset.txt.tmpl") == nil || r.tmpl.Lookup("verify.txt.tmpl") == nil {
		t.Fatal("embedded templates did not all parse")
	}
}
