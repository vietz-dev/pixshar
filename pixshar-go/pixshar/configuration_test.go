package pixshar

import (
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestApprovedFlyReadinessRequiresRuntimeSettings(t *testing.T) {
	settings := map[string]string{
		"DATABASE_URL":           "postgresql://pixshar:fixture@pixshar.localhost:5432/pixshar",
		"BETTER_AUTH_SECRET":     "disposable-fixture-secret-with-32-bytes",
		"APP_URL":                "http://pixshar.localhost:8080",
		"GALLERY_ENCRYPTION_KEY": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT":            "http://pixshar.localhost:9000",
		"S3_ACCESS_KEY":          "fixture-access",
		"S3_SECRET_KEY":          "fixture-secret",
		"S3_BUCKET":              "pixshar",
		"S3_REGION":              "us-east-1",
	}
	base := config.NewEnv(settings)
	app := New(base)
	if app.DB != nil {
		t.Cleanup(app.DB.Close)
	}
	if err := app.Check(); err != nil {
		t.Fatalf("complete configuration rejected: %v", err)
	}
	for _, name := range []string{"APP_URL", "S3_ENDPOINT", "S3_PUBLIC_ENDPOINT"} {
		t.Run(name+"-missing-host", func(t *testing.T) {
			app := New(base.With(map[string]string{name: "http://:9000"}))
			if app.DB != nil {
				t.Cleanup(app.DB.Close)
			}
			if err := app.Check(); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("hostname missing for %s: got %v", name, err)
			}
		})
	}
	for _, name := range []string{"APP_URL", "GALLERY_ENCRYPTION_KEY", "S3_ENDPOINT", "S3_ACCESS_KEY", "S3_SECRET_KEY", "S3_BUCKET", "S3_REGION"} {
		t.Run(name, func(t *testing.T) {
			app := New(base.With(map[string]string{name: ""}))
			if app.DB != nil {
				t.Cleanup(app.DB.Close)
			}
			if err := app.Check(); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("missing %s: got %v", name, err)
			}
		})
	}
}
