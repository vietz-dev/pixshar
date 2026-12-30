package pixshar

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
)

func TestReviewedStripeTaxAndInvoicesRequireOptIn(t *testing.T) {
	if os.Getenv("PIXSHAR_STRIPE_MOCK_TEST") != "1" {
		t.Skip("requires official stripe-mock on the disposable project endpoint")
	}
	observed := &checkoutObservingTransport{}
	client := stripeCheckoutClient{endpoint: "http://pixshar-checkout.localhost:31211", key: "sk_test_pixsharfixture", http: &http.Client{Transport: observed}, automaticTax: true, invoiceCreation: true}
	if _, err := client.createSession(context.Background(), "weddingpayment", 2400, 5_000_000_000, 90, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel"); err != nil {
		t.Fatal(err)
	}
	if observed.form.Get("automatic_tax[enabled]") != "true" || observed.form.Get("invoice_creation[enabled]") != "true" {
		t.Fatalf("explicit tax and invoice options were not sent: %v", observed.form)
	}
	client.key = "sk_test_invalid_underscore"
	client.http = nil
	_, err := client.createSession(context.Background(), "weddingpayment", 2400, 5_000_000_000, 90, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel")
	var providerErr *stripeRequestError
	if !errors.As(err, &providerErr) || providerErr.status != http.StatusUnauthorized || providerErr.kind != "invalid_request_error" {
		t.Fatalf("provider error = %v, want structured authentication error", err)
	}
}
