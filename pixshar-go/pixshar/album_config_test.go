package pixshar

import (
	"testing"

	"go.laravel.com/config"
)

func TestApprovedManualActivationRequiresExplicitHostedPaidOptIn(t *testing.T) {
	base := config.NewEnv(map[string]string{
		"APP_URL":                "http://pixshar.localhost:8080",
		"GALLERY_ENCRYPTION_KEY": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT":            "http://pixshar.localhost:9000",
		"S3_ACCESS_KEY":          "fixture-access",
		"S3_SECRET_KEY":          "fixture-secret",
		"S3_BUCKET":              "pixshar",
		"S3_REGION":              "us-east-1",
	})
	if err := validateRuntime(base); err != nil {
		t.Fatalf("default self-hosted configuration: %v", err)
	}
	if err := validateRuntime(base.With(map[string]string{"PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED": "true"})); err == nil {
		t.Fatal("manual activation without paid albums was accepted")
	}
	if err := validateRuntime(base.With(map[string]string{"PIXSHAR_PAID_ALBUMS_ENABLED": "true"})); err == nil {
		t.Fatal("paid albums without hosted mode were accepted")
	}
	if err := validateRuntime(base.With(map[string]string{
		"PIXSHAR_HOSTED_MODE": "true", "PIXSHAR_PAID_ALBUMS_ENABLED": "true",
		"PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED": "true", "PIXSHAR_MAIL_OUTBOX_DIR": t.TempDir(),
	})); err != nil {
		t.Fatalf("explicit hosted paid activation configuration: %v", err)
	}
}
