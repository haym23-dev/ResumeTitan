// Package mail delivers the auth emails (password reset, address
// verification). The relay is reachable only through the Sender interface, so
// the transport can be swapped, and dev mode replaces it with the log so a
// developer can follow the link without a relay (E3.6).
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Message is one outbound email. The From address belongs to the Sender, not
// the message, so callers cannot spoof it.
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender delivers a message or fails trying.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// ErrHeaderInjection is returned when a message field carries a line break,
// which would let a caller add headers of its own (Bcc, Reply-To) to the
// message the relay sends.
var ErrHeaderInjection = errors.New("mail: field contains a line break")

// Config is the mailer's slice of the app configuration.
type Config struct {
	Host    string
	Port    int
	User    string
	Pass    string
	From    string
	DevMode bool
	Timeout time.Duration
}

// New returns the Sender for cfg: the log-only sender in dev mode or without a
// relay, otherwise one that talks to the SMTP relay. Config.Load guarantees a
// relay outside dev mode, so the fallback only covers a hand-built Config.
func New(cfg Config) Sender {
	if cfg.DevMode || cfg.Host == "" {
		return LogSender{}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	port := cfg.Port
	if port == 0 {
		port = 587
	}
	return &SMTPSender{
		Host:    cfg.Host,
		Port:    port,
		User:    cfg.User,
		Pass:    cfg.Pass,
		From:    cfg.From,
		Timeout: timeout,
	}
}

// LogSender is the dev-mode Sender. It writes the message to the log instead of
// sending it and never opens a connection.
type LogSender struct{}

func (LogSender) Send(_ context.Context, msg Message) error {
	slog.Info("outbound email (dev mode)", "to", msg.To, "subject", msg.Subject, "body", msg.Text)
	return nil
}

// SMTPSender delivers over SMTP, upgrading to STARTTLS whenever the relay
// offers it and authenticating only when a username is configured (a relay on
// the local network may accept mail without credentials).
type SMTPSender struct {
	Host string
	Port int
	User string
	Pass string
	From string
	// Timeout bounds the whole exchange, so a stalled relay cannot hold the
	// request that triggered the email.
	Timeout time.Duration
}

// Send delivers msg. ctx cancels the dial; Timeout bounds the rest of the
// exchange.
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	if err := msg.validate(); err != nil {
		return err
	}

	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("mail: dial %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()

	if s.Timeout > 0 {
		if err := conn.SetDeadline(time.Now().Add(s.Timeout)); err != nil {
			return fmt.Errorf("mail: set deadline: %w", err)
		}
	}

	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return fmt.Errorf("mail: greeting: %w", err)
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("mail: starttls: %w", err)
		}
	}
	if s.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.User, s.Pass, s.Host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(s.From); err != nil {
		return fmt.Errorf("mail: mail from: %w", err)
	}
	if err := c.Rcpt(msg.To); err != nil {
		return fmt.Errorf("mail: rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(msg.bytes(s.From)); err != nil {
		_ = w.Close()
		return fmt.Errorf("mail: write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: close body: %w", err)
	}
	if err := c.Quit(); err != nil {
		return fmt.Errorf("mail: quit: %w", err)
	}
	return nil
}

// validate rejects fields that would inject extra headers.
func (m Message) validate() error {
	if m.To == "" {
		return errors.New("mail: message has no recipient")
	}
	if strings.ContainsAny(m.To, "\r\n") || strings.ContainsAny(m.Subject, "\r\n") {
		return ErrHeaderInjection
	}
	return nil
}

// bytes renders msg as the DATA payload: headers, a blank line, then the body,
// every line ending CRLF as the protocol requires. The plain-text templates use
// LF, so the body is normalized here.
func (m Message) bytes(from string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", m.To)
	fmt.Fprintf(&b, "Subject: %s\r\n", m.Subject)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")

	text := strings.ReplaceAll(m.Text, "\r\n", "\n")
	b.WriteString(strings.ReplaceAll(text, "\n", "\r\n"))
	return b.Bytes()
}
