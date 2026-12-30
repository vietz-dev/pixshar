package pixshar

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func stripeMockEndpoint(t *testing.T) string {
	t.Helper()
	if os.Getenv("PIXSHAR_STRIPE_MOCK_TEST") != "1" {
		t.Skip("requires the disposable official Stripe mock")
	}
	endpoint := os.Getenv("PIXSHAR_STRIPE_MOCK_ENDPOINT")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || !strings.HasPrefix(u.Hostname(), "pixshar-") || !strings.HasSuffix(u.Hostname(), ".localhost") || u.Port() != "31211" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		t.Fatal("requires a project-named local Stripe mock on port 31211")
	}
	return endpoint
}
