package pixshar

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.laravel.com/config"
)

type MailMessage struct {
	To        string `json:"to"`
	Subject   string `json:"subject"`
	Text      string `json:"text"`
	ActionURL string `json:"actionUrl"`
	Kind      string `json:"kind"`
	CreatedAt string `json:"createdAt"`
}

type Mailer interface {
	Send(ctx context.Context, msg MailMessage) error
}

type outboxMailer struct {
	dir string
}

func (m outboxMailer) Send(_ context.Context, msg MailMessage) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	msg.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	payload, err := json.MarshalIndent(msg, "", "  ")
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%d-%s-%s.json", time.Now().UnixNano(), safeFilename(msg.Kind), ID()[:8])
	return os.WriteFile(filepath.Join(m.dir, name), payload, 0o600)
}

type smtpMailer struct {
	host     string
	port     int
	username string
	password string
	from     string
	useTLS   bool
}

func sanitizeHeader(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n") {
		return "", errors.New("invalid mail header value")
	}
	return value, nil
}

func isLocalSMTPHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost")
}

func (m smtpMailer) Send(ctx context.Context, msg MailMessage) error {
	if !m.useTLS && !isLocalSMTPHost(m.host) {
		return errors.New("SMTP_TLS cannot be disabled for non-local SMTP hosts")
	}
	from, err := sanitizeHeader(m.from)
	if err != nil {
		return err
	}
	to, err := sanitizeHeader(msg.To)
	if err != nil {
		return err
	}
	subject, err := sanitizeHeader(msg.Subject)
	if err != nil {
		return err
	}
	fromAddr, err := mail.ParseAddress(from)
	if err != nil {
		return fmt.Errorf("invalid SMTP_FROM: %w", err)
	}
	toAddr, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("invalid recipient: %w", err)
	}

	addr := net.JoinHostPort(m.host, fmt.Sprintf("%d", m.port))
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if m.useTLS && m.port == 465 {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12}}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	client, err := smtp.NewClient(conn, m.host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()

	if m.useTLS && m.port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12}); err != nil {
				return err
			}
		} else {
			return errors.New("SMTP server does not support STARTTLS")
		}
	}
	if m.username != "" {
		if err := client.Auth(smtp.PlainAuth("", m.username, m.password, m.host)); err != nil {
			return err
		}
	}
	if err := client.Mail(fromAddr.Address); err != nil {
		return err
	}
	if err := client.Rcpt(toAddr.Address); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	body := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		from, to, subject, msg.Text)
	if _, err := writer.Write([]byte(body)); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func newMailer(env *config.Env) Mailer {
	if dir := strings.TrimSpace(env.String("PIXSHAR_MAIL_OUTBOX_DIR", "")); dir != "" {
		return outboxMailer{dir: dir}
	}
	host := strings.TrimSpace(env.String("SMTP_HOST", ""))
	from := strings.TrimSpace(env.String("SMTP_FROM", ""))
	if host == "" || from == "" {
		return nil
	}
	port := env.Int("SMTP_PORT", 587)
	useTLS := env.Bool("SMTP_TLS", true)
	if !useTLS && !isLocalSMTPHost(host) {
		return nil
	}
	return smtpMailer{
		host:     host,
		port:     port,
		username: env.String("SMTP_USERNAME", ""),
		password: env.String("SMTP_PASSWORD", ""),
		from:     from,
		useTLS:   useTLS,
	}
}
