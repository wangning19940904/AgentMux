// Package mailer sends AgentMux's own email (password reset links, address
// checks) through the SMTP server in [mail].
package mailer

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/config"
)

// ErrNotConfigured means [mail] names no server.
var ErrNotConfigured = errors.New("email is not set up on this AgentMux ([mail] in config.toml)")

// Message is one plain-text email.
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender sends a message.
type Sender interface {
	Send(ctx context.Context, message Message) error
}

// SMTP sends through an SMTP server.
type SMTP struct {
	cfg  config.MailConfig
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// tlsConfig is for tests, which talk to a server with its own
	// certificate.
	tlsConfig *tls.Config
}

// New returns a sender for cfg, or nil when email is not configured.
func New(cfg config.MailConfig) *SMTP {
	if !cfg.Enabled() {
		return nil
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	return &SMTP{cfg: cfg, dial: dialer.DialContext}
}

const sendTimeout = 30 * time.Second

// Send delivers one message. It refuses header injection in the recipient
// and subject.
func (s *SMTP) Send(ctx context.Context, message Message) error {
	if s == nil {
		return ErrNotConfigured
	}
	to, err := mail.ParseAddress(message.To)
	if err != nil {
		return fmt.Errorf("mailer: recipient %q: %w", message.To, err)
	}
	from, err := mail.ParseAddress(s.cfg.From)
	if err != nil {
		return fmt.Errorf("mailer: mail.from %q: %w", s.cfg.From, err)
	}
	if strings.ContainsAny(message.Subject, "\r\n") {
		return errors.New("mailer: subject has a line break")
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	host := strings.TrimSpace(s.cfg.Host)
	port := s.cfg.Port
	security := strings.ToLower(strings.TrimSpace(s.cfg.Security))
	if port == 0 {
		port = 587
		if security == "tls" {
			port = 465
		}
	}
	if security == "" {
		security = "starttls"
		if port == 465 {
			security = "tls"
		}
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := s.dial(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("mailer: connect %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	tlsConfig := s.tlsConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	if security == "tls" {
		conn = tls.Client(conn, tlsConfig)
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mailer: %s: %w", addr, err)
	}
	defer client.Close()
	if security == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("mailer: %s does not offer STARTTLS; set mail.security", addr)
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("mailer: STARTTLS with %s: %w", addr, err)
		}
	}
	if s.cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return fmt.Errorf("mailer: %s does not offer AUTH", addr)
		}
		if err := client.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, host)); err != nil {
			return fmt.Errorf("mailer: sign in to %s: %w", addr, err)
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return fmt.Errorf("mailer: MAIL FROM: %w", err)
	}
	if err := client.Rcpt(to.Address); err != nil {
		return fmt.Errorf("mailer: RCPT TO: %w", err)
	}
	body, err := client.Data()
	if err != nil {
		return fmt.Errorf("mailer: DATA: %w", err)
	}
	if _, err := body.Write(compose(from, to, message.Subject, message.Text)); err != nil {
		_ = body.Close()
		return fmt.Errorf("mailer: write: %w", err)
	}
	if err := body.Close(); err != nil {
		return fmt.Errorf("mailer: send: %w", err)
	}
	return client.Quit()
}

func compose(from, to *mail.Address, subject, text string) []byte {
	var b strings.Builder
	domain := "agentmux.local"
	if _, after, ok := strings.Cut(from.Address, "@"); ok {
		domain = after
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	headers := [][2]string{
		{"From", from.String()},
		{"To", to.String()},
		{"Subject", mime.QEncoding.Encode("utf-8", subject)},
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(id) + "@" + domain + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "8bit"},
		{"Auto-Submitted", "auto-generated"},
	}
	for _, header := range headers {
		b.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	b.WriteString("\r\n")
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		// Dot-stuffing is the DATA writer's job; lines end in CRLF.
		b.WriteString(line + "\r\n")
	}
	return []byte(b.String())
}
