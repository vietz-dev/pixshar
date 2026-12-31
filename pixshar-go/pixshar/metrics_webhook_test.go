package pixshar

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

func TestApprovedWebhookMetricsCountRejectedRequests(t *testing.T) {
	a := New(config.NewEnv(map[string]string{}))
	a.HostedMode, a.PaidAlbumsEnabled, a.StripeTestCheckoutEnabled = true, true, true
	a.stripeActivationReady = true
	a.stripeWebhookSecret = "whsec_local_fixture_only"
	env := config.NewEnv(map[string]string{"APP_ENV": "testing"})
	application, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return a }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Post("/stripe/webhook", StripeWebhook)
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	server := httptest.NewServer(application)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	base := "http://pixshar-telemetry.localhost:" + port
	client := localTestClient(t, server)
	payload := []byte(`{"type":"checkout.session.completed"}`)
	a.stripeActivationReady = false
	response, err := client.Post(base+"/api/stripe/webhook", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("held webhook status = %d, want 503", response.StatusCode)
	}
	a.stripeActivationReady = true
	response, err = client.Post(base+"/api/stripe/webhook", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("webhook status = %d, want 400", response.StatusCode)
	}
	var metrics bytes.Buffer
	a.writeMetrics(&metrics)
	counts := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(metrics.String()), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			counts[fields[0]] = fields[1]
		}
	}
	for _, kind := range []string{"rejected", "unavailable"} {
		key := `pixshar_webhook_requests_total{result="` + kind + `"}`
		if got := counts[key]; got != "1" {
			t.Errorf("%s = %q, want 1; metrics: %s", key, got, metrics.String())
		}
	}
}
