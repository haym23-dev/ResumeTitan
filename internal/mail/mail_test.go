package mail

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewPicksTheLogSenderInDevMode(t *testing.T) {
	// A relay address that cannot be reached: if this sender dialled it, Send
	// would fail, which is how the test proves no connection is opened.
	sender := New(Config{DevMode: true, Host: "127.0.0.1", Port: 1, From: "no-reply@resumetitan.test"})
	if _, ok := sender.(LogSender); !ok {
		t.Fatalf("New(dev mode) = %T, want LogSender", sender)
	}
	if err := sender.Send(context.Background(), Message{To: "user@example.com", Subject: "s", Text: "b"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
}

func TestNewPicksSMTPOutsideDevMode(t *testing.T) {
	sender := New(Config{Host: "smtp.example.com", From: "no-reply@resumetitan.test"})
	smtpSender, ok := sender.(*SMTPSender)
	if !ok {
		t.Fatalf("New(relay) = %T, want *SMTPSender", sender)
	}
	if smtpSender.Port != 587 {
		t.Errorf("Port = %d, want the 587 default", smtpSender.Port)
	}
	if smtpSender.Timeout <= 0 {
		t.Errorf("Timeout = %v, want a positive default", smtpSender.Timeout)
	}
}

func TestLogSenderWritesMessageToTheLog(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	msg := Message{To: "user@example.com", Subject: "Reset your password", Text: "https://resumetitan.test/reset.html?token=tok123"}
	if err := (LogSender{}).Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}

	logged := buf.String()
	for _, want := range []string{msg.To, msg.Subject, "https://resumetitan.test/reset.html?token=tok123"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log does not contain %q:\n%s", want, logged)
		}
	}
}

func TestMessageBytesFramesHeadersWithCRLF(t *testing.T) {
	msg := Message{To: "user@example.com", Subject: "Hi", Text: "line one\nline two\n"}

	got := string(msg.bytes("no-reply@resumetitan.test"))
	if !strings.HasPrefix(got, "From: no-reply@resumetitan.test\r\n") {
		t.Errorf("message does not open with the From header: %q", got)
	}
	if !strings.Contains(got, "\r\nTo: user@example.com\r\nSubject: Hi\r\n") {
		t.Errorf("headers are not framed with CRLF: %q", got)
	}
	if !strings.Contains(got, "\r\n\r\nline one\r\nline two\r\n") {
		t.Errorf("body is not separated and framed with CRLF: %q", got)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Errorf("message has a bare line feed: %q", got)
	}
}

func TestSMTPSenderRejectsHeaderInjection(t *testing.T) {
	// Port 1 is never reached: validation has to fail first.
	s := &SMTPSender{Host: "127.0.0.1", Port: 1, From: "no-reply@resumetitan.test"}

	err := s.Send(context.Background(), Message{To: "user@example.com", Subject: "ok\r\nBcc: evil@example.com", Text: "b"})
	if !errors.Is(err, ErrHeaderInjection) {
		t.Fatalf("err = %v, want ErrHeaderInjection", err)
	}
}

func TestSMTPSenderRejectsEmptyRecipient(t *testing.T) {
	s := &SMTPSender{Host: "127.0.0.1", Port: 1, From: "no-reply@resumetitan.test"}

	if err := s.Send(context.Background(), Message{Subject: "no recipient"}); err == nil {
		t.Fatal("Send accepted a message with no recipient")
	}
}

func TestSMTPSenderDeliversToARelay(t *testing.T) {
	host, port, received := startFakeRelay(t)

	s := &SMTPSender{Host: host, Port: port, From: "no-reply@resumetitan.test", Timeout: 5 * time.Second}
	msg := Message{To: "user@example.com", Subject: "Reset your ResumeTitan password", Text: "https://resumetitan.test/reset.html?token=tok123\n"}
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}

	got := received()
	if len(got) != 1 {
		t.Fatalf("relay received %d messages, want 1", len(got))
	}
	for _, want := range []string{
		"From: no-reply@resumetitan.test",
		"To: user@example.com",
		"Subject: Reset your ResumeTitan password",
		"https://resumetitan.test/reset.html?token=tok123",
	} {
		if !strings.Contains(got[0], want) {
			t.Errorf("delivered message is missing %q:\n%s", want, got[0])
		}
	}
}

// startFakeRelay runs a minimal SMTP server on a loopback port and returns its
// address plus a function that reports the DATA payloads it received. It speaks
// just enough for net/smtp to complete a delivery.
func startFakeRelay(t *testing.T) (host string, port int, received func() []string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var messages []string

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // listener closed by the cleanup
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				br := bufio.NewReader(conn)
				reply := func(line string) {
					_, _ = fmt.Fprintf(conn, "%s\r\n", line)
				}
				reply("220 fake relay ready")

				var body strings.Builder
				inData := false
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")

					if inData {
						if line == "." {
							mu.Lock()
							messages = append(messages, body.String())
							mu.Unlock()
							body.Reset()
							inData = false
							reply("250 message accepted")
							continue
						}
						body.WriteString(line + "\n")
						continue
					}

					switch {
					case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
						reply("250-fake relay")
						reply("250 SMTPUTF8")
					case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
						reply("250 sender and recipient ok")
					case strings.HasPrefix(line, "DATA"):
						inData = true
						reply("354 send the message, end with a lone dot")
					case strings.HasPrefix(line, "QUIT"):
						reply("221 bye")
						return
					default:
						reply("250 ok")
					}
				}
			}(conn)
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split listen address: %v", err)
	}
	port, err = strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse listen port: %v", err)
	}

	return host, port, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), messages...)
	}
}
