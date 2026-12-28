package pixshar

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestHostedModeRequiresMailTransport(t *testing.T) {
	// Intent: PIXS-22 part 1 requires hosted opt-in mode to fail closed when email verification/recovery transport is unconfigured.
	base := config.NewEnv(map[string]string{
		"DATABASE_URL":           "postgresql://pixshar:fixture@pixshar.localhost:5432/pixshar",
		"BETTER_AUTH_SECRET":     "disposable-fixture-secret-with-32-bytes",
		"APP_URL":                "http://pixshar.localhost:8080",
		"GALLERY_ENCRYPTION_KEY": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT":            "http://pixshar.localhost:9000",
		"S3_ACCESS_KEY":          "fixture-access",
		"S3_SECRET_KEY":          "fixture-secret",
		"S3_BUCKET":              "pixshar",
		"S3_REGION":              "us-east-1",
	})

	hostedNoMail := New(base.With(map[string]string{"PIXSHAR_HOSTED_MODE": "true"}))
	if hostedNoMail.DB != nil {
		t.Cleanup(hostedNoMail.DB.Close)
	}
	if err := hostedNoMail.Check(); err == nil || !strings.Contains(err.Error(), "hosted mode") {
		t.Fatalf("expected hosted mode without mail transport to fail, got %v", err)
	}

	hostedOutbox := New(base.With(map[string]string{
		"PIXSHAR_HOSTED_MODE":     "true",
		"PIXSHAR_MAIL_OUTBOX_DIR": t.TempDir(),
	}))
	if hostedOutbox.DB != nil {
		t.Cleanup(hostedOutbox.DB.Close)
	}
	if err := hostedOutbox.Check(); err != nil {
		t.Fatalf("hosted mode with outbox rejected: %v", err)
	}

	hostedSMTP := New(base.With(map[string]string{
		"PIXSHAR_HOSTED_MODE": "true",
		"SMTP_HOST":           "smtp.example.com",
		"SMTP_FROM":           "noreply@example.com",
	}))
	if hostedSMTP.DB != nil {
		t.Cleanup(hostedSMTP.DB.Close)
	}
	if err := hostedSMTP.Check(); err != nil {
		t.Fatalf("hosted mode with SMTP rejected: %v", err)
	}

	hostedPlaintextRemote := New(base.With(map[string]string{
		"PIXSHAR_HOSTED_MODE": "true",
		"SMTP_HOST":           "smtp.example.com",
		"SMTP_FROM":           "noreply@example.com",
		"SMTP_TLS":            "false",
	}))
	if hostedPlaintextRemote.DB != nil {
		t.Cleanup(hostedPlaintextRemote.DB.Close)
	}
	if err := hostedPlaintextRemote.Check(); err == nil || !strings.Contains(err.Error(), "SMTP_TLS") {
		t.Fatalf("expected non-local plaintext SMTP to be rejected, got %v", err)
	}

	hostedPlaintextLocal := New(base.With(map[string]string{
		"PIXSHAR_HOSTED_MODE": "true",
		"SMTP_HOST":           "localhost",
		"SMTP_FROM":           "noreply@example.com",
		"SMTP_TLS":            "false",
	}))
	if hostedPlaintextLocal.DB != nil {
		t.Cleanup(hostedPlaintextLocal.DB.Close)
	}
	if err := hostedPlaintextLocal.Check(); err != nil {
		t.Fatalf("local plaintext SMTP rejected: %v", err)
	}
}

func TestNormalizeEmailAndHeaderSanitization(t *testing.T) {
	// Intent: PIXS-22 part 1 hosted owner signup/recovery must validate email addresses and reject SMTP header injection.
	if got, ok := normalizeEmail("  Owner@Example.DE  "); !ok || got != "owner@example.de" {
		t.Fatalf("normalizeEmail valid = (%q, %v)", got, ok)
	}
	for _, bad := range []string{"", "not-an-email", "a@localhost", "a@b\r\nBcc:evil@example.com"} {
		if _, ok := normalizeEmail(bad); ok {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
	if _, err := sanitizeHeader("Subject\r\nBcc: evil@example.com"); err == nil {
		t.Fatal("expected CRLF header injection to be rejected")
	}
}

func TestOutboxMailerWritesJSONMessage(t *testing.T) {
	// Intent: PIXS-22 part 1 local/rehearsal verification mail delivery writes structured messages without logging secrets.
	dir := t.TempDir()
	m := outboxMailer{dir: dir}
	err := m.Send(context.Background(), MailMessage{
		To:        "owner@example.com",
		Subject:   "Verify your Pixshar email",
		ActionURL: "http://pixshar.localhost:8080/auth/verify-email?token=abc",
		Kind:      "verify-email",
		Text:      "Confirm your email.",
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 outbox file, got %d (%v)", len(entries), err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var got MailMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.To != "owner@example.com" || got.Kind != "verify-email" || !strings.Contains(got.ActionURL, "token=abc") {
		t.Fatalf("unexpected outbox payload: %+v", got)
	}
}

func TestEventQRContentOmitsPassword(t *testing.T) {
	// Intent: PIXS-22 part 1 printable QR must encode only the gallery URL and never the gallery password.
	got := eventQRContent("https://pixshar.example.de/", "hannah-jonas")
	if got != "https://pixshar.example.de/gallery/hannah-jonas" {
		t.Fatalf("unexpected QR URL: %q", got)
	}
	if strings.Contains(got, "?") || strings.Contains(got, "password") {
		t.Fatalf("QR URL must not contain query parameters or password: %q", got)
	}
}
