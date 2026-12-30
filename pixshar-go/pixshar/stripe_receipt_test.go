package pixshar

import (
	"encoding/json"
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestApprovedStripeReceiptMatchesVerifiedPayment(t *testing.T) {
	const payload = `{
		"id":"pi_3QweddingReceipt","object":"payment_intent","livemode":false,"status":"succeeded",
		"amount":2400,"amount_received":2400,"currency":"eur","metadata":{"payment_id":"payment-wedding"},
		"latest_charge":{"id":"ch_3QweddingReceipt","object":"charge","livemode":false,"paid":true,
		"payment_intent":"pi_3QweddingReceipt","amount":2400,"amount_captured":2400,"currency":"eur",
		"metadata":{"payment_id":"payment-wedding"},"receipt_url":"https://pay.stripe.com/receipts/payment/test_wedding"}}
	`
	var fixture stripeReceiptIntent
	if err := json.Unmarshal([]byte(payload), &fixture); err != nil {
		t.Fatal(err)
	}
	receipt, err := validateStripeReceipt(fixture, "payment-wedding", "pi_3QweddingReceipt", "EUR", 2400)
	if err != nil || receipt != "https://pay.stripe.com/receipts/payment/test_wedding" {
		t.Fatalf("verified receipt=%q error=%v", receipt, err)
	}
	nonCard := fixture
	nonCard.LatestCharge.ID = "py_3QweddingReceipt"
	if receipt, err := validateStripeReceipt(nonCard, "payment-wedding", "pi_3QweddingReceipt", "EUR", 2400); err != nil || receipt != "https://pay.stripe.com/receipts/payment/test_wedding" {
		t.Fatalf("non-card receipt=%q error=%v", receipt, err)
	}
	for name, mutate := range map[string]func(*stripeReceiptIntent){
		"wrong amount":   func(value *stripeReceiptIntent) { value.AmountReceived = 2399 },
		"wrong currency": func(value *stripeReceiptIntent) { value.LatestCharge.Currency = "usd" },
		"wrong order":    func(value *stripeReceiptIntent) { value.Metadata = map[string]string{"payment_id": "another-order"} },
		"wrong charge order": func(value *stripeReceiptIntent) {
			value.LatestCharge.Metadata = map[string]string{"payment_id": "another-order"}
		},
		"unpaid": func(value *stripeReceiptIntent) { value.LatestCharge.Paid = false },
		"live":   func(value *stripeReceiptIntent) { value.Livemode = true },
		"untrusted host": func(value *stripeReceiptIntent) {
			value.LatestCharge.ReceiptURL = "https://pay.stripe.com.example.org/receipts/payment/test"
		},
		"unencrypted link": func(value *stripeReceiptIntent) {
			value.LatestCharge.ReceiptURL = "http://pay.stripe.com/receipts/payment/test"
		},
		"wrong path": func(value *stripeReceiptIntent) { value.LatestCharge.ReceiptURL = "https://pay.stripe.com/other" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := fixture
			mutate(&changed)
			if result, err := validateStripeReceipt(changed, "payment-wedding", "pi_3QweddingReceipt", "EUR", 2400); err == nil || result != "" {
				t.Fatalf("invalid receipt was accepted: %q, %v", result, err)
			}
		})
	}
}

func TestApprovedSupportContactMustBeAnEmailAddress(t *testing.T) {
	base := config.NewEnv(map[string]string{
		"APP_URL": "http://pixshar.localhost:8080", "GALLERY_ENCRYPTION_KEY": strings.Repeat("01", 32),
		"S3_ENDPOINT": "http://pixshar.localhost:9000", "S3_ACCESS_KEY": "fixture-access", "S3_SECRET_KEY": "fixture-secret",
		"S3_BUCKET": "pixshar", "S3_REGION": "us-east-1",
	})
	valid := base.With(map[string]string{"PIXSHAR_SUPPORT_EMAIL": "support@example.com"})
	if err := validateRuntime(valid); err != nil {
		t.Fatalf("valid support contact rejected: %v", err)
	}
	if got := New(valid).SupportEmail; got != "support@example.com" {
		t.Fatalf("support contact=%q", got)
	}
	for _, invalid := range []string{"Support <support@example.com>", "support@example.com?subject=wrong", "support@example.com\r\nBcc: other@example.com"} {
		if err := validateRuntime(base.With(map[string]string{"PIXSHAR_SUPPORT_EMAIL": invalid})); err == nil {
			t.Fatalf("invalid support contact accepted: %q", invalid)
		}
	}
}
