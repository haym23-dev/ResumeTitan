package mail

import (
	"bytes"
	"embed"
	"fmt"
	"net/url"
	"strings"
	"text/template"
)

// The emailed links point at frontend pages (E3.10) that read the token from
// the query string and call the matching API endpoint. Keep these in step with
// the pages that E3.10 adds.
const (
	resetPath  = "/reset.html"
	verifyPath = "/verify.html"
)

//go:embed templates/*.txt.tmpl
var templateFS embed.FS

// Renderer turns an action and a token into the message to send. It holds the
// parsed templates and the public origin the links are built from.
type Renderer struct {
	baseURL string
	tmpl    *template.Template
}

// NewRenderer parses the embedded templates and returns a Renderer whose links
// point at baseURL (APP_BASE_URL). A trailing slash is tolerated.
func NewRenderer(baseURL string) (*Renderer, error) {
	tmpl, err := template.ParseFS(templateFS, "templates/*.txt.tmpl")
	if err != nil {
		return nil, fmt.Errorf("mail: parse templates: %w", err)
	}
	return &Renderer{baseURL: strings.TrimSuffix(baseURL, "/"), tmpl: tmpl}, nil
}

// Reset renders the password-reset email for to.
func (r *Renderer) Reset(to, token string) (Message, error) {
	return r.render("reset.txt.tmpl", "Reset your ResumeTitan password", to, link(r.baseURL, resetPath, token))
}

// Verify renders the address-verification email for to.
func (r *Renderer) Verify(to, token string) (Message, error) {
	return r.render("verify.txt.tmpl", "Confirm your ResumeTitan email address", to, link(r.baseURL, verifyPath, token))
}

func (r *Renderer) render(name, subject, to, link string) (Message, error) {
	var body bytes.Buffer
	if err := r.tmpl.ExecuteTemplate(&body, name, struct{ Link string }{link}); err != nil {
		return Message{}, fmt.Errorf("mail: render %s: %w", name, err)
	}
	return Message{To: to, Subject: subject, Text: body.String()}, nil
}

// link builds an absolute URL for the token. The token is opaque and
// base64url-encoded, and is escaped anyway so a caller cannot break out of the
// query string.
func link(baseURL, path, token string) string {
	return baseURL + path + "?token=" + url.QueryEscape(token)
}
