package pixshar

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type checkoutObservingTransport struct {
	form url.Values
	key  string
}

func (o *checkoutObservingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(strings.NewReader(string(body)))
	o.form, err = url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	o.key = req.Header.Get("Idempotency-Key")
	return http.DefaultTransport.RoundTrip(req)
}

func TestApprovedCheckoutUsesServerSnapshotWithStripeMock(t *testing.T) {
	if os.Getenv("PIXSHAR_STRIPE_MOCK_TEST") != "1" {
		t.Skip("requires official stripe-mock on the disposable project endpoint")
	}
	app, ctx, event, owner, _ := purchaseFixture(t)
	var payment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		purchase, err := createAlbumPurchase(ctx, tx, event, owner, "5gb-90d", 1)
		if err != nil {
			return err
		}
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive; rate pending seller confirmation")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	observed := &checkoutObservingTransport{}
	client := stripeCheckoutClient{endpoint: "http://pixshar-checkout.localhost:31211", key: "sk_test_pixsharfixture", http: &http.Client{Transport: observed}}
	session, err := app.createCheckoutSession(ctx, client, payment, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel")
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.URL == "" {
		t.Fatal("official stripe-mock returned an incomplete session")
	}
	var storedID, storedURL string
	if err := app.DB.QueryRow(ctx, `SELECT provider_session_id,checkout_url FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&storedID, &storedURL); err != nil {
		t.Fatal(err)
	}
	if storedID != session.ID || storedURL != session.URL {
		t.Fatal("checkout session was not saved")
	}
	for key, want := range map[string]string{
		"mode": "payment", "line_items[0][price_data][unit_amount]": "2400",
		"line_items[0][price_data][currency]": "eur", "line_items[0][price_data][tax_behavior]": "inclusive",
		"line_items[0][quantity]": "1", "metadata[payment_id]": payment, "payment_intent_data[metadata][payment_id]": payment,
	} {
		if got := observed.form.Get(key); got != want {
			t.Errorf("sent %s = %q, want %q", key, got, want)
		}
	}
	if observed.form.Has("automatic_tax[enabled]") || observed.form.Has("invoice_creation[enabled]") {
		t.Fatal("tax or invoice creation was enabled by default")
	}
	if observed.key != "pixshar-checkout-"+payment {
		t.Errorf("sent idempotency key = %q", observed.key)
	}
	client.key = "sk_live_not_allowed"
	if _, err := app.createCheckoutSession(ctx, client, payment, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel"); err == nil {
		t.Fatal("live key was accepted")
	}
}
