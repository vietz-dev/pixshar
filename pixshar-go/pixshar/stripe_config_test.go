package pixshar

import (
	"testing"

	"go.laravel.com/config"
)

func TestRequestedStripeCheckoutIsTestOnlyAndOffByDefault(t *testing.T) {
	base := config.NewEnv(map[string]string{
		"APP_URL": "http://pixshar.localhost:8080", "GALLERY_ENCRYPTION_KEY": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT": "http://pixshar.localhost:9000", "S3_ACCESS_KEY": "fixture-access", "S3_SECRET_KEY": "fixture-secret",
		"S3_BUCKET": "pixshar", "S3_REGION": "us-east-1",
	})
	a := New(base)
	if a.StripeTestCheckoutEnabled || a.stripeActivationReady || a.stripeCheckout.automaticTax || a.stripeCheckout.invoiceCreation {
		t.Fatal("checkout, activation, tax or invoice creation enabled by default")
	}
	test := base.With(map[string]string{
		"PIXSHAR_HOSTED_MODE": "true", "PIXSHAR_PAID_ALBUMS_ENABLED": "true", "PIXSHAR_MAIL_OUTBOX_DIR": t.TempDir(),
		"PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED": "true", "PIXSHAR_STRIPE_TEST_SECRET_KEY": "sk_test_pixsharfixture",
		"PIXSHAR_STRIPE_WEBHOOK_SECRET": "whsec_fixture", "PIXSHAR_STRIPE_TAX_BASIS": "VAT-inclusive; automatic tax",
	})
	if err := validateRuntime(test); err != nil {
		t.Fatalf("test checkout configuration rejected: %v", err)
	}
	configuredEnv := test.With(map[string]string{"PIXSHAR_STRIPE_AUTOMATIC_TAX_ENABLED": "true", "PIXSHAR_STRIPE_INVOICE_CREATION_ENABLED": "true", "PIXSHAR_STRIPE_TEST_ACTIVATION_ENABLED": "true"})
	configured := New(configuredEnv)
	if !configured.stripeCheckout.automaticTax || !configured.stripeCheckout.invoiceCreation || !configured.stripeActivationReady {
		t.Fatal("explicit tax, invoice and test activation settings were not loaded")
	}
	if err := validateRuntime(configuredEnv); err != nil {
		t.Fatalf("test activation configuration rejected: %v", err)
	}
	if err := validateRuntime(configuredEnv.With(map[string]string{"PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED": "false"})); err == nil {
		t.Fatal("test activation without test checkout accepted")
	}
	if err := validateRuntime(test.With(map[string]string{"PIXSHAR_STRIPE_TEST_SECRET_KEY": "sk_live_notallowed"})); err == nil {
		t.Fatal("live Stripe key accepted")
	}
	if err := validateRuntime(test.With(map[string]string{"PIXSHAR_STRIPE_TAX_BASIS": ""})); err == nil {
		t.Fatal("checkout without tax basis accepted")
	}
	if err := validateRuntime(test.With(map[string]string{"PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED": "true"})); err == nil {
		t.Fatal("simultaneous manual and Stripe activation accepted")
	}
}
