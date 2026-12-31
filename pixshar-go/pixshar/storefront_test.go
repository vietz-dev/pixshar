package pixshar

import (
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestApprovedStorefrontPolicyLinksRequireHTTPS(t *testing.T) {
	base := config.NewEnv(map[string]string{
		"APP_URL": "http://pixshar.localhost:8080", "GALLERY_ENCRYPTION_KEY": strings.Repeat("01", 32),
		"S3_ENDPOINT": "http://pixshar.localhost:9000", "S3_ACCESS_KEY": "fixture-access", "S3_SECRET_KEY": "fixture-secret",
		"S3_BUCKET": "pixshar", "S3_REGION": "us-east-1",
	})
	for _, name := range []string{"PIXSHAR_TERMS_URL", "PIXSHAR_PRIVACY_URL"} {
		if err := validateRuntime(base.With(map[string]string{name: "https://example.com/policy"})); err != nil {
			t.Fatalf("valid %s rejected: %v", name, err)
		}
		for _, invalid := range []string{"javascript:alert(1)", "http://example.com/policy", "https://someone@example.com/policy"} {
			if err := validateRuntime(base.With(map[string]string{name: invalid})); err == nil {
				t.Fatalf("%s accepted %q", name, invalid)
			}
		}
	}
}
